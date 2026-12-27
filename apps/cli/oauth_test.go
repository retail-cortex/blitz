// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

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
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/secrets"
	"github.com/retail-cortex/blitz/pkg/service/servicetest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeOAuthSettings is an in-memory boundary fake implementing
// oauthSettingsClient for deterministic CLI subcommand tests
// (Implements: OAUTH-15).
type fakeOAuthSettings struct {
	listResult  []client.OAuthProviderStatus
	listErr     error
	saveResult  client.OAuthProviderStatus
	savePath    string
	saveErr     error
	removePath  string
	removeErr   error
	connectURL  string
	connectRes  client.OAuthProviderStatus
	connectErr  error
	disconnRes  client.OAuthProviderStatus
	disconnErr  error
	gotSave     *client.OAuthProviderConfigInput
	gotRemoveID string
	gotLoginID  string
	gotScopes   []string
	gotLogoutID string
}

func (f *fakeOAuthSettings) ListOAuthProviders(context.Context) ([]client.OAuthProviderStatus, error) {
	return f.listResult, f.listErr
}

func (f *fakeOAuthSettings) SaveOAuthProvider(_ context.Context, in client.OAuthProviderConfigInput) (client.OAuthProviderStatus, string, error) {
	cp := in
	f.gotSave = &cp
	return f.saveResult, f.savePath, f.saveErr
}

func (f *fakeOAuthSettings) RemoveOAuthProvider(_ context.Context, id string) (string, error) {
	f.gotRemoveID = id
	return f.removePath, f.removeErr
}

func (f *fakeOAuthSettings) OAuthConnect(_ context.Context, providerID string, scopes []string, onAuthURL func(string)) (client.OAuthProviderStatus, error) {
	f.gotLoginID = providerID
	f.gotScopes = append([]string(nil), scopes...)
	if f.connectURL != "" && onAuthURL != nil {
		onAuthURL(f.connectURL)
	}
	return f.connectRes, f.connectErr
}

func (f *fakeOAuthSettings) OAuthDisconnect(_ context.Context, providerID string) (client.OAuthProviderStatus, error) {
	f.gotLogoutID = providerID
	return f.disconnRes, f.disconnErr
}

func withOAuthTestSeams(t *testing.T, svc oauthSettingsClient, attachErr error, openFn func(string), headless bool) {
	t.Helper()
	origAttach := attachOAuthSettings
	origOpen := oauthOpenBrowser
	origHeadless := oauthIsHeadless
	t.Cleanup(func() {
		attachOAuthSettings = origAttach
		oauthOpenBrowser = origOpen
		oauthIsHeadless = origHeadless
	})
	attachOAuthSettings = func(context.Context) (oauthSettingsClient, error) {
		if attachErr != nil {
			return nil, attachErr
		}
		return svc, nil
	}
	if openFn != nil {
		oauthOpenBrowser = openFn
	} else {
		oauthOpenBrowser = func(string) {}
	}
	oauthIsHeadless = func() bool { return headless }
}

func newCLIFakeOAuthIdP(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "cli-access-token",
			"refresh_token": "cli-refresh-token",
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "read write",
		})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"email": "alice@example.com"})
	})
	mux.HandleFunc("/revoke", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func installTestOAuthPlugin(t *testing.T, cfgDir string) {
	t.Helper()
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
	pStore := &plugins.Store{Dir: filepath.Join(cfgDir, "plugins")}
	staged, err := plugins.Fetch(context.Background(), plugSrc)
	require.NoError(t, err)
	defer staged.Discard()
	_, err = pStore.Install(staged)
	require.NoError(t, err)
}

func setupOAuthTestDaemon(t *testing.T) (*client.Settings, *httptest.Server) {
	t.Helper()
	home := isolate(t)
	cfgDir := filepath.Join(home, ".blitz")
	require.NoError(t, os.MkdirAll(cfgDir, 0o700))

	mem := &secrets.Memory{}
	secrets.SetDefault(mem)
	t.Cleanup(func() { secrets.SetDefault(nil) })

	idp := newCLIFakeOAuthIdP(t)
	now := time.Date(2026, 12, 26, 18, 0, 0, 0, time.UTC)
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
	installTestOAuthPlugin(t, cfgDir)

	srv := servicetest.NewWithOAuth(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model:       runtime.NewMockLLM("gemini-3.8-flash"),
			OAuth:       mgr,
			OAuthBroker: broker,
		})
	}, cfgDir, mgr, broker)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		ts.CloseClientConnections()
		ts.Close()
		_ = srv.Close()
	})
	return client.AttachSettingsHTTP(ts.Client(), ts.URL), idp
}

