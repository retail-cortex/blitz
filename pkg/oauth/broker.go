// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
)

// ErrBrokerClosed indicates a lease was requested after TokenBroker.Close.
var ErrBrokerClosed = errors.New("oauth token broker is closed")

// TokenSource is the narrow consumer-side seam used by TokenBroker to resolve
// fresh short-lived OAuth access tokens (satisfied by *Manager).
type TokenSource interface {
	GetAccessToken(ctx context.Context, providerID string, requiredScopes []string) (Token, error)
}

// Lease represents a scoped, revocable bearer credential granting a single
// plugin access to a fixed set of OAuth providers and scopes via TokenBroker
// (Implements: OAUTH-11, OAUTH-12).
type Lease struct {
	ID        string
	Plugin    string
	Token     string
	URL       string
	Providers map[string][]string
}

type brokerLease struct {
	id         string
	plugin     string
	tokenBytes []byte
	providers  map[string][]string
}

// TokenBroker serves short-lived OAuth access tokens over a lazily started
// 127.0.0.1:0 loopback HTTP server, enforcing constant-time bearer validation
// and strict per-lease provider least-privilege (Implements: OAUTH-11, OAUTH-12).
type TokenBroker struct {
	source TokenSource

	mu      sync.Mutex
	closed  bool
	url     string
	srv     *http.Server
	srvDone chan struct{}
	leases  map[string]*brokerLease
}

// NewTokenBroker constructs a lazily started TokenBroker backed by source.
func NewTokenBroker(source TokenSource) *TokenBroker {
	return &TokenBroker{
		source: source,
		leases: make(map[string]*brokerLease),
	}
}

// IssueLease mints a 32-byte random bearer token scoped strictly to providers
// (provider ID -> required scopes), starts the loopback HTTP server on first
// use, and registers the bearer token with pkg/redact.Remember
// (Implements: OAUTH-11, OAUTH-12).
func (b *TokenBroker) IssueLease(pluginName string, providers map[string][]string) (Lease, error) {
	if b.source == nil {
		return Lease{}, errors.New("oauth token broker has no token source")
	}
	if len(providers) == 0 {
		return Lease{}, fmt.Errorf("%w: lease requires at least one provider", ErrInvalidConfig)
	}
	cloned := make(map[string][]string, len(providers))
	for id, scopes := range providers {
		if !config.ValidOAuthProviderID(id) {
			return Lease{}, fmt.Errorf("%w: invalid provider ID %q in lease", ErrInvalidConfig, id)
		}
		cloned[id] = normalizeScopes(scopes)
	}

	token := randomToken(32)
	idBytes := make([]byte, 16)
	_, _ = rand.Read(idBytes)
	id := hex.EncodeToString(idBytes)

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return Lease{}, ErrBrokerClosed
	}
	if err := b.ensureStartedLocked(); err != nil {
		return Lease{}, err
	}

	redact.Remember(token)
	b.leases[id] = &brokerLease{
		id:         id,
		plugin:     pluginName,
		tokenBytes: []byte(token),
		providers:  cloned,
	}

	return Lease{
		ID:        id,
		Plugin:    pluginName,
		Token:     token,
		URL:       b.url,
		Providers: cloneProviderScopes(cloned),
	}, nil
}

