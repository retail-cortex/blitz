// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubTokenSource struct {
	mu      sync.Mutex
	tokens  map[string]Token
	errs    map[string]error
	lastReq map[string][]string
}

func (s *stubTokenSource) GetAccessToken(_ context.Context, providerID string, requiredScopes []string) (Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastReq == nil {
		s.lastReq = make(map[string][]string)
	}
	s.lastReq[providerID] = append([]string(nil), requiredScopes...)
	if err := s.errs[providerID]; err != nil {
		return Token{}, err
	}
	tok, ok := s.tokens[providerID]
	if !ok {
		return Token{}, ErrNotConnected
	}
	return tok, nil
}

func brokerRequest(t *testing.T, method, rawURL, authHeader string) (*http.Response, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), method, rawURL, nil)
	require.NoError(t, err)
	if authHeader != "" {
		req.Header.Set("Authorization", authHeader)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	var payload map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&payload)
	return resp, payload
}

// TestTokenBrokerLeastPrivilegeAndAuth verifies scoped bearer leases,
// constant-time authentication, 403 Forbidden for undeclared providers,
// Cache-Control: no-store, redaction, and lease revocation (Implements: OAUTH-11, OAUTH-12).
func TestTokenBrokerLeastPrivilegeAndAuth(t *testing.T) {
	t.Parallel()

	exp := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	src := &stubTokenSource{
		tokens: map[string]Token{
			"google": {
				Provider:    "google",
				AccessToken: "broker-google-access-token-123456",
				TokenType:   "Bearer",
				ExpiresAt:   exp,
				Scopes:      []string{"gmail.readonly"},
			},
			"github": {
				Provider:    "github",
				AccessToken: "broker-github-static-token-654321",
				TokenType:   "Bearer",
				Scopes:      []string{"repo"},
			},
		},
		errs: map[string]error{
			"expired_idp": ErrReauthRequired,
			"scoped_idp":  &InsufficientScopesError{Provider: "scoped_idp", Missing: []string{"write"}},
			"down_idp":    errors.New("upstream 503"),
		},
	}

	broker := NewTokenBroker(src)
	t.Cleanup(func() { require.NoError(t, broker.Close()) })

	lease, err := broker.IssueLease("gmail-mcp", map[string][]string{
		"google":      {"gmail.readonly"},
		"github":      {"repo"},
		"unconnected": nil,
		"expired_idp": nil,
		"scoped_idp":  {"write"},
		"down_idp":    nil,
	})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(lease.URL, "http://127.0.0.1:"))
	assert.True(t, strings.HasSuffix(lease.URL, "/oauth/token"))
	assert.GreaterOrEqual(t, len(lease.Token), 40)

	// Bearer lease token must be registered with redact.Remember (OAUTH-12).
	assert.Equal(t, "hdr=Bearer [REDACTED]", redact.Mask("hdr=Bearer "+lease.Token))

	// Mutating returned lease map must not widen broker permissions.
	lease.Providers["slack"] = []string{"chat:write"}

	cases := []struct {
		name       string
		method     string
		query      string
		auth       string
		wantStatus int
		wantError  string
		checkBody  func(t *testing.T, body map[string]any)
	}{
		{
			name:       "authorized provider returns access token JSON",
			method:     http.MethodGet,
			query:      "?provider=google",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusOK,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				assert.Equal(t, "google", body["provider"])
				assert.Equal(t, "broker-google-access-token-123456", body["access_token"])
				assert.Equal(t, "Bearer", body["token_type"])
				assert.Equal(t, exp.Format(time.RFC3339), body["expires_at"])
			},
		},
		{
			name:       "non-expiring provider omits expires_at",
			method:     http.MethodGet,
			query:      "?provider=github",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusOK,
			checkBody: func(t *testing.T, body map[string]any) {
				t.Helper()
				assert.Equal(t, "broker-github-static-token-654321", body["access_token"])
				assert.NotContains(t, body, "expires_at")
			},
		},
		{
			name:       "undeclared provider rejected with 403 Forbidden",
			method:     http.MethodGet,
			query:      "?provider=slack",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusForbidden,
			wantError:  "provider_not_allowed",
		},
		{
			name:       "missing Authorization header returns 401",
			method:     http.MethodGet,
			query:      "?provider=google",
			auth:       "",
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid_lease",
		},
		{
			name:       "wrong bearer token returns 401",
			method:     http.MethodGet,
			query:      "?provider=google",
			auth:       "Bearer wrong-token-value",
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid_lease",
		},
		{
			name:       "empty bearer token returns 401",
			method:     http.MethodGet,
			query:      "?provider=google",
			auth:       "Bearer   ",
			wantStatus: http.StatusUnauthorized,
			wantError:  "invalid_lease",
		},
		{
			name:       "missing provider query param returns 400",
			method:     http.MethodGet,
			query:      "",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusBadRequest,
			wantError:  "missing_provider",
		},
		{
			name:       "POST method rejected with 405",
			method:     http.MethodPost,
			query:      "?provider=google",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusMethodNotAllowed,
			wantError:  "method_not_allowed",
		},
		{
			name:       "unconnected provider maps to 404",
			method:     http.MethodGet,
			query:      "?provider=unconnected",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusNotFound,
			wantError:  "oauth_not_connected",
		},
		{
			name:       "reauth required maps to 401",
			method:     http.MethodGet,
			query:      "?provider=expired_idp",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusUnauthorized,
			wantError:  "oauth_reauth_required",
		},
		{
			name:       "insufficient scopes maps to 403",
			method:     http.MethodGet,
			query:      "?provider=scoped_idp",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusForbidden,
			wantError:  "oauth_insufficient_scopes",
		},
		{
			name:       "upstream failure maps to 502",
			method:     http.MethodGet,
			query:      "?provider=down_idp",
			auth:       "Bearer " + lease.Token,
			wantStatus: http.StatusBadGateway,
			wantError:  "oauth_token_error",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := brokerRequest(t, tc.method, lease.URL+tc.query, tc.auth)
			assert.Equal(t, tc.wantStatus, resp.StatusCode)
			assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
			if tc.wantError != "" {
				assert.Equal(t, tc.wantError, body["error"])
				return
			}
			if tc.checkBody != nil {
				tc.checkBody(t, body)
			}
		})
	}

	// Revoking lease immediately invalidates bearer token.
	broker.RevokeLease(lease.ID)
	resp, body := brokerRequest(t, http.MethodGet, lease.URL+"?provider=google", "Bearer "+lease.Token)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, "invalid_lease", body["error"])
}