func triggerLoopbackCallback(t *testing.T, authURL string, wg *sync.WaitGroup) {
	t.Helper()
	parsed, err := url.Parse(authURL)
	require.NoError(t, err)
	cbURL := fmt.Sprintf("%s?code=auth-code-1&state=%s",
		parsed.Query().Get("redirect_uri"),
		url.QueryEscape(parsed.Query().Get("state")),
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		hc := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}
		resp, getErr := hc.Get(cbURL)
		if getErr == nil {
			_ = resp.Body.Close()
		}
	}()
}

// TestOAuthEndToEndWithDaemon verifies `blitz oauth add|list|login|logout|remove`
// end-to-end against an in-process servicetest daemon using pkg/client's
// Settings.*OAuth* RPC wrappers (Implements: OAUTH-15).
func TestOAuthEndToEndWithDaemon(t *testing.T) {
	settings, idp := setupOAuthTestDaemon(t)
	var opened []string
	var cbWG sync.WaitGroup
	withOAuthTestSeams(t, settings, nil, func(u string) {
		opened = append(opened, u)
		triggerLoopbackCallback(t, u, &cbWG)
	}, false)

	// Add custom provider reading client secret from stdin.
	out, err := runCLIWithInput(t, "top-secret-value\n",
		"oauth", "add", "acme",
		"--auth-url", idp.URL+"/authorize",
		"--token-url", idp.URL+"/token",
		"--revoke-url", idp.URL+"/revoke",
		"--user-info-url", idp.URL+"/userinfo",
		"--client-id", "acme-cid",
		"--display-name", "Acme Corp",
		"--client-secret-stdin",
		"--scope", "read,write",
	)
	require.NoError(t, err, out)
	assert.Contains(t, out, "✓ Saved OAuth provider acme")
	assert.NotContains(t, out, "top-secret-value", "client secret must never be echoed")

	// List shows built-in presets and custom provider with consuming plugin.
	out, err = runCLI(t, "oauth", "list")
	require.NoError(t, err, out)
	for _, want := range []string{"PROVIDER", "google", "preset", "needs client id", "acme", "custom", "not connected", "oauth-plug"} {
		assert.Contains(t, out, want)
	}

	// Login opens browser and completes PKCE loopback handshake.
	out, err = runCLI(t, "oauth", "login", "acme", "--scope", "write")
	cbWG.Wait()
	require.NoError(t, err, out)
	require.Len(t, opened, 1)
	assert.Contains(t, out, "Opening browser for acme...")
	assert.Contains(t, out, "✓ Connected to acme as alice@example.com.")

	// List reflects connected status, account, granted scopes, and plugin.
	out, err = runCLI(t, "oauth", "list")
	require.NoError(t, err, out)
	for _, want := range []string{"connected", "alice@example.com", "read, write", "oauth-plug"} {
		assert.Contains(t, out, want)
	}

	// Logout disconnects provider; remove deletes it and second remove returns exitUsage.
	out, err = runCLI(t, "oauth", "logout", "acme")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Disconnected from acme.")

	out, err = runCLI(t, "oauth", "remove", "acme")
	require.NoError(t, err, out)
	assert.Contains(t, out, "Removed OAuth provider acme")

	_, err = runCLI(t, "oauth", "remove", "acme")
	assert.Equal(t, exitUsage, exitCodeFor(err), "removing missing provider: %v", err)
}

