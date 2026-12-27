// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/signedin"
	"golang.org/x/oauth2"
)

type handshakeState struct {
	mu        sync.Mutex
	expected  []byte
	createdAt time.Time
	ttl       time.Duration
	used      bool
}

func newHandshakeState(expected string, createdAt time.Time, ttl time.Duration) *handshakeState {
	return &handshakeState{
		expected:  []byte(expected),
		createdAt: createdAt,
		ttl:       ttl,
	}
}

// validate enforces single-use, 5-minute TTL, and constant-time equality on the
// OAuth callback state parameter (Implements: OAUTH-05).
func (h *handshakeState) validate(got string, now time.Time) (expired bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.used {
		return false, ErrStateMismatch
	}
	if now.Sub(h.createdAt) > h.ttl {
		return true, ErrStateMismatch
	}
	if subtle.ConstantTimeCompare([]byte(got), h.expected) != 1 {
		return false, ErrStateMismatch
	}
	h.used = true
	return false, nil
}

type callbackResult struct {
	query url.Values
	err   error
}

type callbackSession struct {
	redirectURI string
	state       string
	verifier    string
	hs          *handshakeState
	cbCh        <-chan callbackResult
	stop        func()
}

// startCallbackSession binds an ephemeral loopback listener strictly to
// 127.0.0.1:<port> and serves /auth/<id>/callback with pkg/signedin HTML
// (Implements: OAUTH-05, OAUTH-06).
func (m *Manager) startCallbackSession(spec ProviderSpec) (*callbackSession, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", spec.RedirectPort))
	if err != nil {
		return nil, fmt.Errorf("binding loopback callback listener: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	callbackPath := "/auth/" + spec.ID + "/callback"
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", port, callbackPath)

	state := randomToken(32)
	verifier := oauth2.GenerateVerifier()
	hs := newHandshakeState(state, m.now(), m.stateTTL)

	cbCh := make(chan callbackResult, 1)
	srv := &http.Server{
		Handler:           m.callbackHandler(spec, callbackPath, hs, cbCh),
		ReadHeaderTimeout: 10 * time.Second,
	}
	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		_ = srv.Serve(ln)
	}()
	stop := sync.OnceFunc(func() {
		signedin.Close(srv)
		<-srvDone
	})

	return &callbackSession{
		redirectURI: redirectURI,
		state:       state,
		verifier:    verifier,
		hs:          hs,
		cbCh:        cbCh,
		stop:        stop,
	}, nil
}

func (m *Manager) callbackHandler(spec ProviderSpec, callbackPath string, hs *handshakeState, cbCh chan<- callbackResult) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		expired, err := hs.validate(q.Get("state"), m.now())
		if err != nil {
			signedin.Write(w, http.StatusBadRequest, signedin.Page{
				Title:   "Connection failed",
				Message: "The authorization state is invalid, expired, or already used. Please retry from Blitz.",
				Failed:  true,
				Open:    true,
			})
			if expired {
				select {
				case cbCh <- callbackResult{err: ErrStateMismatch}:
				default:
				}
			}
			return
		}
		if authErr := q.Get("error"); authErr != "" {
			signedin.Write(w, http.StatusOK, signedin.Page{
				Title:   "Connection cancelled",
				Message: fmt.Sprintf("%s declined the authorization request (%s).", spec.DisplayName, authErr),
				Failed:  true,
				Open:    true,
			})
		} else {
			signedin.Write(w, http.StatusOK, signedin.Page{
				Title:   "Connected",
				Message: fmt.Sprintf("%s is now connected to Blitz. You can close this tab.", spec.DisplayName),
				Open:    true,
			})
		}
		select {
		case cbCh <- callbackResult{query: q}:
		default:
		}
	})
}

func waitForOAuthCallback(
	ctx context.Context,
	hs *handshakeState,
	nowFn func() time.Time,
	cbCh <-chan callbackResult,
	pasted <-chan string,
) (url.Values, error) {
	for {
		select {
		case res := <-cbCh:
			return res.query, res.err
		case raw, ok := <-pasted:
			if !ok {
				pasted = nil
				continue
			}
			u, err := url.Parse(strings.TrimSpace(raw))
			if err != nil || u.RawQuery == "" {
				return nil, ErrStateMismatch
			}
			q := u.Query()
			if _, err := hs.validate(q.Get("state"), nowFn()); err != nil {
				return nil, err
			}
			return q, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func buildAuthURL(spec ProviderSpec, redirectURI, state, verifier string, scopes []string) (string, error) {
	u, err := url.Parse(spec.AuthURL)
	if err != nil {
		return "", fmt.Errorf("%w: invalid auth_url: %w", ErrInvalidConfig, err)
	}
	q := u.Query()
	keys := make([]string, 0, len(spec.ExtraAuthParams))
	for k := range spec.ExtraAuthParams {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		q.Set(k, spec.ExtraAuthParams[k])
	}
	q.Set("response_type", "code")
	q.Set("client_id", spec.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	if len(scopes) > 0 {
		if spec.SlackV2 {
			q.Set("scope", strings.Join(scopes, ","))
		} else {
			q.Set("scope", strings.Join(scopes, " "))
		}
	}
	if spec.PKCE {
		q.Set("code_challenge", oauth2.S256ChallengeFromVerifier(verifier))
		q.Set("code_challenge_method", "S256")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func randomToken(nBytes int) string {
	buf := make([]byte, nBytes)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}
