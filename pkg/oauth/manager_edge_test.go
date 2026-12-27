// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestExchangeHelpersEdgeCases covers UserInfoURL failure modes, remote
// revocation (including Slack Bearer auth & ClientSecret), and transport errors
// (Implements: OAUTH-01, OAUTH-08).
func TestExchangeHelpersEdgeCases(t *testing.T) {
	t.Parallel()

	var sawSlackAuth, sawSecret bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/userinfo-500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/userinfo-badjson":
			_, _ = w.Write([]byte("{not-json"))
		case "/userinfo-empty":
			_, _ = w.Write([]byte(`{"other":"value"}`))
		case "/revoke":
			require.NoError(t, r.ParseForm())
			if r.Form.Get("client_secret") == "sec-123" {
				sawSecret = true
			}
			if r.Header.Get("Authorization") == "Bearer tok-rev" {
				sawSlackAuth = true
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)

	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	// fetchAccountLabel best-effort edge cases.
	assert.Empty(t, fetchAccountLabel(context.Background(), srv.Client(), ProviderSpec{}, "tok"))
	assert.Empty(t, fetchAccountLabel(context.Background(), srv.Client(), ProviderSpec{UserInfoURL: "://bad"}, "tok"))
	assert.Empty(t, fetchAccountLabel(context.Background(), srv.Client(), ProviderSpec{UserInfoURL: closedURL}, "tok"))
	assert.Empty(t, fetchAccountLabel(context.Background(), srv.Client(), ProviderSpec{UserInfoURL: srv.URL + "/userinfo-500"}, "tok"))
	assert.Empty(t, fetchAccountLabel(context.Background(), srv.Client(), ProviderSpec{UserInfoURL: srv.URL + "/userinfo-badjson"}, "tok"))
	assert.Empty(t, fetchAccountLabel(context.Background(), srv.Client(), ProviderSpec{UserInfoURL: srv.URL + "/userinfo-empty"}, "tok"))

	// revokeRemoteToken edge cases.
	revokeRemoteToken(context.Background(), srv.Client(), ProviderSpec{}, "tok")
	revokeRemoteToken(context.Background(), srv.Client(), ProviderSpec{RevokeURL: "://bad"}, "tok")
	revokeRemoteToken(context.Background(), srv.Client(), ProviderSpec{RevokeURL: closedURL}, "tok")
	revokeRemoteToken(context.Background(), srv.Client(), ProviderSpec{
		RevokeURL:    srv.URL + "/revoke",
		ClientID:     "cid",
		ClientSecret: "sec-123",
		SlackV2:      true,
	}, "tok-rev")
	assert.True(t, sawSecret)
	assert.True(t, sawSlackAuth)

	// postTokenForm invalid URL and transport error.
	_, err := postTokenForm(context.Background(), srv.Client(), ProviderSpec{TokenURL: "://bad"}, url.Values{})
	require.ErrorContains(t, err, "building token request")
	_, err = postTokenForm(context.Background(), srv.Client(), ProviderSpec{TokenURL: closedURL}, url.Values{})
	require.ErrorContains(t, err, "posting token request")
}