// TestOAuthListTableStates verifies `blitz oauth list` renders every provider
// status, kind, account, scope, and plugin combination (Implements: OAUTH-15).
func TestOAuthListTableStates(t *testing.T) {
	isolate(t)
	cases := []struct {
		name     string
		list     []client.OAuthProviderStatus
		err      error
		wantCode int
		wantOut  []string
	}{
		{
			name:    "empty list",
			wantOut: []string{"No OAuth providers configured."},
		},
		{
			name: "all statuses and columns",
			list: []client.OAuthProviderStatus{
				{ID: "google", Configured: true, HasClientID: true, Connected: true, Account: "user@gmail.com", GrantedScopes: []string{"gmail.readonly"}, UsedByPlugins: []string{"mail-sync", "calendar"}},
				{ID: "github", Configured: true, HasClientID: true, ReauthRequired: true, Scopes: []string{"repo"}},
				{ID: "microsoft"},
				{ID: "acme", IsCustom: true, Configured: true, HasClientID: true, Scopes: []string{"read", "write"}},
			},
			wantOut: []string{
				"PROVIDER", "TYPE", "STATUS", "ACCOUNT", "SCOPES", "PLUGINS",
				"google", "preset", "connected", "user@gmail.com", "gmail.readonly", "mail-sync, calendar",
				"github", "reauth required", "repo",
				"microsoft", "needs client id",
				"acme", "custom", "not connected", "read, write",
			},
		},
		{
			name:     "daemon error",
			err:      errors.New("daemon unavailable"),
			wantCode: exitFailure,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withOAuthTestSeams(t, &fakeOAuthSettings{listResult: tc.list, listErr: tc.err}, nil, nil, false)
			out, err := runCLI(t, "oauth", "list")
			if tc.wantCode != 0 {
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, exitCodeFor(err))
				return
			}
			require.NoError(t, err, out)
			for _, want := range tc.wantOut {
				assert.Contains(t, out, want)
			}
		})
	}
}

// TestOAuthLoginModesAndErrors verifies `blitz oauth login` browser launch,
// `--no-browser`, headless fallback, `--scope` forwarding, and error codes
// (Implements: OAUTH-15).
func TestOAuthLoginModesAndErrors(t *testing.T) {
	isolate(t)
	const authURL = "https://auth.example.com/authorize?state=abc"

	cases := []struct {
		name       string
		args       []string
		headless   bool
		connectRes client.OAuthProviderStatus
		connectErr error
		wantOpened bool
		wantScopes []string
		wantOut    []string
		wantCode   int
	}{
		{
			name:       "opens browser and prints account",
			args:       []string{"oauth", "login", "google", "--scope", "mail.read", "--scope", "profile"},
			connectRes: client.OAuthProviderStatus{ID: "google", Connected: true, Account: "dev@example.com"},
			wantOpened: true,
			wantScopes: []string{"mail.read", "profile"},
			wantOut:    []string{"Opening browser for google...", authURL, "✓ Connected to google as dev@example.com."},
		},
		{
			name:       "no-browser prints URL without opening browser",
			args:       []string{"oauth", "login", "github", "--no-browser"},
			connectRes: client.OAuthProviderStatus{ID: "github", Connected: true},
			wantOut:    []string{"Open this URL in your browser to sign in to github:", authURL, "✓ Connected to github."},
		},
		{
			name:       "headless session prints URL without opening browser",
			args:       []string{"oauth", "login", "slack"},
			headless:   true,
			connectRes: client.OAuthProviderStatus{ID: "slack", Connected: true, Account: "workspace-user"},
			wantOut:    []string{"Open this URL in your browser to sign in to slack:", authURL, "✓ Connected to slack as workspace-user."},
		},
		{name: "unknown provider returns exitUsage", args: []string{"oauth", "login", "nope"}, connectErr: oauth.ErrUnknownProvider, wantCode: exitUsage},
		{name: "canceled returns exitInterrupted", args: []string{"oauth", "login", "google"}, connectErr: context.Canceled, wantCode: exitInterrupted},
		{name: "connect error returns exitFailure", args: []string{"oauth", "login", "google"}, connectErr: errors.New("callback timed out"), wantCode: exitFailure},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeOAuthSettings{connectURL: authURL, connectRes: tc.connectRes, connectErr: tc.connectErr}
			var opened []string
			withOAuthTestSeams(t, fake, nil, func(u string) { opened = append(opened, u) }, tc.headless)

			out, err := runCLI(t, tc.args...)
			if tc.wantCode != 0 {
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, exitCodeFor(err))
				return
			}
			require.NoError(t, err, out)
			assert.Equal(t, tc.wantOpened, len(opened) == 1, "opened=%v", opened)
			assert.Equal(t, tc.wantScopes, fake.gotScopes)
			for _, want := range tc.wantOut {
				assert.Contains(t, out, want)
			}
		})
	}
}