// TestTokenBrokerLifecycleAndValidation verifies lazy startup, input
// validation, idempotent Close, and rejection after Close (Implements: OAUTH-11).
func TestTokenBrokerLifecycleAndValidation(t *testing.T) {
	t.Parallel()

	// Closing a broker that never issued a lease succeeds cleanly.
	idle := NewTokenBroker(&stubTokenSource{})
	require.NoError(t, idle.Close())
	require.NoError(t, idle.Close())

	_, err := idle.IssueLease("p", map[string][]string{"google": nil})
	require.ErrorIs(t, err, ErrBrokerClosed)

	// Nil source and invalid lease inputs fail cleanly.
	noSrc := NewTokenBroker(nil)
	_, err = noSrc.IssueLease("p", map[string][]string{"google": nil})
	require.ErrorContains(t, err, "no token source")

	b := NewTokenBroker(&stubTokenSource{})
	t.Cleanup(func() { require.NoError(t, b.Close()) })

	_, err = b.IssueLease("p", nil)
	require.ErrorIs(t, err, ErrInvalidConfig)

	_, err = b.IssueLease("p", map[string][]string{"Invalid.ID": nil})
	require.ErrorIs(t, err, ErrInvalidConfig)

	// Issuing multiple leases reuses the single lazily started loopback server.
	l1, err := b.IssueLease("p1", map[string][]string{"google": nil})
	require.NoError(t, err)
	l2, err := b.IssueLease("p2", map[string][]string{"github": nil})
	require.NoError(t, err)
	assert.Equal(t, l1.URL, l2.URL)
	assert.NotEqual(t, l1.ID, l2.ID)
	assert.NotEqual(t, l1.Token, l2.Token)

	// Closed broker rejects authenticate calls.
	require.NoError(t, b.Close())
	_, ok := b.authenticate("Bearer " + l1.Token)
	assert.False(t, ok)
}