// TestManagerEdgeCasesAndErrorPaths covers nil option defaults, context
// cancellation, Connect failure modes, scope downgrade on refresh, cached-only
// status, and Disconnect edge cases (Implements: OAUTH-05, OAUTH-06, OAUTH-08).
func TestManagerEdgeCasesAndErrorPaths(t *testing.T) {
	t.Parallel()

	// Default constructor with nil options stays safe and enforces HTTPS-only.
	defMgr := NewManager(nil, WithHTTPClient(nil), WithClock(nil), WithConfigLoader(nil))
	assert.NotNil(t, defMgr.httpClient)
	assert.False(t, defMgr.now().IsZero())
	assert.Len(t, defMgr.ListStatuses(), 4)
	_, err := defMgr.Status("unknown_provider")
	require.ErrorIs(t, err, ErrUnknownProvider)
	_, err = defMgr.GetAccessToken(context.Background(), "unknown_provider", nil)
	require.ErrorIs(t, err, ErrUnknownProvider)
	require.ErrorIs(t, defMgr.Disconnect(context.Background(), "unknown_provider"), ErrUnknownProvider)

	// Connect error paths.
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token-fail":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_client"}`))
		case "/token-noscope":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "short-only-token-123456",
				"token_type":   "Bearer",
				"expires_in":   1800,
			})
		case "/token-downgrade":
			require.NoError(t, r.ParseForm())
			assert.Equal(t, "csec", r.Form.Get("client_secret"))
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "downgraded-token-123456",
				"refresh_token": "downgraded-refresh-123456",
				"token_type":    "Bearer",
				"expires_in":    1800,
				"scope":         "read",
			})
		}
	}))
	t.Cleanup(idp.Close)

	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	store := &secrets.Memory{}
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"p_fail": {
				AuthURL:  idp.URL + "/auth",
				TokenURL: idp.URL + "/token-fail",
				ClientID: "cid",
			},
			"p_noscope": {
				AuthURL:   idp.URL + "/auth",
				TokenURL:  idp.URL + "/token-noscope",
				RevokeURL: idp.URL + "/revoke",
				ClientID:  "cid",
				Scopes:    []string{"default.scope"},
			},
			"p_downgrade": {
				AuthURL:      idp.URL + "/auth",
				TokenURL:     idp.URL + "/token-downgrade",
				ClientID:     "cid",
				ClientSecret: "csec",
				Scopes:       []string{"read", "write"},
			},
		},
	}
	mgr := newTestManager(t, store, clk, cfg, idp.Client())

	// Unknown provider on Connect.
	_, err = mgr.Connect(context.Background(), "missing", nil, nil, nil)
	require.ErrorIs(t, err, ErrUnknownProvider)

	// Port conflict on Connect.
	busyLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = busyLn.Close() })
	busyCfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"busy": {
				AuthURL:      idp.URL + "/auth",
				TokenURL:     idp.URL + "/token-noscope",
				ClientID:     "cid",
				RedirectPort: busyLn.Addr().(*net.TCPAddr).Port,
			},
		},
	}
	busyMgr := newTestManager(t, store, clk, busyCfg, idp.Client())
	_, err = busyMgr.Connect(context.Background(), "busy", nil, nil, nil)
	require.ErrorContains(t, err, "binding loopback callback listener")

	// Context cancellation while waiting for callback.
	cancelCtx, cancel := context.WithCancel(context.Background())
	_, err = mgr.Connect(cancelCtx, "p_noscope", nil, func(string) { cancel() }, nil)
	require.ErrorIs(t, err, context.Canceled)

	// Pasted malformed URL (no query string) returns ErrStateMismatch.
	pastedBad := make(chan string, 1)
	_, err = mgr.Connect(context.Background(), "p_noscope", nil, func(string) {
		pastedBad <- "not-a-callback-url"
	}, pastedBad)
	require.ErrorIs(t, err, ErrStateMismatch)

	// Callback missing code parameter.
	pastedNoCode := make(chan string, 1)
	_, err = mgr.Connect(context.Background(), "p_noscope", nil, func(authURL string) {
		redir, state, _, _ := parseAuthRedirect(t, authURL)
		pastedNoCode <- redir + "?state=" + url.QueryEscape(state)
	}, pastedNoCode)
	require.ErrorContains(t, err, "missing authorization code")

	// Exchange failure bubbles up.
	pastedFail := make(chan string, 1)
	_, err = mgr.Connect(context.Background(), "p_fail", nil, func(authURL string) {
		redir, state, _, _ := parseAuthRedirect(t, authURL)
		pastedFail <- redir + "?code=ok&state=" + url.QueryEscape(state)
	}, pastedFail)
	require.ErrorContains(t, err, "invalid_client")

	// Token response without scope falls back to requestedScopes; volatile-only status & Disconnect work.
	pastedOK := make(chan string, 1)
	st, err := mgr.Connect(context.Background(), "p_noscope", nil, func(authURL string) {
		redir, state, _, _ := parseAuthRedirect(t, authURL)
		pastedOK <- redir + "?code=ok&state=" + url.QueryEscape(state)
	}, pastedOK)
	require.NoError(t, err)
	assert.True(t, st.Connected)
	assert.Equal(t, []string{"default.scope"}, st.Scopes)
	// Expiring token without refresh_token must NOT persist an empty record in secrets.Store (OAUTH-07).
	_, foundNoScope, loadNoScopeErr := loadRecord(store, "p_noscope")
	require.NoError(t, loadNoScopeErr)
	assert.False(t, foundNoScope)

	// Cached token scope check fast-path returns ErrInsufficientScopes.
	_, err = mgr.GetAccessToken(context.Background(), "p_noscope", []string{"admin"})
	require.ErrorIs(t, err, ErrInsufficientScopes)

	// Volatile cache is still valid -> Status shows Connected; Disconnect revokes cached access token.
	st, err = mgr.Status("p_noscope")
	require.NoError(t, err)
	assert.True(t, st.Connected)
	require.NoError(t, mgr.Disconnect(context.Background(), "p_noscope"))

	// An empty stored record (no refresh_token and no static_access_token) reports
	// Connected: false, NeedsReauth: true rather than Connected: true (OAUTH-07).
	require.NoError(t, saveRecord(store, "p_noscope", storedRecord{
		Account:   "stale@example.com",
		Scopes:    []string{"default.scope"},
		UpdatedAt: clk.Now(),
	}))
	emptySt, err := mgr.Status("p_noscope")
	require.NoError(t, err)
	assert.False(t, emptySt.Connected)
	assert.True(t, emptySt.NeedsReauth)
	require.NoError(t, deleteRecord(store, "p_noscope"))

	// Cancelled context on Disconnect fails cleanly.
	canceledCtx, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	require.ErrorIs(t, mgr.Disconnect(canceledCtx, "p_noscope"), context.Canceled)

	// Refresh that downgrades scopes returns ErrInsufficientScopes and rotates record.
	require.NoError(t, saveRecord(store, "p_downgrade", storedRecord{
		RefreshToken: "old-ref-123456",
		Scopes:       []string{"read", "write"},
		UpdatedAt:    clk.Now(),
	}))
	_, err = mgr.GetAccessToken(context.Background(), "p_downgrade", []string{"read", "write"})
	require.ErrorIs(t, err, ErrInsufficientScopes)

	// Subsequent call after purgeRevoked returns ErrReauthRequired directly.
	mgr.purgeRevoked("p_downgrade")
	_, err = mgr.GetAccessToken(context.Background(), "p_downgrade", nil)
	require.ErrorIs(t, err, ErrReauthRequired)

	// Failing store Get and Set propagate cleanly.
	boom := errors.New("store unavailable")
	failMgr := newTestManager(t, failingStore{getErr: boom, setErr: boom}, clk, cfg, idp.Client())
	_, err = failMgr.GetAccessToken(context.Background(), "p_downgrade", nil)
	require.ErrorIs(t, err, boom)

	pastedSaveFail := make(chan string, 1)
	_, err = failMgr.Connect(context.Background(), "p_downgrade", nil, func(authURL string) {
		redir, state, _, _ := parseAuthRedirect(t, authURL)
		pastedSaveFail <- redir + "?code=ok&state=" + url.QueryEscape(state)
	}, pastedSaveFail)
	require.ErrorIs(t, err, boom)

	// Canceled context while waiting for semaphore returns context.Canceled.
	require.ErrorIs(t, expectCanceledUnderLock(t, mgr, "p_noscope"), context.Canceled)
}

// TestConnectBoundsAbandonedFlowByStateTTL verifies Manager.Connect wraps ctx
// with stateTTL so abandoned flows terminate with DeadlineExceeded and release
// their loopback listener (Implements: OAUTH-05, OAUTH-06).
func TestConnectBoundsAbandonedFlowByStateTTL(t *testing.T) {
	t.Parallel()

	probeLn, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := probeLn.Addr().(*net.TCPAddr).Port
	require.NoError(t, probeLn.Close())

	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"abandoned": {
				AuthURL:      "http://127.0.0.1:1/auth",
				TokenURL:     "http://127.0.0.1:1/token",
				ClientID:     "cid",
				RedirectPort: port,
			},
		},
	}
	mgr := newTestManager(t, &secrets.Memory{}, clk, cfg, nil)
	mgr.stateTTL = 40 * time.Millisecond

	var sawAuthURL string
	_, err = mgr.Connect(context.Background(), "abandoned", nil, func(u string) {
		sawAuthURL = u
	}, nil)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.NotEmpty(t, sawAuthURL)

	// Listener must have been closed cleanly so the same port can be rebound immediately.
	rebound, err := net.Listen("tcp", "127.0.0.1:"+urlPort(t, sawAuthURL))
	require.NoError(t, err)
	require.NoError(t, rebound.Close())
}

func urlPort(t *testing.T, authURL string) string {
	t.Helper()
	redir, _, _, _ := parseAuthRedirect(t, authURL)
	u, err := url.Parse(redir)
	require.NoError(t, err)
	return u.Port()
}

// TestRefreshTokenRedactedOnLoadAndDisconnect verifies redact.Remember is
// called immediately when loading a non-empty refresh token in
// loadOrRefreshTokenLocked and before revokeRemoteToken in Disconnect
// (Implements: OAUTH-12).
func TestRefreshTokenRedactedOnLoadAndDisconnect(t *testing.T) {
	t.Parallel()

	const (
		loadRefreshTok       = "refresh-token-redacted-on-load-887766"
		disconnectRefreshTok = "refresh-token-redacted-on-disc-998877"
	)

	var redactedDuringRevoke bool
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/revoke" {
			redactedDuringRevoke = redact.Mask("tok="+disconnectRefreshTok) == "tok=[REDACTED]"
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(idp.Close)

	clk := newFakeClock(time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC))
	cfg := config.OAuthConfig{
		Providers: map[string]config.OAuthProviderConfig{
			"p_load": {
				AuthURL:  idp.URL + "/auth",
				TokenURL: idp.URL + "/token",
				ClientID: "cid",
			},
			"p_disc": {
				AuthURL:   idp.URL + "/auth",
				TokenURL:  idp.URL + "/token",
				RevokeURL: idp.URL + "/revoke",
				ClientID:  "cid",
			},
		},
	}
	store := &secrets.Memory{}
	require.NoError(t, saveRecord(store, "p_load", storedRecord{
		RefreshToken: loadRefreshTok,
		Scopes:       []string{"read"},
		UpdatedAt:    clk.Now(),
	}))
	require.NoError(t, saveRecord(store, "p_disc", storedRecord{
		RefreshToken: disconnectRefreshTok,
		Scopes:       []string{"read"},
		UpdatedAt:    clk.Now(),
	}))

	mgr := newTestManager(t, store, clk, cfg, idp.Client())

	// Even when scope check fails before HTTP refresh, loaded refresh token is remembered.
	_, err := mgr.GetAccessToken(context.Background(), "p_load", []string{"admin"})
	require.ErrorIs(t, err, ErrInsufficientScopes)
	assert.Equal(t, "r=[REDACTED]", redact.Mask("r="+loadRefreshTok))

	// Disconnect remembers refresh token BEFORE invoking revokeRemoteToken.
	require.NoError(t, mgr.Disconnect(context.Background(), "p_disc"))
	assert.True(t, redactedDuringRevoke, "refresh token must be redacted before revokeRemoteToken runs")
}

func expectCanceledUnderLock(t *testing.T, m *Manager, providerID string) error {
	t.Helper()
	release, err := m.acquireProvider(context.Background(), providerID)
	require.NoError(t, err)
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = m.GetAccessToken(ctx, providerID, nil)
	return err
}