// TestOAuthAddFlagsAndValidation verifies `blitz oauth add` flags, stdin secret
// ingestion, `--no-pkce`, and usage validation (Implements: OAUTH-15).
func TestOAuthAddFlagsAndValidation(t *testing.T) {
	isolate(t)
	pkceFalse := false
	cases := []struct {
		name     string
		stdin    string
		args     []string
		saveErr  error
		wantIn   *client.OAuthProviderConfigInput
		wantOut  string
		wantCode int
	}{
		{
			name:  "all flags with client-secret-stdin and no-pkce",
			stdin: "stdin-secret-42\n",
			args: []string{
				"oauth", "add", "acme",
				"--auth-url", "https://auth.acme.example/authorize",
				"--token-url", "https://auth.acme.example/token",
				"--revoke-url", "https://auth.acme.example/revoke",
				"--user-info-url", "https://auth.acme.example/userinfo",
				"--client-id", "cid-99", "--display-name", "Acme", "--client-secret-stdin",
				"--scope", "read", "--scope", "write", "--redirect-port", "18443", "--no-pkce",
			},
			wantIn: &client.OAuthProviderConfigInput{
				ID: "acme", DisplayName: "Acme", AuthURL: "https://auth.acme.example/authorize",
				TokenURL: "https://auth.acme.example/token", RevokeURL: "https://auth.acme.example/revoke",
				UserInfoURL: "https://auth.acme.example/userinfo", ClientID: "cid-99",
				ClientSecret: "stdin-secret-42", Scopes: []string{"read", "write"}, PKCE: &pkceFalse, RedirectPort: 18443,
			},
			wantOut: "✓ Saved OAuth provider acme (/tmp/.env.toml).",
		},
		{
			name:    "default pkce leaves PKCE pointer nil",
			args:    []string{"oauth", "add", "google", "--client-id", "google-cid"},
			wantIn:  &client.OAuthProviderConfigInput{ID: "google", ClientID: "google-cid"},
			wantOut: "✓ Saved OAuth provider google (/tmp/.env.toml).",
		},
		{name: "invalid provider ID", args: []string{"oauth", "add", "BAD_ID!", "--client-id", "cid"}, wantCode: exitUsage},
		{name: "missing client-id", args: []string{"oauth", "add", "acme", "--auth-url", "https://a.example/auth"}, wantCode: exitUsage},
		{name: "empty client-secret-stdin", stdin: "   \n", args: []string{"oauth", "add", "acme", "--client-id", "cid", "--client-secret-stdin"}, wantCode: exitUsage},
		{name: "invalid config from service", args: []string{"oauth", "add", "acme", "--client-id", "cid"}, saveErr: oauth.ErrInvalidConfig, wantCode: exitUsage},
		{name: "service write failure", args: []string{"oauth", "add", "acme", "--client-id", "cid"}, saveErr: errors.New("disk full"), wantCode: exitFailure},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeOAuthSettings{saveResult: client.OAuthProviderStatus{ID: tc.args[2]}, savePath: "/tmp/.env.toml", saveErr: tc.saveErr}
			withOAuthTestSeams(t, fake, nil, nil, false)
			out, err := runCLIWithInput(t, tc.stdin, tc.args...)
			if tc.wantCode != 0 {
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, exitCodeFor(err))
				return
			}
			require.NoError(t, err, out)
			assert.Contains(t, out, tc.wantOut)
			assert.Equal(t, tc.wantIn, fake.gotSave)
		})
	}
}

