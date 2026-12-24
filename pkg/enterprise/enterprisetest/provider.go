// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package enterprisetest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Provider is an identity provider as strict as Google's: the authorization
// code only with the PKCE verifier, the client's secret and the same
// redirect; the device code pending until it's approved.
type Provider struct {
	*httptest.Server
	Mu       sync.Mutex
	Clients  map[string]string // ID → secret
	codes    map[string]grant  // authorization codes
	approved bool              // the device code was entered
	Polls    int
	NoDevice bool
	IDToken  string // the ID token it gives, when not the usual
	Denied   bool   // the device code is refused
	Bare     bool   // the discovery document names no endpoints
}

type grant struct {
	client, challenge, redirect string
}

// NewProvider is a provider with two clients: "desktop" (secret
// d-secret) and "device" (v-secret). Its ID token is "id-for-<client>".
func NewProvider(t testing.TB) *Provider {
	p := &Provider{Clients: map[string]string{"desktop": "d-secret", "device": "v-secret"}, codes: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.handleDiscovery)
	mux.HandleFunc("GET /authorize", p.handleAuthorize)
	mux.HandleFunc("POST /device", p.handleDevice)
	mux.HandleFunc("POST /token", p.handleToken)
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Close)
	return p
}

func (p *Provider) handleDiscovery(w http.ResponseWriter, r *http.Request) {
	doc := map[string]string{"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize", "token_endpoint": p.URL + "/token"}
	if p.Bare {
		doc = map[string]string{"issuer": p.URL}
	}
	if !p.NoDevice {
		doc["device_authorization_endpoint"] = p.URL + "/device"
	}
	_ = json.NewEncoder(w).Encode(doc)
}

// handleAuthorize redirects back with a code for the client.
func (p *Provider) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if !p.validAuthorizeQuery(q) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	p.Mu.Lock()
	code := fmt.Sprintf("code-%d", len(p.codes))
	p.codes[code] = grant{q.Get("client_id"), q.Get("code_challenge"), q.Get("redirect_uri")}
	p.Mu.Unlock()
	http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}}.Encode(), http.StatusFound)
}

func (p *Provider) validAuthorizeQuery(q url.Values) bool {
	if _, ok := p.Clients[q.Get("client_id")]; !ok {
		return false
	}
	return q.Get("code_challenge_method") == "S256" &&
		q.Get("response_type") == "code" &&
		strings.Contains(q.Get("scope"), "openid") &&
		q.Get("nonce") != ""
}

func (p *Provider) handleDevice(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	p.Mu.Lock()
	_, known := p.Clients[r.PostForm.Get("client_id")]
	p.Mu.Unlock()
	if !known {
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
		return
	}
	// Google's spelling, verification_url.
	_ = json.NewEncoder(w).Encode(map[string]any{
		"device_code":      "dc",
		"user_code":        "ABCD-EFGH",
		"verification_url": "https://www.google.com/device",
		"expires_in":       60,
		"interval":         1,
	})
}

func (p *Provider) handleToken(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok {
		id, secret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	w.Header().Set("Content-Type", "application/json")
	if want, ok := p.Clients[id]; !ok || want != secret {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		return
	}
	p.Mu.Lock()
	defer p.Mu.Unlock()
	if !p.checkGrant(w, r, id) {
		return
	}
	token := "id-for-" + id
	if p.IDToken != "" {
		token = p.IDToken
	}
	out := map[string]any{"access_token": "google-at", "token_type": "Bearer", "expires_in": 3600}
	if token != "none" {
		out["id_token"] = token
	}
	_ = json.NewEncoder(w).Encode(out)
}

func (p *Provider) checkGrant(w http.ResponseWriter, r *http.Request, id string) bool {
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		return p.checkAuthCodeGrant(w, r, id)
	case "urn:ietf:params:oauth:grant-type:device_code":
		return p.checkDeviceCodeGrant(w)
	default:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"unsupported_grant_type"}`))
		return false
	}
}

func (p *Provider) checkAuthCodeGrant(w http.ResponseWriter, r *http.Request, id string) bool {
	code := r.PostForm.Get("code")
	g, ok := p.codes[code]
	delete(p.codes, code)
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !ok || g.client != id || g.redirect != r.PostForm.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		return false
	}
	return true
}

func (p *Provider) checkDeviceCodeGrant(w http.ResponseWriter) bool {
	p.Polls++
	if p.Denied {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"access_denied"}`))
		return false
	}
	if !p.approved {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
		p.approved = true // entered before the next poll
		return false
	}
	return true
}

// Browse follows a sign-in address as the browser would: the provider
// redirects to Blitz's callback on this computer.
func Browse(t testing.TB) func(string) {
	return func(u string) {
		go func() {
			res, err := http.Get(u)
			if assert.NoError(t, err) {
				res.Body.Close()
				assert.Equal(t, http.StatusOK, res.StatusCode)
			}
		}()
	}
}
