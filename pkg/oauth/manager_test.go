// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newTestManager(t *testing.T, store secrets.Store, clk *fakeClock, cfg config.OAuthConfig, client *http.Client) *Manager {
	t.Helper()
	return NewManager(
		WithStore(store),
		WithClock(clk.Now),
		WithHTTPClient(client),
		WithConfigLoader(func() config.OAuthConfig { return cfg }),
		WithAllowLoopbackHTTP(true),
	)
}

func parseAuthRedirect(t *testing.T, authURL string) (redirectURI, state, challenge, method string) {
	t.Helper()
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	return q.Get("redirect_uri"), q.Get("state"), q.Get("code_challenge"), q.Get("code_challenge_method")
}

// TestConnectPKCEFlowKeychainSeparationAndRedaction verifies PKCE S256
// verification, loopback 127.0.0.1 signedin callback, compact keychain record
// (never persisting short-lived access/ID tokens), account labeling, and
// redact.Remember registration (Implements: OAUTH-05, OAUTH-06, OAUTH-07, OAUTH-12).
func TestConnectPKCEFlowKeychainSeparationAndRedaction(t *testing.T) {
	t.Parallel()

	const (
		issuedAccess  = "ya29.shortlived-access-token-secret-998877"
		issuedRefresh = "1//refresh-token-secret-1122334455"
	)

	var (
		mu             sync.Mutex
		gotChallenge   string
		gotVerifier    string
		gotRedirectURI string
	)

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			require.NoError(t, r.ParseForm())
			mu.Lock()
			gotVerifier = r.Form.Get("code_verifier")
			gotRedirectURI = r.Form.Get("redirect_uri")
			mu.Unlock()
			assert.Equal(t, "authorization_code", r.Form.Get("grant_type"))
			assert.Equal(t, "auth-code-42", r.Form.Get("code"))
			assert.Equal(t, "google-client-id", r.Form.Get("client_id"))
			assert.Equal(t, "google-client-sec", r.Form.Get("client_secret"))
			assert.Equal(t, "application/json", r.Header.Get("Accept"))

			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  issuedAccess,
				"refresh_token": issuedRefresh,
				"id_token":      "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiIxMjMifQ.sig",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"scope":         "https://www.googleapis.com/auth/gmail.readonly https://www.googleapis.com/auth/calendar.readonly",
			})
		case "/userinfo":
			assert.Equal(t, "Bearer "+issuedAccess, r.Header.Get("Authorization"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"email": "alice@gmail.com"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idp.Close)

	store := &secrets.Memory{}
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"google": {
				AuthURL:      idp.URL + "/auth",
				TokenURL:     idp.URL + "/token",
				UserInfoURL:  idp.URL + "/userinfo",
				ClientID:     "google-client-id",
				ClientSecret: "google-client-sec",
			},
		},
	}
	mgr := newTestManager(t, store, clk, cfg, idp.Client())

	var callbackHTML string
	var callbackCSP string
	st, err := mgr.Connect(context.Background(), "google", []string{"https://www.googleapis.com/auth/calendar.readonly"}, func(authURL string) {
		redir, state, challenge, method := parseAuthRedirect(t, authURL)
		assert.Equal(t, "S256", method)
		assert.NotEmpty(t, challenge)
		assert.True(t, strings.HasPrefix(redir, "http://127.0.0.1:"), "callback must bind 127.0.0.1")
		assert.True(t, strings.HasSuffix(redir, "/auth/google/callback"))

		mu.Lock()
		gotChallenge = challenge
		mu.Unlock()

		// Wrong state must be rejected with 400 and not consume the handshake.
		badResp, badErr := idp.Client().Get(redir + "?code=bad&state=wrong-state")
		require.NoError(t, badErr)
		_ = badResp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, badResp.StatusCode)

		// Unknown path returns 404.
		u, _ := url.Parse(redir)
		nfResp, nfErr := idp.Client().Get("http://" + u.Host + "/other")
		require.NoError(t, nfErr)
		_ = nfResp.Body.Close()
		assert.Equal(t, http.StatusNotFound, nfResp.StatusCode)

		// Valid callback completes handshake and serves signedin HTML page.
		resp, cbErr := idp.Client().Get(redir + "?code=auth-code-42&state=" + url.QueryEscape(state))
		require.NoError(t, cbErr)
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, readErr)
		assert.Equal(t, http.StatusOK, resp.StatusCode)
		callbackHTML = string(body)
		callbackCSP = resp.Header.Get("Content-Security-Policy")
	}, nil)
	require.NoError(t, err)

	// Verify PKCE S256 match between challenge sent to AuthURL and verifier sent to TokenURL.
	mu.Lock()
	assert.Equal(t, gotChallenge, oauth2.S256ChallengeFromVerifier(gotVerifier))
	assert.True(t, strings.HasPrefix(gotRedirectURI, "http://127.0.0.1:"))
	mu.Unlock()

	assert.Contains(t, callbackHTML, "blitz://show")
	assert.Contains(t, callbackCSP, "default-src 'none'")

	assert.True(t, st.Connected)
	assert.Equal(t, "alice@gmail.com", st.Account)
	assert.Equal(t, "memory", st.StoreKind)
	assert.True(t, st.HasClientSecret)

	// Keychain record MUST NOT contain short-lived access_token or id_token (OAUTH-07).
	rawRecord, err := store.Get(KeychainKey("google"))
	require.NoError(t, err)
	assert.Contains(t, rawRecord, issuedRefresh)
	assert.NotContains(t, rawRecord, issuedAccess)
	assert.NotContains(t, rawRecord, "eyJhbGciOiJSUzI1NiJ9")

	// Tokens must be registered with pkg/redact.Remember (OAUTH-12).
	assert.Equal(t, "tok=[REDACTED] ref=[REDACTED]", redact.Mask("tok="+issuedAccess+" ref="+issuedRefresh))

	// GetAccessToken serves cached volatile token without hitting token endpoint again.
	tok, err := mgr.GetAccessToken(context.Background(), "google", []string{"https://www.googleapis.com/auth/gmail.readonly"})
	require.NoError(t, err)
	assert.Equal(t, issuedAccess, tok.AccessToken)
	assert.Equal(t, "Bearer", tok.TokenType)
	assert.Equal(t, clk.Now().Add(time.Hour).UTC(), tok.ExpiresAt)
}