// TestOAuthLogoutRemoveAndServiceErrors verifies `logout`, `remove`, and
// service-attachment error handling across all `blitz oauth` subcommands
// (Implements: OAUTH-15).
func TestOAuthLogoutRemoveAndServiceErrors(t *testing.T) {
	isolate(t)
	cases := []struct {
		name       string
		args       []string
		attachErr  error
		disconnErr error
		removeErr  error
		wantOut    string
		wantCode   int
	}{
		{name: "logout succeeds", args: []string{"oauth", "logout", "google"}, wantOut: "Disconnected from google."},
		{name: "logout unknown provider", args: []string{"oauth", "logout", "unknown"}, disconnErr: oauth.ErrUnknownProvider, wantCode: exitUsage},
		{name: "logout service error", args: []string{"oauth", "logout", "google"}, disconnErr: errors.New("keychain locked"), wantCode: exitFailure},
		{name: "remove via rm alias succeeds", args: []string{"oauth", "rm", "acme"}, wantOut: "Removed OAuth provider acme (/tmp/.env.toml)."},
		{name: "remove unknown provider", args: []string{"oauth", "remove", "ghost"}, removeErr: oauth.ErrUnknownProvider, wantCode: exitUsage},
		{name: "remove service error", args: []string{"oauth", "remove", "acme"}, removeErr: errors.New("permission denied"), wantCode: exitFailure},
		{name: "attach failure on list", args: []string{"oauth", "list"}, attachErr: errors.New("service unavailable"), wantCode: exitFailure},
		{name: "attach failure on login", args: []string{"oauth", "login", "google"}, attachErr: errors.New("service unavailable"), wantCode: exitFailure},
		{name: "attach failure on logout", args: []string{"oauth", "logout", "google"}, attachErr: errors.New("service unavailable"), wantCode: exitFailure},
		{name: "attach failure on add", args: []string{"oauth", "add", "acme", "--client-id", "cid"}, attachErr: errors.New("service unavailable"), wantCode: exitFailure},
		{name: "attach failure on remove", args: []string{"oauth", "remove", "acme"}, attachErr: errors.New("service unavailable"), wantCode: exitFailure},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeOAuthSettings{
				disconnRes: client.OAuthProviderStatus{ID: "google"},
				disconnErr: tc.disconnErr,
				removePath: "/tmp/.env.toml",
				removeErr:  tc.removeErr,
			}
			withOAuthTestSeams(t, fake, tc.attachErr, nil, false)
			out, err := runCLI(t, tc.args...)
			if tc.wantCode != 0 {
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, exitCodeFor(err))
				return
			}
			require.NoError(t, err, out)
			assert.Contains(t, out, tc.wantOut)
		})
	}
}

// TestOAuthHelpers verifies headless environment detection, error exit-code
// mapping, and default service attachment error behavior (Implements: OAUTH-15).
func TestOAuthHelpers(t *testing.T) {
	t.Run("isHeadlessBrowserEnv", func(t *testing.T) {
		cases := []struct {
			name string
			goos string
			env  map[string]string
			want bool
		}{
			{name: "darwin desktop", goos: "darwin", env: map[string]string{}, want: false},
			{name: "darwin ssh connection", goos: "darwin", env: map[string]string{"SSH_CONNECTION": "1.2.3.4 22"}, want: true},
			{name: "darwin ssh tty", goos: "darwin", env: map[string]string{"SSH_TTY": "/dev/pts/0"}, want: true},
			{name: "linux headless", goos: "linux", env: map[string]string{}, want: true},
			{name: "linux x11", goos: "linux", env: map[string]string{"DISPLAY": ":0"}, want: false},
			{name: "linux wayland", goos: "linux", env: map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, want: false},
			{name: "windows desktop", goos: "windows", env: map[string]string{}, want: false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := isHeadlessBrowserEnv(tc.goos, func(k string) string { return tc.env[k] })
				assert.Equal(t, tc.want, got)
			})
		}
		_ = oauthIsHeadless()
	})

	t.Run("oauthCommandError", func(t *testing.T) {
		assert.NoError(t, oauthCommandError(nil))
		assert.Equal(t, exitInterrupted, exitCodeFor(oauthCommandError(context.Canceled)))
		assert.Equal(t, exitUsage, exitCodeFor(oauthCommandError(oauth.ErrUnknownProvider)))
		assert.Equal(t, exitUsage, exitCodeFor(oauthCommandError(oauth.ErrInvalidConfig)))
		assert.Equal(t, exitFailure, exitCodeFor(oauthCommandError(errors.New("boom"))))
	})

	t.Run("default attachOAuthSettings connects to service and propagates startup error", func(t *testing.T) {
		isolate(t)
		out, err := runCLI(t, "oauth", "list")
		require.NoError(t, err, out)
		assert.Contains(t, out, "google")

		file := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		t.Setenv("BLITZ_SOCKET", filepath.Join(file, "s.sock"))
		_, err = runCLI(t, "oauth", "list")
		assert.ErrorContains(t, err, "starting the Blitz service")
	})
}