func (b *TokenBroker) ensureStartedLocked() error {
	if b.srv != nil {
		return nil
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("starting oauth token broker listener: %w", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	mux := http.NewServeMux()
	mux.HandleFunc("/oauth/token", b.handleToken)
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()
	b.srv = srv
	b.srvDone = done
	b.url = fmt.Sprintf("http://127.0.0.1:%d/oauth/token", port)
	return nil
}

// RevokeLease immediately invalidates the lease with the given ID.
func (b *TokenBroker) RevokeLease(id string) {
	b.mu.Lock()
	delete(b.leases, id)
	b.mu.Unlock()
}

// RevokePlugin immediately invalidates every active lease issued for plugin
// and returns the number of leases revoked (Implements: OAUTH-11, OAUTH-12).
func (b *TokenBroker) RevokePlugin(plugin string) int {
	if b == nil || plugin == "" {
		return 0
	}
	b.mu.Lock()
	revoked := 0
	for id, l := range b.leases {
		if l.plugin == plugin {
			delete(b.leases, id)
			revoked++
		}
	}
	b.mu.Unlock()
	return revoked
}

// Close revokes all active leases and cleanly shuts down the loopback server.
func (b *TokenBroker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	clear(b.leases)
	srv := b.srv
	done := b.srvDone
	b.mu.Unlock()

	if srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := srv.Shutdown(ctx)
	if err != nil {
		_ = srv.Close()
	}
	<-done
	return err
}

func (b *TokenBroker) authenticate(authHeader string) (*brokerLease, bool) {
	const prefix = "Bearer "
	if !strings.HasPrefix(authHeader, prefix) {
		return nil, false
	}
	presented := []byte(strings.TrimSpace(authHeader[len(prefix):]))
	if len(presented) == 0 {
		return nil, false
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, false
	}
	var matched *brokerLease
	for _, lease := range b.leases {
		if subtle.ConstantTimeCompare(lease.tokenBytes, presented) == 1 {
			matched = lease
		}
	}
	if matched == nil {
		return nil, false
	}
	return matched, true
}

type brokerTokenPayload struct {
	Provider    string     `json:"provider"`
	AccessToken string     `json:"access_token"`
	TokenType   string     `json:"token_type"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Scopes      []string   `json:"scopes,omitempty"`
}

func (b *TokenBroker) handleToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")

	if r.Method != http.MethodGet {
		writeBrokerError(w, http.StatusMethodNotAllowed, "method_not_allowed", "only GET is supported")
		return
	}
	lease, ok := b.authenticate(r.Header.Get("Authorization"))
	if !ok {
		writeBrokerError(w, http.StatusUnauthorized, "invalid_lease", "missing or invalid broker token")
		return
	}
	providerID := strings.TrimSpace(r.URL.Query().Get("provider"))
	if providerID == "" {
		writeBrokerError(w, http.StatusBadRequest, "missing_provider", "provider query parameter is required")
		return
	}
	requiredScopes, allowed := lease.providers[providerID]
	if !allowed {
		writeBrokerError(w, http.StatusForbidden, "provider_not_allowed", fmt.Sprintf("plugin %q is not authorized for provider %q", lease.plugin, providerID))
		return
	}

	tok, err := b.source.GetAccessToken(r.Context(), providerID, requiredScopes)
	if err != nil {
		writeTokenSourceError(w, err)
		return
	}
	redact.Remember(tok.AccessToken)

	payload := brokerTokenPayload{
		Provider:    tok.Provider,
		AccessToken: tok.AccessToken,
		TokenType:   tok.TokenType,
		Scopes:      slices.Clone(tok.Scopes),
	}
	if !tok.ExpiresAt.IsZero() {
		exp := tok.ExpiresAt.UTC()
		payload.ExpiresAt = &exp
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeTokenSourceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotConnected):
		writeBrokerError(w, http.StatusNotFound, "oauth_not_connected", err.Error())
	case errors.Is(err, ErrReauthRequired):
		writeBrokerError(w, http.StatusUnauthorized, "oauth_reauth_required", err.Error())
	case errors.Is(err, ErrInsufficientScopes):
		writeBrokerError(w, http.StatusForbidden, "oauth_insufficient_scopes", err.Error())
	default:
		writeBrokerError(w, http.StatusBadGateway, "oauth_token_error", err.Error())
	}
}

func writeBrokerError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error":             code,
		"error_description": msg,
	})
}

func cloneProviderScopes(src map[string][]string) map[string][]string {
	dst := make(map[string][]string, len(src))
	for k, v := range src {
		dst[k] = slices.Clone(v)
	}
	return dst
}