// TestConnectStateSingleUseExpiryAndPastedFlow verifies single-use state,
// 5-minute state TTL expiration, and SSH pasted-URL sign-in (Implements: OAUTH-05, OAUTH-06).
func TestConnectStateSingleUseExpiryAndPastedFlow(t *testing.T) {
	t.Parallel()

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "pasted-access-token-123456",
			"refresh_token": "pasted-refresh-token-123456",
			"token_type":    "Bearer",
			"expires_in":    1800,
			"scope":         "read",
		})
	}))
	t.Cleanup(idp.Close)

	baseCfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"custom": {
				AuthURL:  idp.URL + "/auth",
				TokenURL: idp.URL + "/token",
				ClientID: "cid",
				Scopes:   []string{"read"},
			},
		},
	}

	t.Run("pasted SSH callback URL succeeds", func(t *testing.T) {
		t.Parallel()
		store := &secrets.Memory{}
		clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		mgr := newTestManager(t, store, clk, baseCfg, idp.Client())

		pasted := make(chan string, 1)
		st, err := mgr.Connect(context.Background(), "custom", nil, func(authURL string) {
			redir, state, _, _ := parseAuthRedirect(t, authURL)
			pasted <- redir + "?code=ssh-code&state=" + url.QueryEscape(state)
		}, pasted)
		require.NoError(t, err)
		assert.True(t, st.Connected)
	})

	t.Run("pasted URL with wrong state fails with ErrStateMismatch", func(t *testing.T) {
		t.Parallel()
		store := &secrets.Memory{}
		clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		mgr := newTestManager(t, store, clk, baseCfg, idp.Client())

		pasted := make(chan string, 1)
		_, err := mgr.Connect(context.Background(), "custom", nil, func(authURL string) {
			redir, _, _, _ := parseAuthRedirect(t, authURL)
			pasted <- redir + "?code=ssh-code&state=tampered"
		}, pasted)
		require.ErrorIs(t, err, ErrStateMismatch)
	})

	t.Run("expired state after 5m TTL rejected on HTTP callback", func(t *testing.T) {
		t.Parallel()
		store := &secrets.Memory{}
		clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		mgr := newTestManager(t, store, clk, baseCfg, idp.Client())

		_, err := mgr.Connect(context.Background(), "custom", nil, func(authURL string) {
			redir, state, _, _ := parseAuthRedirect(t, authURL)
			clk.Advance(5*time.Minute + time.Second)
			resp, reqErr := idp.Client().Get(redir + "?code=late&state=" + url.QueryEscape(state))
			require.NoError(t, reqErr)
			_ = resp.Body.Close()
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		}, nil)
		require.ErrorIs(t, err, ErrStateMismatch)
	})

	t.Run("handshake state is strictly single-use", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
		hs := newHandshakeState("expected-state-xyz", now, 5*time.Minute)

		expired, err := hs.validate("expected-state-xyz", now.Add(time.Minute))
		require.NoError(t, err)
		assert.False(t, expired)

		// Replay of the exact same valid state must be rejected.
		_, err = hs.validate("expected-state-xyz", now.Add(time.Minute))
		require.ErrorIs(t, err, ErrStateMismatch)
	})

	t.Run("authorization refusal and fixed redirect port", func(t *testing.T) {
		t.Parallel()
		// Find a free port, release it, and configure RedirectPort.
		probeLn, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		port := probeLn.Addr().(*net.TCPAddr).Port
		require.NoError(t, probeLn.Close())

		cfg := config.OAuthConfig{
			Providers: map[string]config.OAuthProviderConfig{
				"custom": {
					AuthURL:      idp.URL + "/auth",
					TokenURL:     idp.URL + "/token",
					ClientID:     "cid",
					RedirectPort: port,
				},
			},
		}
		store := &secrets.Memory{}
		clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		mgr := newTestManager(t, store, clk, cfg, idp.Client())

		closedPasted := make(chan string)
		close(closedPasted)

		_, err = mgr.Connect(context.Background(), "custom", nil, func(authURL string) {
			redir, state, _, _ := parseAuthRedirect(t, authURL)
			u, parseErr := url.Parse(redir)
			require.NoError(t, parseErr)
			assert.Equal(t, net.JoinHostPort("127.0.0.1", u.Port()), u.Host)
			resp, cbErr := idp.Client().Get(redir + "?error=access_denied&error_description=user+denied&state=" + url.QueryEscape(state))
			require.NoError(t, cbErr)
			_ = resp.Body.Close()
		}, closedPasted)
		require.ErrorContains(t, err, "access_denied")
	})
}

