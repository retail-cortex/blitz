// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/retail-cortex/blitz/pkg/service/servicetest"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newClientFakeOAuthIdP(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "client-access-tok",
			"refresh_token": "client-refresh-tok",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "read write",
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"email": "bob@example.com"})
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// TestOAuthClientLifecycle verifies Settings OAuth wrappers end-to-end against
// a real daemon server with in-memory secrets and fake loopback IdP
// (Implements: OAUTH-12, OAUTH-13).
func TestOAuthClientLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	cfgDir := filepath.Join(home, ".blitz")
	require.NoError(t, os.MkdirAll(cfgDir, 0o700))

	mem := &secrets.Memory{}
	secrets.SetDefault(mem)
	t.Cleanup(func() { secrets.SetDefault(nil) })

	idp := newClientFakeOAuthIdP(t)
	now := time.Date(2026, 12, 26, 14, 0, 0, 0, time.UTC)
	mgr := oauth.NewManager(
		oauth.WithStore(mem),
		oauth.WithHTTPClient(idp.Client()),
		oauth.WithClock(func() time.Time { return now }),
		oauth.WithAllowLoopbackHTTP(true),
		oauth.WithConfigLoader(func() config.OAuthConfig {
			if cfg, err := config.Load(cfgDir); err == nil {
				return cfg.OAuth
			}
			return config.OAuthConfig{}
		}),
	)
	broker := oauth.NewTokenBroker(mgr)

	// Install a plugin declaring OAuth requirement to verify plugin metadata & used_by_plugins.
	plugSrc := filepath.Join(t.TempDir(), "oauth-plug")
	require.NoError(t, os.MkdirAll(filepath.Join(plugSrc, "cli"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(plugSrc, "plugin.toml"), []byte(`name = "oauth-plug"
version = "1.0.0"
description = "Uses acme OAuth"

[[oauth]]
provider = "acme"
scopes = ["read"]
required = true
reason = "Read Acme issues"
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(plugSrc, "cli.toml"), []byte(`protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "fetch"
summary = "Fetch issues"
network = true
oauth = ["acme"]
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(plugSrc, "cli", "main.py"), []byte("print('ok')\n"), 0o644))
	store := &plugins.Store{Dir: filepath.Join(cfgDir, "plugins")}
	st, err := plugins.Fetch(context.Background(), plugSrc)
	require.NoError(t, err)
	defer st.Discard()
	_, err = store.Install(st)
	require.NoError(t, err)

	s := servicetest.NewWithOAuth(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model:       runtime.NewMockLLM("gemini-3.8-flash"),
			OAuth:       mgr,
			OAuthBroker: broker,
		})
	}, cfgDir, mgr, broker)
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		_ = s.Close()
	})

	settings := AttachSettingsHTTP(ts.Client(), ts.URL)
	ctx := context.Background()

	// Save custom OAuth provider.
	pkce := true
	saved, path, err := settings.SaveOAuthProvider(ctx, OAuthProviderConfigInput{
		ID:              "acme",
		DisplayName:     "Acme",
		AuthURL:         idp.URL + "/authorize",
		TokenURL:        idp.URL + "/token",
		RevokeURL:       idp.URL + "/revoke",
		UserInfoURL:     idp.URL + "/userinfo",
		ClientID:        "cid-1",
		ClientSecret:    "csec-1",
		Scopes:          []string{"read", "write"},
		PKCE:            &pkce,
		ExtraAuthParams: map[string]string{"prompt": "consent"},
	})
	require.NoError(t, err)
	assert.NotEmpty(t, path)
	assert.Equal(t, "acme", saved.ID)
	assert.True(t, saved.Configured)
	assert.True(t, saved.HasClientID)
	assert.True(t, saved.HasClientSecret)
	assert.True(t, saved.IsCustom)
	assert.Equal(t, []string{"oauth-plug"}, saved.UsedByPlugins)
	assert.Equal(t, map[string]string{"prompt": "consent"}, saved.ExtraAuthParams)

	// List OAuth providers.
	list, err := settings.ListOAuthProviders(ctx)
	require.NoError(t, err)
	var found bool
	for _, p := range list {
		if p.ID == "acme" {
			found = true
			assert.Equal(t, []string{"oauth-plug"}, p.UsedByPlugins)
		}
	}
	assert.True(t, found)

	// Connect via server-streaming RPC, triggering loopback callback when auth_url arrives.
	var gotAuthURL string
	var cbWG sync.WaitGroup
	connected, err := settings.OAuthConnect(ctx, "acme", []string{"write"}, func(authURL string) {
		gotAuthURL = authURL
		parsed, parseErr := url.Parse(authURL)
		require.NoError(t, parseErr)
		cbURL := fmt.Sprintf("%s?code=code-123&state=%s", parsed.Query().Get("redirect_uri"), url.QueryEscape(parsed.Query().Get("state")))
		cbWG.Add(1)
		go func() {
			defer cbWG.Done()
			hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
			resp, getErr := hc.Get(cbURL)
			if getErr == nil {
				_ = resp.Body.Close()
			}
		}()
	})
	cbWG.Wait()
	require.NoError(t, err)
	assert.NotEmpty(t, gotAuthURL)
	assert.True(t, connected.Connected)
	assert.Equal(t, "bob@example.com", connected.Account)
	assert.Equal(t, []string{"read", "write"}, connected.GrantedScopes)
	assert.False(t, connected.UpdatedAt.IsZero())

	// Disconnect.
	disconnected, err := settings.OAuthDisconnect(ctx, "acme")
	require.NoError(t, err)
	assert.False(t, disconnected.Connected)

	// Verify plugin OAuth metadata round-trips through client plugin wrappers.
	instList, err := settings.ListInstalledPlugins(ctx)
	require.NoError(t, err)
	require.Len(t, instList.Plugins, 1)
	require.Len(t, instList.Plugins[0].OAuth, 1)
	assert.Equal(t, "acme", instList.Plugins[0].OAuth[0].Provider)
	assert.True(t, instList.Plugins[0].OAuth[0].Required)
	require.NotNil(t, instList.Plugins[0].CLI)
	assert.Equal(t, []string{"acme"}, instList.Plugins[0].CLI.Commands[0].OAuth)

	rev, err := settings.GetPluginReview(ctx, "oauth-plug", "")
	require.NoError(t, err)
	require.Len(t, rev.OAuth, 1)
	assert.Equal(t, "acme", rev.OAuth[0].Provider)

	remote, err := AttachHTTP(ctx, ts.Client(), ts.URL, t.TempDir(), nil)
	require.NoError(t, err)
	wsPlugs := remote.Plugins()
	require.Len(t, wsPlugs, 1)
	require.Len(t, wsPlugs[0].OAuth, 1)
	assert.Equal(t, "acme", wsPlugs[0].OAuth[0].Provider)

	// Remove custom provider.
	remPath, err := settings.RemoveOAuthProvider(ctx, "acme")
	require.NoError(t, err)
	assert.NotEmpty(t, remPath)

	// Subsequent remove maps OAUTH_UNKNOWN_PROVIDER -> oauth.ErrUnknownProvider.
	_, err = settings.RemoveOAuthProvider(ctx, "acme")
	assert.ErrorIs(t, err, oauth.ErrUnknownProvider)
}

