// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeOAuthIdP simulates an OAuth 2.0 authorization, token, userinfo, and
// revocation server over loopback HTTP for hermetic server RPC tests
// (Implements: OAUTH-12, OAUTH-13).
type fakeOAuthIdP struct {
	srv            *httptest.Server
	revokeCalls    atomic.Int32
	mu             sync.Mutex
	lastClientSec  string
	lastGrantType  string
	tokenAccess    string
	tokenRefresh   string
	grantedScopes  string
	userEmail      string
	tokenFailError string
}

func newFakeOAuthIdP(t *testing.T) *fakeOAuthIdP {
	t.Helper()
	idp := &fakeOAuthIdP{
		tokenAccess:   "srv-access-token-123",
		tokenRefresh:  "srv-refresh-token-456",
		grantedScopes: "read write",
		userEmail:     "alice@example.com",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		idp.mu.Lock()
		idp.lastClientSec = r.FormValue("client_secret")
		idp.lastGrantType = r.FormValue("grant_type")
		failErr := idp.tokenFailError
		acc, ref, sc := idp.tokenAccess, idp.tokenRefresh, idp.grantedScopes
		idp.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		if failErr != "" {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": failErr})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  acc,
			"refresh_token": ref,
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         sc,
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		idp.mu.Lock()
		email := idp.userEmail
		idp.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"email": email})
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, _ *http.Request) {
		idp.revokeCalls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	idp.srv = httptest.NewServer(mux)
	t.Cleanup(idp.srv.Close)
	return idp
}

func (f *fakeOAuthIdP) authURL() string     { return f.srv.URL + "/authorize" }
func (f *fakeOAuthIdP) tokenURL() string    { return f.srv.URL + "/token" }
func (f *fakeOAuthIdP) userInfoURL() string { return f.srv.URL + "/userinfo" }
func (f *fakeOAuthIdP) revokeURL() string   { return f.srv.URL + "/revoke" }

type oauthServerEnv struct {
	cfgDir string
	mem    *secrets.Memory
	idp    *fakeOAuthIdP
	mgr    *oauth.Manager
	broker *oauth.TokenBroker
	server *Server
	http   *httptest.Server
	cfgCli pb.ConfigServiceClient
	wsCli  pb.WorkspaceServiceClient
}

func setupOAuthServerEnv(t *testing.T, allowLoopback bool) *oauthServerEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	cfgDir := filepath.Join(home, ".blitz")
	require.NoError(t, os.MkdirAll(cfgDir, 0o700))

	mem := &secrets.Memory{}
	secrets.SetDefault(mem)
	t.Cleanup(func() { secrets.SetDefault(nil) })

	idp := newFakeOAuthIdP(t)
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	mgrOpts := []oauth.ManagerOption{
		oauth.WithStore(mem),
		oauth.WithHTTPClient(idp.srv.Client()),
		oauth.WithClock(func() time.Time { return now }),
		oauth.WithConfigLoader(func() config.OAuthConfig {
			if cfg, err := config.Load(cfgDir); err == nil {
				return cfg.OAuth
			}
			return config.OAuthConfig{}
		}),
	}
	if allowLoopback {
		mgrOpts = append(mgrOpts, oauth.WithAllowLoopbackHTTP(true))
	}
	mgr := oauth.NewManager(mgrOpts...)
	broker := oauth.NewTokenBroker(mgr)

	opener := func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model:       runtime.NewMockLLM("gemini-3.8-flash"),
			OAuth:       mgr,
			OAuthBroker: broker,
		})
	}
	s := New(opener, WithConfigDir(cfgDir), WithOAuth(mgr, broker))
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		_ = s.Close()
	})

	return &oauthServerEnv{
		cfgDir: cfgDir,
		mem:    mem,
		idp:    idp,
		mgr:    mgr,
		broker: broker,
		server: s,
		http:   ts,
		cfgCli: pb.NewConfigServiceClient(ts.Client(), ts.URL),
		wsCli:  pb.NewWorkspaceServiceClient(ts.Client(), ts.URL),
	}
}