// TestProviderAdaptersGitHubAndSlackV2 verifies GitHub JSON/non-expiring tokens
// and Slack OAuth v2 response parsing (Implements: OAUTH-01, OAUTH-07).
func TestProviderAdaptersGitHubAndSlackV2(t *testing.T) {
	t.Parallel()

	t.Run("github Accept JSON and non-expiring static token persistence", func(t *testing.T) {
		t.Parallel()
		const ghToken = "gho_nonexpiringgithubtoken1234567890"
		idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/token":
				assert.Equal(t, "application/json", r.Header.Get("Accept"))
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": ghToken,
					"token_type":   "bearer",
					"scope":        "repo,read:user",
				})
			case "/user":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"login": "octocat"})
			}
		}))
		t.Cleanup(idp.Close)

		store := &secrets.Memory{}
		clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		cfg := config.OAuthConfig{
			Providers: map[string]config.OAuthProviderConfig{
				"github": {
					AuthURL:     idp.URL + "/auth",
					TokenURL:    idp.URL + "/token",
					UserInfoURL: idp.URL + "/user",
					ClientID:    "gh-cid",
				},
			},
		}
		mgr := newTestManager(t, store, clk, cfg, idp.Client())
		pasted := make(chan string, 1)
		st, err := mgr.Connect(context.Background(), "github", nil, func(authURL string) {
			redir, state, _, _ := parseAuthRedirect(t, authURL)
			pasted <- redir + "?code=gh-code&state=" + url.QueryEscape(state)
		}, pasted)
		require.NoError(t, err)
		assert.Equal(t, "octocat", st.Account)
		assert.ElementsMatch(t, []string{"repo", "read:user"}, st.Scopes)

		// Cold manager (empty volatile memory) still serves non-expiring static token from keychain.
		coldMgr := newTestManager(t, store, clk, cfg, idp.Client())
		tok, err := coldMgr.GetAccessToken(context.Background(), "github", []string{"repo"})
		require.NoError(t, err)
		assert.Equal(t, ghToken, tok.AccessToken)
		assert.True(t, tok.ExpiresAt.IsZero())
	})

	t.Run("slack v2 authed_user response and ok=false error parsing", func(t *testing.T) {
		t.Parallel()
		const slackUserTok = "xoxp-slack-user-token-987654321" // blitz:allow-secret
		const slackUserRef = "xoxe-slack-refresh-987654321"

		idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/token":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":   true,
					"team": map[string]any{"id": "T1", "name": "Acme Workspace"},
					"authed_user": map[string]any{
						"id":            "U123",
						"scope":         "users:read,channels:read",
						"access_token":  slackUserTok,
						"refresh_token": slackUserRef,
						"token_type":    "user",
						"expires_in":    43200,
					},
				})
			case "/auth.test":
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "user": "alice.slack"})
			}
		}))
		t.Cleanup(idp.Close)

		store := &secrets.Memory{}
		clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
		cfg := config.OAuthConfig{
			Providers: map[string]config.OAuthProviderConfig{
				"slack": {
					AuthURL:     idp.URL + "/auth",
					TokenURL:    idp.URL + "/token",
					UserInfoURL: idp.URL + "/auth.test",
					ClientID:    "slack-cid",
				},
			},
		}
		mgr := newTestManager(t, store, clk, cfg, idp.Client())
		pasted := make(chan string, 1)
		st, err := mgr.Connect(context.Background(), "slack", nil, func(authURL string) {
			redir, state, _, _ := parseAuthRedirect(t, authURL)
			pasted <- redir + "?code=sl-code&state=" + url.QueryEscape(state)
		}, pasted)
		require.NoError(t, err)
		assert.Equal(t, "alice.slack", st.Account)
		assert.ElementsMatch(t, []string{"users:read", "channels:read"}, st.Scopes)

		tok, err := mgr.GetAccessToken(context.Background(), "slack", []string{"users:read"})
		require.NoError(t, err)
		assert.Equal(t, slackUserTok, tok.AccessToken)
		assert.Equal(t, "Bearer", tok.TokenType)
	})
}

