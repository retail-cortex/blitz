// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package chatgpt implements first-party Blitz support for OpenAI plan OAuth.
// Implements CFG-45c (sign-in and credentials) and CFG-45d (model discovery).
package chatgpt

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/keyfunc/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

const (
	issuer = "https://auth.openai.com"
	// Base is the only API origin for plan requests.
	Base         = "https://api.openai.com/v1"
	registration = "dynamic_agent_client"
	scope        = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
)

var (
	mu           sync.Mutex
	interactive  sync.Mutex
	client       = &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	realPlanDirs []string
)

func init() {
	var userCfg string
	if dir, err := os.UserConfigDir(); err == nil {
		userCfg = dir
	}
	realPlanDirs = collectPlanDirs(userCfg, os.Getenv("LOCALAPPDATA"))
}

func collectPlanDirs(userConfigDir, localAppData string) []string {
	var candidates []string
	for _, base := range []string{localAppData, userConfigDir} {
		if strings.TrimSpace(base) != "" {
			candidates = append(candidates, filepath.Join(base, "BlitzPlan"))
		}
	}
	return atomicfile.UniqueResolvedGuardDirs(candidates)
}

type account struct {
	Host    string  `json:"host"`
	Client  string  `json:"client"`
	Subject string  `json:"sub"`
	Email   string  `json:"email"`
	Access  string  `json:"token"`
	Refresh string  `json:"refresh"`
	Scope   string  `json:"scope"`
	Expires float64 `json:"expires"`
	// Retain the prior companion's local key for rollback. Never send it.
	LegacyKey string `json:"key,omitempty"`
}