func installTestOAuthPlugin(t *testing.T, cfgDir, name, provider string) {
	t.Helper()
	srcDir := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(filepath.Join(srcDir, "cli"), 0o755))
	manifest := fmt.Sprintf(`name = %q
version = "1.0.0"
description = "OAuth-enabled plugin"

[[oauth]]
provider = %q
scopes = ["read", "write"]
required = true
reason = "Access external API on your behalf"
`, name, provider)
	cliTOML := fmt.Sprintf(`protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "sync"
summary = "Sync data"
network = true
oauth = [%q]
`, provider)
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "plugin.toml"), []byte(manifest), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "cli.toml"), []byte(cliTOML), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(srcDir, "cli", "main.py"), []byte("print('ok')\n"), 0o644))

	store := &plugins.Store{Dir: filepath.Join(cfgDir, "plugins")}
	st, err := plugins.Fetch(context.Background(), srcDir)
	require.NoError(t, err)
	defer st.Discard()
	_, err = store.Install(st)
	require.NoError(t, err)
}

func completeLoopbackCallback(t *testing.T, authURL string) {
	t.Helper()
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	redirectURI := parsed.Query().Get("redirect_uri")
	state := parsed.Query().Get("state")
	require.NotEmpty(t, redirectURI)
	require.NotEmpty(t, state)
	require.Equal(t, "S256", parsed.Query().Get("code_challenge_method"))
	require.NotEmpty(t, parsed.Query().Get("code_challenge"))

	cbURL := fmt.Sprintf("%s?code=auth-code-xyz&state=%s", redirectURI, url.QueryEscape(state))
	hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := hc.Get(cbURL)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestOAuthProviderSaveListConnectDisconnectRemove verifies the full OAuth
// ConfigService RPC lifecycle: Save (with keychain secret preservation),
// List (with used_by_plugins annotation), Connect (streaming auth_url + done),
// Disconnect (revocation + purge), and Remove (Implements: OAUTH-12, OAUTH-13).
func TestOAuthProviderSaveListConnectDisconnectRemove(t *testing.T) {
	env := setupOAuthServerEnv(t, true)
	ctx := context.Background()

	installTestOAuthPlugin(t, env.cfgDir, "acme-sync", "acme")

	pkceOn := true
	saveRes, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
		Provider: &pb.OAuthProviderConfigInput{
			Id:              "acme",
			DisplayName:     "Acme Cloud",
			AuthUrl:         env.idp.authURL(),
			TokenUrl:        env.idp.tokenURL(),
			RevokeUrl:       env.idp.revokeURL(),
			UserInfoUrl:     env.idp.userInfoURL(),
			ClientId:        "acme-client-id",
			ClientSecret:    "super-secret-value",
			Scopes:          []string{"read", "write"},
			Pkce:            &pkceOn,
			ExtraAuthParams: map[string]string{"audience": "api"},
		},
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, saveRes.Msg.Path)
	require.NotNil(t, saveRes.Msg.Provider)
	assert.Equal(t, "acme", saveRes.Msg.Provider.Id)
	assert.Equal(t, "Acme Cloud", saveRes.Msg.Provider.DisplayName)
	assert.True(t, saveRes.Msg.Provider.Configured)
	assert.True(t, saveRes.Msg.Provider.HasClientId)
	assert.True(t, saveRes.Msg.Provider.HasClientSecret)
	assert.True(t, saveRes.Msg.Provider.IsCustom)
	assert.Equal(t, []string{"acme-sync"}, saveRes.Msg.Provider.UsedByPlugins)
	assert.Equal(t, []string{"read", "write"}, saveRes.Msg.Provider.Scopes)
	assert.Equal(t, map[string]string{"audience": "api"}, saveRes.Msg.Provider.ExtraAuthParams)

	// Verify client_secret is stored in secrets.Memory and NOT plaintext in .env.toml (OAUTH-12).
	storedSecret, err := env.mem.Get("oauth-client-secret-acme")
	require.NoError(t, err)
	assert.Equal(t, "super-secret-value", storedSecret)
	rawCfg, err := os.ReadFile(saveRes.Msg.Path)
	require.NoError(t, err)
	assert.NotContains(t, string(rawCfg), "super-secret-value")
	assert.Contains(t, string(rawCfg), "keychain:oauth-client-secret-acme")

	// Updating without client_secret preserves the stored secret (OAUTH-12).
	updateRes, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
		Provider: &pb.OAuthProviderConfigInput{
			Id:          "acme",
			DisplayName: "Acme Cloud v2",
			AuthUrl:     env.idp.authURL(),
			TokenUrl:    env.idp.tokenURL(),
			RevokeUrl:   env.idp.revokeURL(),
			UserInfoUrl: env.idp.userInfoURL(),
			ClientId:    "acme-client-id",
			Scopes:      []string{"read", "write"},
		},
	}))
	require.NoError(t, err)
	assert.Equal(t, "Acme Cloud v2", updateRes.Msg.Provider.DisplayName)
	assert.True(t, updateRes.Msg.Provider.HasClientSecret)

	// Saving with the provider's own canonical keychain reference is permitted (OAUTH-12).
	canonRes, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
		Provider: &pb.OAuthProviderConfigInput{
			Id:           "acme",
			DisplayName:  "Acme Cloud v2",
			AuthUrl:      env.idp.authURL(),
			TokenUrl:     env.idp.tokenURL(),
			RevokeUrl:    env.idp.revokeURL(),
			UserInfoUrl:  env.idp.userInfoURL(),
			ClientId:     "acme-client-id",
			ClientSecret: secrets.Ref("oauth-client-secret-acme"),
			Scopes:       []string{"read", "write"},
		},
	}))
	require.NoError(t, err)
	assert.True(t, canonRes.Msg.Provider.HasClientSecret)

	// ListOAuthProviders includes built-ins and custom provider with used_by_plugins.
	listRes, err := env.cfgCli.ListOAuthProviders(ctx, connect.NewRequest(&pb.ListOAuthProvidersRequest{}))
	require.NoError(t, err)
	assert.Equal(t, "memory", listRes.Msg.SecretStoreKind)
	var foundAcme *pb.OAuthProviderStatus
	for _, p := range listRes.Msg.Providers {
		if p.Id == "acme" {
			foundAcme = p
		}
	}
	require.NotNil(t, foundAcme)
	assert.Equal(t, []string{"acme-sync"}, foundAcme.UsedByPlugins)
	assert.False(t, foundAcme.Connected)

	// OAuthConnect streams auth_url then done + updated connected status.
	stream, err := env.cfgCli.OAuthConnect(ctx, connect.NewRequest(&pb.OAuthConnectRequest{
		ProviderId: "acme",
		Scopes:     []string{"profile"},
	}))
	require.NoError(t, err)
	defer stream.Close()

	require.True(t, stream.Receive())
	first := stream.Msg()
	assert.False(t, first.Done)
	require.NotEmpty(t, first.AuthUrl)

	completeLoopbackCallback(t, first.AuthUrl)

	require.True(t, stream.Receive())
	final := stream.Msg()
	assert.True(t, final.Done)
	require.NotNil(t, final.Status)
	assert.True(t, final.Status.Connected)
	assert.Equal(t, "alice@example.com", final.Status.Account)
	assert.Equal(t, []string{"read", "write"}, final.Status.GrantedScopes)
	assert.Equal(t, []string{"acme-sync"}, final.Status.UsedByPlugins)
	assert.Greater(t, final.Status.UpdatedAt, int64(0))
	assert.False(t, stream.Receive())
	require.NoError(t, stream.Err())

	env.idp.mu.Lock()
	assert.Equal(t, "super-secret-value", env.idp.lastClientSec)
	env.idp.mu.Unlock()

	// OAuthDisconnect revokes remotely and clears connection state.
	discRes, err := env.cfgCli.OAuthDisconnect(ctx, connect.NewRequest(&pb.OAuthDisconnectRequest{
		ProviderId: "acme",
	}))
	require.NoError(t, err)
	assert.Equal(t, int32(1), env.idp.revokeCalls.Load())
	assert.False(t, discRes.Msg.Status.Connected)
	assert.Empty(t, discRes.Msg.Status.Account)

	// RemoveOAuthProvider deletes config entry and client secret.
	remRes, err := env.cfgCli.RemoveOAuthProvider(ctx, connect.NewRequest(&pb.RemoveOAuthProviderRequest{
		Id: "acme",
	}))
	require.NoError(t, err)
	assert.NotEmpty(t, remRes.Msg.Path)
	_, secErr := env.mem.Get("oauth-client-secret-acme")
	assert.ErrorIs(t, secErr, secrets.ErrNotFound)

	// Removing again returns OAUTH_UNKNOWN_PROVIDER.
	_, err = env.cfgCli.RemoveOAuthProvider(ctx, connect.NewRequest(&pb.RemoveOAuthProviderRequest{Id: "acme"}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Equal(t, "OAUTH_UNKNOWN_PROVIDER", errorInfo(err).GetReason())
}

// TestOAuthConnectRejectsConcurrentFlow verifies only one OAuthConnect flow may
// run per provider ID at a time (Implements: OAUTH-13).
func TestOAuthConnectRejectsConcurrentFlow(t *testing.T) {
	env := setupOAuthServerEnv(t, true)
	ctx := context.Background()

	_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
		Provider: &pb.OAuthProviderConfigInput{
			Id:       "acme",
			AuthUrl:  env.idp.authURL(),
			TokenUrl: env.idp.tokenURL(),
			ClientId: "acme-client",
		},
	}))
	require.NoError(t, err)

	ctx1, cancel1 := context.WithCancel(ctx)
	defer cancel1()

	stream1, err := env.cfgCli.OAuthConnect(ctx1, connect.NewRequest(&pb.OAuthConnectRequest{ProviderId: "acme"}))
	require.NoError(t, err)
	defer stream1.Close()

	// Wait until flow 1 has emitted auth_url and is holding the per-provider lock.
	require.True(t, stream1.Receive())
	require.NotEmpty(t, stream1.Msg().AuthUrl)

	// Second concurrent connect for "acme" MUST be rejected with SIGN_IN_RUNNING.
	stream2, err := env.cfgCli.OAuthConnect(ctx, connect.NewRequest(&pb.OAuthConnectRequest{ProviderId: "acme"}))
	require.NoError(t, err)
	defer stream2.Close()
	assert.False(t, stream2.Receive())
	err2 := stream2.Err()
	require.Error(t, err2)
	assert.Equal(t, connect.CodeAlreadyExists, connect.CodeOf(err2))
	assert.Equal(t, "SIGN_IN_RUNNING", errorInfo(err2).GetReason())

	// Cancel flow 1 and confirm the lock is released.
	cancel1()
	for stream1.Receive() {
	}
	assert.Eventually(t, func() bool {
		end, ok := env.server.beginOAuthConnect("acme")
		if ok {
			end()
		}
		return ok
	}, 2*time.Second, 10*time.Millisecond)
}