// TestParseTokenResponseTable verifies provider token response parsing across
// standard JSON, GitHub HTTP 200 JSON errors, Slack v2 ok=false, and form
// responses (Implements: OAUTH-01, OAUTH-08).
func TestParseTokenResponseTable(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		spec        ProviderSpec
		status      int
		contentType string
		body        string
		wantToken   string
		wantRevoked bool
		wantErr     string
	}{
		{
			name:        "github 200 JSON error",
			spec:        ProviderSpec{AcceptJSON: true},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{"error":"bad_verification_code","error_description":"code expired"}`,
			wantErr:     "bad_verification_code",
		},
		{
			name:        "slack v2 200 ok=false revoked",
			spec:        ProviderSpec{SlackV2: true},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{"ok":false,"error":"invalid_refresh_token"}`,
			wantRevoked: true,
			wantErr:     "invalid_refresh_token",
		},
		{
			name:        "form encoded token response fallback",
			spec:        ProviderSpec{},
			status:      http.StatusOK,
			contentType: "application/x-www-form-urlencoded",
			body:        "access_token=form-tok-123&token_type=bearer&expires_in=600&scope=read+write",
			wantToken:   "form-tok-123",
		},
		{
			name:        "form encoded invalid_grant error",
			spec:        ProviderSpec{},
			status:      http.StatusBadRequest,
			contentType: "application/x-www-form-urlencoded",
			body:        "error=invalid_grant&error_description=expired",
			wantRevoked: true,
			wantErr:     "invalid_grant",
		},
		{
			name:        "HTTP 401 non-JSON body treated as revoked",
			spec:        ProviderSpec{},
			status:      http.StatusUnauthorized,
			contentType: "text/plain",
			body:        "Unauthorized",
			wantRevoked: true,
			wantErr:     "HTTP 401",
		},
		{
			name:        "missing access_token in 200 JSON",
			spec:        ProviderSpec{},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{"token_type":"Bearer"}`,
			wantErr:     "missing access_token",
		},
		{
			name:        "invalid JSON on 200",
			spec:        ProviderSpec{},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{broken`,
			wantErr:     "decoding token JSON",
		},
		{
			name:        "invalid form query on 200 and 500",
			spec:        ProviderSpec{},
			status:      http.StatusOK,
			contentType: "application/x-www-form-urlencoded",
			body:        `access_token=%zz`,
			wantErr:     "decoding form token",
		},
		{
			name:        "invalid form query on 500",
			spec:        ProviderSpec{},
			status:      http.StatusInternalServerError,
			contentType: "application/x-www-form-urlencoded",
			body:        `error=%zz`,
			wantErr:     "HTTP 500",
		},
		{
			name:        "form encoded missing access_token",
			spec:        ProviderSpec{},
			status:      http.StatusOK,
			contentType: "application/x-www-form-urlencoded",
			body:        `token_type=MAC`,
			wantErr:     "missing access_token",
		},
		{
			name:        "custom non-bearer token_type preserved",
			spec:        ProviderSpec{},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{"access_token":"mac-tok-123","token_type":"MAC"}`,
			wantToken:   "mac-tok-123",
		},
		{
			name:        "slack v2 invalid JSON on 200",
			spec:        ProviderSpec{SlackV2: true},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{broken`,
			wantErr:     "decoding slack v2",
		},
		{
			name:        "slack v2 invalid JSON on 500",
			spec:        ProviderSpec{SlackV2: true},
			status:      http.StatusInternalServerError,
			contentType: "application/json",
			body:        `{broken`,
			wantErr:     "HTTP 500",
		},
		{
			name:        "slack v2 ok=true missing access_token",
			spec:        ProviderSpec{SlackV2: true},
			status:      http.StatusOK,
			contentType: "application/json",
			body:        `{"ok":true}`,
			wantErr:     "missing access_token",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseTokenResponse(tc.spec, tc.status, tc.contentType, []byte(tc.body))
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				var oerr *oauthError
				if errors.As(err, &oerr) {
					assert.Equal(t, tc.wantRevoked, oerr.isRevoked())
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantToken, got.AccessToken)
		})
	}
}