// TestTokenBrokerWithManagerEndToEnd exercises TokenBroker wired directly to
// Manager with concurrent plugin fetches under -race (Implements: OAUTH-08, OAUTH-11, OAUTH-12).
func TestTokenBrokerWithManagerEndToEnd(t *testing.T) {
	t.Parallel()

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "e2e-fresh-access-token-123456",
			"token_type":   "Bearer",
			"expires_in":   3600,
			"scope":        "gmail.readonly",
		})
	}))
	t.Cleanup(idp.Close)

	store := &secrets.Memory{}
	clk := newFakeClock(time.Date(2026, 12, 26, 15, 0, 0, 0, time.UTC))
	require.NoError(t, saveRecord(store, "google", storedRecord{
		RefreshToken: "e2e-refresh-token-123456",
		Account:      "eve@example.com",
		Scopes:       []string{"gmail.readonly"},
		UpdatedAt:    clk.Now(),
	}))
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"google": {
				AuthURL:  idp.URL + "/auth",
				TokenURL: idp.URL + "/token",
				ClientID: "g-cid",
			},
		},
	}
	mgr := newTestManager(t, store, clk, cfg, idp.Client())
	broker := NewTokenBroker(mgr)
	t.Cleanup(func() { require.NoError(t, broker.Close()) })

	lease, err := broker.IssueLease("mail-mcp", map[string][]string{"google": {"gmail.readonly"}})
	require.NoError(t, err)

	const callers = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, body := brokerRequest(t, http.MethodGet, lease.URL+"?provider=google", "Bearer "+lease.Token)
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			assert.Equal(t, "e2e-fresh-access-token-123456", body["access_token"])
		}()
	}
	close(start)
	wg.Wait()
}

// TestTokenBrokerRevokePlugin verifies bulk revocation of all leases owned by
// one plugin while leaving other plugins' leases active (Implements: OAUTH-11, OAUTH-12).
func TestTokenBrokerRevokePlugin(t *testing.T) {
	t.Parallel()

	src := &stubTokenSource{
		tokens: map[string]Token{
			"google": {Provider: "google", AccessToken: "tok-google-123456", TokenType: "Bearer"},
			"github": {Provider: "github", AccessToken: "tok-github-654321", TokenType: "Bearer"},
		},
	}
	broker := NewTokenBroker(src)
	t.Cleanup(func() { require.NoError(t, broker.Close()) })

	var nilBroker *TokenBroker
	assert.Equal(t, 0, nilBroker.RevokePlugin("gmail"))
	assert.Equal(t, 0, broker.RevokePlugin(""))
	assert.Equal(t, 0, broker.RevokePlugin("nonexistent"))

	l1, err := broker.IssueLease("gmail", map[string][]string{"google": {"gmail.readonly"}})
	require.NoError(t, err)
	l2, err := broker.IssueLease("gmail", map[string][]string{"google": {"gmail.send"}})
	require.NoError(t, err)
	other, err := broker.IssueLease("github-bot", map[string][]string{"github": {"repo"}})
	require.NoError(t, err)

	assert.Equal(t, 2, broker.RevokePlugin("gmail"))
	assert.Equal(t, 0, broker.RevokePlugin("gmail"))

	for _, revoked := range []Lease{l1, l2} {
		resp, body := brokerRequest(t, http.MethodGet, revoked.URL+"?provider=google", "Bearer "+revoked.Token)
		assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
		assert.Equal(t, "invalid_lease", body["error"])
	}

	resp, body := brokerRequest(t, http.MethodGet, other.URL+"?provider=github", "Bearer "+other.Token)
	assert.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Equal(t, "tok-github-654321", body["access_token"])
}