// TestOAuthRPCErrorsAndValidation verifies input validation and error reason
// codes across all OAuth RPCs (Implements: OAUTH-12, OAUTH-13).
func TestOAuthRPCErrorsAndValidation(t *testing.T) {
	env := setupOAuthServerEnv(t, false)
	ctx := context.Background()

	cases := []struct {
		name       string
		call       func() error
		wantCode   connect.Code
		wantReason string
	}{
		{
			name: "Save nil provider",
			call: func() error {
				_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Save invalid provider ID",
			call: func() error {
				_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
					Provider: &pb.OAuthProviderConfigInput{Id: "BAD ID!"},
				}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Save non-HTTPS endpoint rejected",
			call: func() error {
				_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
					Provider: &pb.OAuthProviderConfigInput{
						Id:       "insecure",
						AuthUrl:  "http://example.com/auth",
						TokenUrl: "https://example.com/token",
						ClientId: "cid",
					},
				}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Save arbitrary keychain client_secret reference rejected",
			call: func() error {
				_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
					Provider: &pb.OAuthProviderConfigInput{
						Id:           "acme",
						AuthUrl:      "https://example.com/auth",
						TokenUrl:     "https://example.com/token",
						ClientId:     "cid",
						ClientSecret: "keychain:openai_api_key",
					},
				}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Save another provider keychain client_secret reference rejected",
			call: func() error {
				_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
					Provider: &pb.OAuthProviderConfigInput{
						Id:           "acme",
						AuthUrl:      "https://example.com/auth",
						TokenUrl:     "https://example.com/token",
						ClientId:     "cid",
						ClientSecret: "  keychain:oauth-client-secret-other  ",
					},
				}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Save builtin preset with pkce=false rejected",
			call: func() error {
				pkceOff := false
				_, err := env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
					Provider: &pb.OAuthProviderConfigInput{
						Id:       "google",
						ClientId: "cid",
						Pkce:     &pkceOff,
					},
				}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Remove invalid ID",
			call: func() error {
				_, err := env.cfgCli.RemoveOAuthProvider(ctx, connect.NewRequest(&pb.RemoveOAuthProviderRequest{Id: "../bad"}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Remove unknown provider",
			call: func() error {
				_, err := env.cfgCli.RemoveOAuthProvider(ctx, connect.NewRequest(&pb.RemoveOAuthProviderRequest{Id: "nope"}))
				return err
			},
			wantCode:   connect.CodeNotFound,
			wantReason: "OAUTH_UNKNOWN_PROVIDER",
		},
		{
			name: "Disconnect empty provider_id",
			call: func() error {
				_, err := env.cfgCli.OAuthDisconnect(ctx, connect.NewRequest(&pb.OAuthDisconnectRequest{}))
				return err
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Disconnect unknown provider",
			call: func() error {
				_, err := env.cfgCli.OAuthDisconnect(ctx, connect.NewRequest(&pb.OAuthDisconnectRequest{ProviderId: "missing"}))
				return err
			},
			wantCode:   connect.CodeNotFound,
			wantReason: "OAUTH_UNKNOWN_PROVIDER",
		},
		{
			name: "Connect empty provider_id",
			call: func() error {
				st, err := env.cfgCli.OAuthConnect(ctx, connect.NewRequest(&pb.OAuthConnectRequest{}))
				if err != nil {
					return err
				}
				defer st.Close()
				for st.Receive() {
				}
				return st.Err()
			},
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
		{
			name: "Connect unknown provider",
			call: func() error {
				st, err := env.cfgCli.OAuthConnect(ctx, connect.NewRequest(&pb.OAuthConnectRequest{ProviderId: "missing"}))
				if err != nil {
					return err
				}
				defer st.Close()
				for st.Receive() {
				}
				return st.Err()
			},
			wantCode:   connect.CodeNotFound,
			wantReason: "OAUTH_UNKNOWN_PROVIDER",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.Error(t, err)
			assert.Equal(t, tc.wantCode, connect.CodeOf(err))
			assert.Equal(t, tc.wantReason, errorInfo(err).GetReason())
		})
	}
}

// TestOAuthErrorMappings verifies toAPI and pluginError map every pkg/oauth
// sentinel error to its registered Connect code and ErrorInfo reason
// (Implements: OAUTH-12, OAUTH-13).
func TestOAuthErrorMappings(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantCode   connect.Code
		wantReason string
	}{
		{
			name:       "ErrNotConnected",
			err:        fmt.Errorf("wrapped: %w", oauth.ErrNotConnected),
			wantCode:   connect.CodeFailedPrecondition,
			wantReason: "OAUTH_NOT_CONNECTED",
		},
		{
			name:       "ErrReauthRequired",
			err:        fmt.Errorf("wrapped: %w", oauth.ErrReauthRequired),
			wantCode:   connect.CodeUnauthenticated,
			wantReason: "OAUTH_REAUTH_REQUIRED",
		},
		{
			name:       "ErrInsufficientScopes",
			err:        &oauth.InsufficientScopesError{Provider: "google", Missing: []string{"mail.send"}},
			wantCode:   connect.CodePermissionDenied,
			wantReason: "OAUTH_INSUFFICIENT_SCOPES",
		},
		{
			name:       "ErrUnknownProvider",
			err:        fmt.Errorf("wrapped: %w", oauth.ErrUnknownProvider),
			wantCode:   connect.CodeNotFound,
			wantReason: "OAUTH_UNKNOWN_PROVIDER",
		},
		{
			name:       "ErrInvalidConfig",
			err:        fmt.Errorf("wrapped: %w", oauth.ErrInvalidConfig),
			wantCode:   connect.CodeInvalidArgument,
			wantReason: "INVALID_ARGUMENT",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := toAPI(tc.err)
			assert.Equal(t, tc.wantCode, connect.CodeOf(apiErr))
			assert.Equal(t, tc.wantReason, errorInfo(apiErr).GetReason())

			plgErr := pluginError(tc.err)
			assert.Equal(t, tc.wantCode, connect.CodeOf(plgErr))
			assert.Equal(t, tc.wantReason, errorInfo(plgErr).GetReason())
		})
	}
	assert.NoError(t, oauthError(nil))
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(oauthError(context.Canceled)))
	assert.Equal(t, connect.CodeDeadlineExceeded, connect.CodeOf(oauthError(context.DeadlineExceeded)))
	assert.Equal(t, "SIGN_IN_FAILED", errorInfo(oauthError(errors.New("idp refused"))).GetReason())
}

// TestServerCloseClosesOAuthTokenBroker verifies Server.Close cleanly shuts
// down the injected oauth.TokenBroker (Implements: OAUTH-13).
func TestServerCloseClosesOAuthTokenBroker(t *testing.T) {
	mgr := oauth.NewManager(oauth.WithStore(&secrets.Memory{}))
	broker := oauth.NewTokenBroker(mgr)
	lease, err := broker.IssueLease("demo", map[string][]string{"google": {"read"}})
	require.NoError(t, err)
	require.NotEmpty(t, lease.Token)

	s := New(func(context.Context, string) (*engine.Workspace, error) { return nil, nil }, WithOAuth(mgr, broker))
	require.NoError(t, s.Close())

	_, err = broker.IssueLease("demo", map[string][]string{"google": {"read"}})
	assert.ErrorIs(t, err, oauth.ErrBrokerClosed)
}

// TestPluginOAuthMetadataSurfacedAcrossRPCs verifies InstalledPlugin,
// PluginReview, WorkspacePlugin, and PluginCLICommand carry declared OAuth
// requirements (Implements: OAUTH-10, OAUTH-13).
func TestPluginOAuthMetadataSurfacedAcrossRPCs(t *testing.T) {
	env := setupOAuthServerEnv(t, true)
	ctx := context.Background()

	installTestOAuthPlugin(t, env.cfgDir, "mail-helper", "google")

	// 1. ConfigService.ListInstalledPlugins -> InstalledPlugin.oauth & cli.commands[].oauth.
	installedRes, err := env.cfgCli.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	require.Len(t, installedRes.Msg.Plugins, 1)
	inst := installedRes.Msg.Plugins[0]
	require.Len(t, inst.Oauth, 1)
	assert.Equal(t, "google", inst.Oauth[0].Provider)
	assert.Equal(t, []string{"read", "write"}, inst.Oauth[0].Scopes)
	assert.True(t, inst.Oauth[0].Required)
	assert.Equal(t, "Access external API on your behalf", inst.Oauth[0].Reason)
	require.NotNil(t, inst.Cli)
	require.Len(t, inst.Cli.Commands, 1)
	assert.Equal(t, []string{"google"}, inst.Cli.Commands[0].Oauth)

	// 2. ConfigService.GetPluginReview -> PluginReview.oauth.
	revRes, err := env.cfgCli.GetPluginReview(ctx, connect.NewRequest(&pb.GetPluginReviewRequest{Name: "mail-helper"}))
	require.NoError(t, err)
	require.NotNil(t, revRes.Msg.Review)
	require.Len(t, revRes.Msg.Review.Oauth, 1)
	assert.Equal(t, "google", revRes.Msg.Review.Oauth[0].Provider)
	assert.Equal(t, []string{"read", "write"}, revRes.Msg.Review.Oauth[0].Scopes)
	assert.True(t, revRes.Msg.Review.Oauth[0].Required)

	// 3. WorkspaceService.ListWorkspacePlugins -> WorkspacePlugin.oauth & cli.commands[].oauth.
	wsDir := t.TempDir()
	wsRes, err := env.wsCli.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsRes.Msg.Plugins, 1)
	wp := wsRes.Msg.Plugins[0]
	require.Len(t, wp.Oauth, 1)
	assert.Equal(t, "google", wp.Oauth[0].Provider)
	assert.True(t, wp.Oauth[0].Required)
	require.NotNil(t, wp.Cli)
	require.Len(t, wp.Cli.Commands, 1)
	assert.Equal(t, []string{"google"}, wp.Cli.Commands[0].Oauth)

	// Also verify nil/empty conversion helper edge cases.
	assert.Nil(t, pluginOAuthReqsToProto(nil))
	assert.Nil(t, pluginSpecOAuthToProto(nil))
	gotReview := pluginReviewToProto(&api.PluginReview{
		Name: "x",
		OAuth: []api.PluginOAuthRequirement{
			{Provider: "github", Scopes: []string{"repo"}, Required: true, Reason: "Sync PRs"},
		},
	})
	require.Len(t, gotReview.Oauth, 1)
	assert.Equal(t, "github", gotReview.Oauth[0].Provider)
}

// TestLazyDefaultOAuthManager verifies Server lazily builds an oauth.Manager
// when WithOAuth is not passed (Implements: OAUTH-13).
func TestLazyDefaultOAuthManager(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	mem := &secrets.Memory{}
	secrets.SetDefault(mem)
	t.Cleanup(func() { secrets.SetDefault(nil) })

	s := New(func(context.Context, string) (*engine.Workspace, error) { return nil, nil }, WithConfigDir(filepath.Join(home, ".blitz")))
	t.Cleanup(func() { _ = s.Close() })
	ts := httptest.NewServer(s.Handler())
	t.Cleanup(ts.Close)

	cli := pb.NewConfigServiceClient(ts.Client(), ts.URL)
	res, err := cli.ListOAuthProviders(context.Background(), connect.NewRequest(&pb.ListOAuthProvidersRequest{}))
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(res.Msg.Providers), 4)
}