// TestRefreshBufferCoalescingAndRotation verifies the 60s refresh buffer,
// singleflight concurrency coalescing under -race, and refresh token rotation
// persistence (Implements: OAUTH-08, OAUTH-12).
func TestRefreshBufferCoalescingAndRotation(t *testing.T) {
	t.Parallel()

	var refreshCalls atomic.Int32
	refreshGate := make(chan struct{})
	firstEntered := make(chan struct{})
	var enterOnce sync.Once

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		assert.Equal(t, "refresh_token", r.Form.Get("grant_type"))
		callNum := refreshCalls.Add(1)
		if callNum == 1 {
			enterOnce.Do(func() { close(firstEntered) })
			<-refreshGate
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "rotated-access-token-888888",
			"refresh_token": "rotated-refresh-token-999999",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "mail.read calendar.read",
		})
	}))
	t.Cleanup(idp.Close)

	store := &secrets.Memory{}
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	require.NoError(t, saveRecord(store, "google", storedRecord{
		RefreshToken: "initial-refresh-token-111111",
		Account:      "bob@example.com",
		Scopes:       []string{"mail.read", "calendar.read"},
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

	// Seed volatile memory cache expiring in 120s -> should NOT refresh yet at +59s (61s left).
	mgr.mu.Lock()
	mgr.cached["google"] = cachedToken{
		accessToken: "cached-access-token-777777",
		tokenType:   "Bearer",
		expiresAt:   clk.Now().Add(120 * time.Second),
		scopes:      []string{"mail.read", "calendar.read"},
	}
	mgr.mu.Unlock()

	clk.Advance(59 * time.Second) // 61s remaining > 60s buffer
	tok, err := mgr.GetAccessToken(context.Background(), "google", []string{"mail.read"})
	require.NoError(t, err)
	assert.Equal(t, "cached-access-token-777777", tok.AccessToken)
	assert.Equal(t, int32(0), refreshCalls.Load())

	// Advance 1 more second -> exactly 60s remaining -> triggers proactive refresh.
	clk.Advance(1 * time.Second)

	const workers = 16
	start := make(chan struct{})
	results := make([]Token, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			results[idx], errs[idx] = mgr.GetAccessToken(context.Background(), "google", []string{"mail.read"})
		}(i)
	}
	close(start)
	<-firstEntered
	close(refreshGate)
	wg.Wait()

	assert.Equal(t, int32(1), refreshCalls.Load(), "concurrent refreshes must coalesce into a single HTTP call")
	for i := range workers {
		require.NoError(t, errs[i])
		assert.Equal(t, "rotated-access-token-888888", results[i].AccessToken)
	}

	// Verify rotated refresh token was persisted to secrets.Store and redacted.
	rec, found, err := loadRecord(store, "google")
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, "rotated-refresh-token-999999", rec.RefreshToken)
	assert.Equal(t, "a=[REDACTED] r=[REDACTED]", redact.Mask("a=rotated-access-token-888888 r=rotated-refresh-token-999999"))
}