// TestOAuthErrorSentinelsRoundTrip verifies fromAPI maps every OAuth ErrorInfo
// reason back to its pkg/oauth sentinel error (Implements: OAUTH-12, OAUTH-13).
func TestOAuthErrorSentinelsRoundTrip(t *testing.T) {
	cases := []struct {
		reason   string
		sentinel error
	}{
		{"OAUTH_NOT_CONNECTED", oauth.ErrNotConnected},
		{"OAUTH_REAUTH_REQUIRED", oauth.ErrReauthRequired},
		{"OAUTH_INSUFFICIENT_SCOPES", oauth.ErrInsufficientScopes},
		{"OAUTH_UNKNOWN_PROVIDER", oauth.ErrUnknownProvider},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			ce := connect.NewError(connect.CodeFailedPrecondition, tc.sentinel)
			d, err := connect.NewErrorDetail(&pb.ErrorInfo{Reason: tc.reason, Message: tc.sentinel.Error()})
			require.NoError(t, err)
			ce.AddDetail(d)
			assert.ErrorIs(t, fromAPI(ce), tc.sentinel)
		})
	}
}

func TestOAuthClientErrorsAndConversions(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	baseURL := srv.URL
	srv.Close()

	settings := AttachSettingsHTTP(http.DefaultClient, baseURL)
	ctx := context.Background()

	cases := []struct {
		name string
		call func() error
	}{
		{"ListOAuthProviders", func() error { _, err := settings.ListOAuthProviders(ctx); return err }},
		{"SaveOAuthProvider", func() error {
			_, _, err := settings.SaveOAuthProvider(ctx, OAuthProviderConfigInput{ID: "acme"})
			return err
		}},
		{"RemoveOAuthProvider", func() error { _, err := settings.RemoveOAuthProvider(ctx, "acme"); return err }},
		{"OAuthConnect", func() error { _, err := settings.OAuthConnect(ctx, "acme", nil, nil); return err }},
		{"OAuthDisconnect", func() error { _, err := settings.OAuthDisconnect(ctx, "acme"); return err }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.call())
		})
	}

	assert.Equal(t, OAuthProviderStatus{}, oauthProviderStatusFromProto(nil))
	assert.Nil(t, pluginOAuthReqsFromProto(nil))
	assert.Empty(t, pluginOAuthReqsFromProto([]*pb.PluginOAuthRequirement{nil}))
}