// TestOAuthConfigWriteFailureAndNonOAuthPlugin verifies error propagation when
// .env.toml cannot be written and skipping of installed plugins without OAuth
// declarations (Implements: OAUTH-13).
func TestOAuthConfigWriteFailureAndNonOAuthPlugin(t *testing.T) {
	env := setupOAuthServerEnv(t, true)
	ctx := context.Background()

	// Install a plugin without [[oauth]] so installedPluginOAuthUsers skips it cleanly.
	plainSrc := filepath.Join(t.TempDir(), "plain-plug")
	require.NoError(t, os.MkdirAll(plainSrc, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(plainSrc, "plugin.toml"), []byte("name = \"plain-plug\"\nversion = \"1.0.0\"\ndescription = \"No OAuth\"\n"), 0o644))
	store := &plugins.Store{Dir: filepath.Join(env.cfgDir, "plugins")}
	st, err := plugins.Fetch(ctx, plainSrc)
	require.NoError(t, err)
	defer st.Discard()
	_, err = store.Install(st)
	require.NoError(t, err)

	listRes, err := env.cfgCli.ListOAuthProviders(ctx, connect.NewRequest(&pb.ListOAuthProvidersRequest{}))
	require.NoError(t, err)
	assert.NotEmpty(t, listRes.Msg.Providers)

	// Block .env.toml with a directory so SaveOAuthProvider and RemoveOAuthProvider
	// surface INVALID_ARGUMENT on write failure.
	require.NoError(t, os.MkdirAll(filepath.Join(env.cfgDir, ".env.toml"), 0o755))
	_, err = env.cfgCli.SaveOAuthProvider(ctx, connect.NewRequest(&pb.SaveOAuthProviderRequest{
		Provider: &pb.OAuthProviderConfigInput{
			Id:       "acme",
			AuthUrl:  env.idp.authURL(),
			TokenUrl: env.idp.tokenURL(),
			ClientId: "cid",
		},
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

	_, err = env.cfgCli.RemoveOAuthProvider(ctx, connect.NewRequest(&pb.RemoveOAuthProviderRequest{Id: "google"}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}