// TestRefreshInvalidGrantAutoCleanupAndReauth verifies that invalid_grant or
// HTTP 401 deletes stale keychain entries, wipes volatile memory, and returns
// ErrReauthRequired, while transient 5xx preserves credentials (Implements: OAUTH-08).
func TestRefreshInvalidGrantAutoCleanupAndReauth(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		statusCode     int
		body           string
		wantErrIs      error
		wantPurged     bool
		wantNeedsReaut bool
	}{
		{
			name:           "invalid_grant purges keychain and returns ErrReauthRequired",
			statusCode:     http.StatusBadRequest,
			body:           `{"error":"invalid_grant","error_description":"Token has been revoked"}`,
			wantErrIs:      ErrReauthRequired,
			wantPurged:     true,
			wantNeedsReaut: true,
		},
		{
			name:           "HTTP 401 purges keychain and returns ErrReauthRequired",
			statusCode:     http.StatusUnauthorized,
			body:           `{"error":"unauthorized_client"}`,
			wantErrIs:      ErrReauthRequired,
			wantPurged:     true,
			wantNeedsReaut: true,
		},
		{
			name:           "HTTP 503 transient failure keeps keychain record intact",
			statusCode:     http.StatusServiceUnavailable,
			body:           `{"error":"temporarily_unavailable"}`,
			wantPurged:     false,
			wantNeedsReaut: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(idp.Close)

			store := &secrets.Memory{}
			clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
			require.NoError(t, saveRecord(store, "google", storedRecord{
				RefreshToken: "stale-refresh-token",
				Account:      "carol@example.com",
				Scopes:       []string{"mail.read"},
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

			_, err := mgr.GetAccessToken(context.Background(), "google", []string{"mail.read"})
			require.Error(t, err)
			if tc.wantErrIs != nil {
				assert.ErrorIs(t, err, tc.wantErrIs)
			}

			_, found, loadErr := loadRecord(store, "google")
			require.NoError(t, loadErr)
			assert.Equal(t, !tc.wantPurged, found)

			st, stErr := mgr.Status("google")
			require.NoError(t, stErr)
			assert.Equal(t, tc.wantNeedsReaut, st.NeedsReauth)
			assert.Equal(t, !tc.wantPurged, st.Connected)
		})
	}
}

// TestGetAccessTokenScopeAndLifecycleErrors covers ErrInsufficientScopes,
// ErrNotConnected, ErrInvalidConfig, Disconnect revocation, and ListStatuses.
func TestGetAccessTokenScopeAndLifecycleErrors(t *testing.T) {
	t.Parallel()

	var revokedToken atomic.Value
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/revoke":
			require.NoError(t, r.ParseForm())
			revokedToken.Store(r.Form.Get("token"))
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(idp.Close)

	store := &secrets.Memory{}
	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"google": {
				AuthURL:   idp.URL + "/auth",
				TokenURL:  idp.URL + "/token",
				RevokeURL: idp.URL + "/revoke",
				ClientID:  "g-cid",
			},
			"no_client_id": {
				AuthURL:  idp.URL + "/auth",
				TokenURL: idp.URL + "/token",
			},
		},
	}
	mgr := newTestManager(t, store, clk, cfg, idp.Client())

	// Missing client_id fails Connect with ErrInvalidConfig.
	_, err := mgr.Connect(context.Background(), "no_client_id", nil, nil, nil)
	require.ErrorIs(t, err, ErrInvalidConfig)

	// Unconnected provider returns ErrNotConnected.
	_, err = mgr.GetAccessToken(context.Background(), "google", nil)
	require.ErrorIs(t, err, ErrNotConnected)

	// Seed record with limited scopes and verify ErrInsufficientScopes reports missing scopes.
	require.NoError(t, saveRecord(store, "google", storedRecord{
		RefreshToken: "refresh-for-revoke-123456",
		Account:      "dana@example.com",
		Scopes:       []string{"gmail.readonly"},
		UpdatedAt:    clk.Now(),
	}))
	_, err = mgr.GetAccessToken(context.Background(), "google", []string{"gmail.readonly", "gmail.send", "drive.file"})
	require.ErrorIs(t, err, ErrInsufficientScopes)
	var ise *InsufficientScopesError
	require.ErrorAs(t, err, &ise)
	assert.Equal(t, "google", ise.Provider)
	assert.Equal(t, []string{"gmail.send", "drive.file"}, ise.Missing)

	// ListStatuses includes all valid presets + custom provider.
	statuses := mgr.ListStatuses()
	assert.GreaterOrEqual(t, len(statuses), 5)

	// Disconnect posts best-effort revocation, clears memory, and deletes keychain record.
	require.NoError(t, mgr.Disconnect(context.Background(), "google"))
	assert.Equal(t, "refresh-for-revoke-123456", revokedToken.Load())
	_, found, loadErr := loadRecord(store, "google")
	require.NoError(t, loadErr)
	assert.False(t, found)

	// Record with neither refresh nor static token triggers ErrReauthRequired on expiry.
	require.NoError(t, saveRecord(store, "google", storedRecord{
		Scopes:    []string{"gmail.readonly"},
		UpdatedAt: clk.Now(),
	}))
	_, err = mgr.GetAccessToken(context.Background(), "google", []string{"gmail.readonly"})
	require.ErrorIs(t, err, ErrReauthRequired)
}