func path() (string, error) {
	dir, err := os.UserConfigDir()
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		dir = local
		err = nil
	}
	return filepath.Join(dir, "BlitzPlan", "session.bin"), err
}
func load() (account, error) {
	var a account
	p, e := path()
	if e != nil {
		return a, e
	}
	b, e := os.ReadFile(p)
	if errors.Is(e, os.ErrNotExist) {
		return a, nil
	}
	if e != nil {
		return a, e
	}
	b, e = protect(b, false)
	if e != nil {
		return a, e
	}
	e = json.Unmarshal(b, &a)
	return a, e
}
func save(a account) error {
	p, e := path()
	if e != nil {
		return e
	}
	if err := atomicfile.GuardTestWriteDirs(p, realPlanDirs, "isolate LOCALAPPDATA, APPDATA, HOME, and XDG_CONFIG_HOME"); err != nil {
		return err
	}
	b, e := json.Marshal(a)
	if e != nil {
		return e
	}
	b, e = protect(b, true)
	if e != nil {
		return e
	}
	return atomicfile.MkdirWrite(p, b, 0700, 0600)
}
func random() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func tokenForm(ctx context.Context, endpoint string, v url.Values) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", issuer+"/api/accounts/oauth/"+endpoint, strings.NewReader(v.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, fmt.Errorf("ChatGPT %s returned HTTP %d. Reconnect in Providers & keys", endpoint, res.StatusCode)
	}
	return res, nil
}
func exchange(ctx context.Context, a account, v url.Values, nonce string) (account, error) {
	v.Set("resource", Base)
	v.Set("client_id", a.Client)
	res, err := tokenForm(ctx, "token", v)
	if err != nil {
		return a, err
	}
	defer res.Body.Close()
	var tok struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		ID      string `json:"id_token"`
		Type    string `json:"token_type"`
		Scope   string
		Expires int `json:"expires_in"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&tok) != nil || tok.Access == "" || !strings.EqualFold(tok.Type, "bearer") || tok.Expires <= 0 {
		return a, errors.New("invalid ChatGPT token response")
	}
	if nonce != "" {
		keysCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		// Apply the same no-redirect policy to signing keys as to token requests.
		keys, err := keyfunc.NewDefaultOverrideCtx(keysCtx, []string{issuer + "/.well-known/jwks.json"}, keyfunc.Override{Client: client, NoErrorReturnFirstHTTPReq: new(bool)})
		if err != nil {
			return a, errors.New("could not load OpenAI verification keys")
		}
		var claims struct {
			jwt.RegisteredClaims
			Nonce, Email string
		}
		_, err = jwt.ParseWithClaims(tok.ID, &claims, keys.Keyfunc, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(issuer), jwt.WithAudience(a.Client), jwt.WithExpirationRequired(), jwt.WithIssuedAt())
		if err != nil || claims.Nonce != nonce || claims.Subject == "" || a.Subject != "" && a.Subject != claims.Subject {
			return a, errors.New("ChatGPT ID token or account did not pass verification")
		}
		a.Subject = claims.Subject
		a.Email = claims.Email
		a.Refresh = ""
		a.Scope = ""
	}
	if tok.Scope != "" {
		a.Scope = tok.Scope
	}
	for _, s := range []string{"resource.invoke", "chatgpt.tokens.use.direct"} {
		if !strings.Contains(" "+a.Scope+" ", " "+s+" ") {
			return a, errors.New("ChatGPT plan access was not granted. Check your plan and the permissions in ChatGPT")
		}
	}
	if tok.Refresh != "" {
		a.Refresh = tok.Refresh
	}
	a.Access = tok.Access
	a.Expires = float64(time.Now().Unix()) + float64(tok.Expires)
	return a, save(a)
}
func validate(q url.Values, state, previous string) (string, error) {
	if len(q["state"]) != 1 || q.Get("state") != state || q.Has("error") || len(q["code"]) != 1 || q.Get("code") == "" {
		return "", errors.New("ChatGPT sign-in declined or invalid callback")
	}
	id := q.Get("client_id")
	if !q.Has("client_id") {
		id = previous
	}
	if id == "" || id == registration || len(q["client_id"]) > 1 || previous != "" && id != previous {
		return "", errors.New("invalid ChatGPT registration")
	}
	return id, nil
}

// Login opens a one-shot PKCE callback bound only to loopback.
func Login(ctx context.Context, open func(string) error) error {
	if !interactive.TryLock() {
		return errors.New("ChatGPT sign-in is already running")
	}
	defer interactive.Unlock()
	defer clearCatalog()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	mu.Lock()
	a, err := load()
	if err == nil && a.Host == "" {
		a.Host = uuid.New().URN()
		err = save(a)
	}
	mu.Unlock()
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	uri := "http://" + l.Addr().String() + "/auth/callback"
	state, nonce, verifier := random(), random(), random()
	hash := sha256.Sum256([]byte(verifier))
	params := url.Values{"client_id": {a.Client}, "response_type": {"code"}, "ext_agent_host_id": {a.Host}, "resource": {Base}, "redirect_uri": {uri}, "scope": {scope}, "state": {state}, "nonce": {nonce}, "code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}}
	if a.Client == "" {
		params.Set("client_id", registration)
		params.Set("agent_name_hint", "Blitz Plan")
	}
	result := make(chan url.Values, 1)
	server := http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != "GET" || r.Host != l.Addr().String() || r.URL.Path != "/auth/callback" || r.URL.Query().Get("state") != state {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintln(w, "Return to Blitz to check your ChatGPT sign-in.")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case result <- r.URL.Query():
		default:
		}
	})}
	go server.Serve(l)
	defer server.Close()
	if err = open(issuer + "/api/accounts/authorize?" + params.Encode()); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case q := <-result:
		id, err := validate(q, state, a.Client)
		if err != nil {
			return err
		}
		a.Client = id
		mu.Lock()
		defer mu.Unlock()
		_, err = exchange(ctx, a, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "code_verifier": {verifier}, "redirect_uri": {uri}}, nonce)
		return err
	}
}

// Disconnect revokes the grant and clears the local session.
func Disconnect(ctx context.Context) error {
	if !interactive.TryLock() {
		return errors.New("finish the active sign-in first")
	}
	defer interactive.Unlock()
	defer clearCatalog()
	mu.Lock()
	defer mu.Unlock()
	a, err := load()
	if err != nil {
		return err
	}
	if a.Refresh != "" {
		res, err := tokenForm(ctx, "revoke", url.Values{"token": {a.Refresh}, "client_id": {a.Client}, "token_type_hint": {"refresh_token"}})
		if err != nil {
			return err
		}
		res.Body.Close()
	}
	return save(account{Host: a.Host, LegacyKey: a.LegacyKey})
}

// Status returns only the verified display identity, never credentials.
func Status() (string, bool) {
	mu.Lock()
	defer mu.Unlock()
	a, err := load()
	return a.Email, err == nil && a.Access != "" && (a.Refresh != "" || time.Now().Unix() < int64(a.Expires))
}

// Authorize authenticates requests only to the pinned plan endpoints.
func Authorize(req *http.Request) error {
	const host = "api.openai.com"
	u := req.URL
	if u == nil || u.Scheme != "https" || u.Host != host || u.User != nil || u.Opaque != "" || (req.Host != "" && req.Host != host) {
		return errors.New("unexpected ChatGPT endpoint origin")
	}
	// Query parameters and fragments do not select the authenticated route.
	path := u.EscapedPath()
	if !(req.Method == http.MethodGet && path == "/v1/models" || req.Method == http.MethodPost && path == "/v1/responses") {
		return errors.New("unexpected ChatGPT endpoint path or method")
	}
	mu.Lock()
	defer mu.Unlock()
	a, err := load()
	if err != nil {
		return err
	}
	if a.Access == "" || int64(a.Expires) <= time.Now().Unix()+60 {
		if a.Refresh == "" {
			return errors.New("connect ChatGPT in Providers & keys > OpenAI")
		}
		a, err = exchange(req.Context(), a, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {a.Refresh}}, "")
		if err != nil {
			return err
		}
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}
	req.Header.Set("Authorization", "Bearer "+a.Access)
	return nil
}

// Model describes a visible plan model (CFG-45d). MaxContextWindow is an
// optional ceiling, never permission to exceed ContextWindow.
type Model struct {
	Slug, Visibility string
	ContextWindow    int              `json:"context_window"`
	MaxContextWindow int              `json:"max_context_window"`
	InputModalities  []string         `json:"input_modalities"`
	Reasoning        []ReasoningLevel `json:"supported_reasoning_levels"`
	Parallel         *bool            `json:"supports_parallel_tool_calls"`
	Search           *bool            `json:"supports_search_tool"`
}

// ReasoningLevel is an effort that the plan accepts for one model.
type ReasoningLevel struct{ Effort string }

// Keep plan metadata separate from OpenAI API-key models with the same ID.
// A picker refresh replaces the snapshot. Login and logout discard it.
var catalog struct {
	fetch sync.Mutex
	sync.RWMutex
	models map[string]Model
	until  time.Time
}

func clearCatalog() {
	catalog.fetch.Lock()
	defer catalog.fetch.Unlock()
	catalog.Lock()
	defer catalog.Unlock()
	catalog.models = nil
	catalog.until = time.Time{}
}

// Lookup returns read-only metadata from the latest plan listing.
func Lookup(slug string) Model {
	catalog.RLock()
	defer catalog.RUnlock()
	return catalog.models[slug]
}

// Prime also covers starting a conversation before opening the picker.
// Discovery failures leave chat usable with Blitz's normal estimates.
func Prime(ctx context.Context) {
	catalog.fetch.Lock()
	defer catalog.fetch.Unlock()
	if time.Now().Before(catalog.until) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err := fetchModels(ctx); err != nil && ctx.Err() == nil {
		catalog.until = time.Now().Add(15 * time.Second)
	}
}

// Models lists models visible to this account in server preference order.
func Models(ctx context.Context) ([]string, error) {
	catalog.fetch.Lock()
	defer catalog.fetch.Unlock()
	return fetchModels(ctx)
}

func fetchModels(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", Base+"/models", nil)
	if err != nil {
		return nil, err
	}
	if err = Authorize(req); err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("ChatGPT model list returned HTTP %d", res.StatusCode)
	}
	var data struct {
		Models []Model
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&data); err != nil {
		return nil, err
	}
	var out []string
	visible := make(map[string]Model)
	for _, m := range data.Models {
		if m.Visibility == "list" && strings.TrimSpace(m.Slug) != "" {
			if _, seen := visible[m.Slug]; seen {
				continue
			}
			visible[m.Slug] = m
			out = append(out, m.Slug)
		}
	}
	catalog.Lock()
	catalog.models = visible
	catalog.until = time.Now().Add(5 * time.Minute)
	catalog.Unlock()
	if len(out) == 0 {
		return nil, errors.New("no models available for this ChatGPT account")
	}
	return out, nil
}
