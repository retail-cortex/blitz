// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/oauth"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeOAuthResolver struct {
	mu     sync.Mutex
	tokens map[string]oauth.Token
	errs   map[string]error
	calls  []oauthResolveCall
}

type oauthResolveCall struct {
	provider string
	scopes   []string
}

func (f *fakeOAuthResolver) GetAccessToken(_ context.Context, providerID string, requiredScopes []string) (oauth.Token, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, oauthResolveCall{provider: providerID, scopes: slices.Clone(requiredScopes)})
	if err, ok := f.errs[providerID]; ok && err != nil {
		return oauth.Token{}, err
	}
	tok, ok := f.tokens[providerID]
	if !ok {
		return oauth.Token{}, fmt.Errorf("%w: %s", oauth.ErrNotConnected, providerID)
	}
	return tok, nil
}

func (f *fakeOAuthResolver) setToken(providerID string, tok oauth.Token) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.tokens == nil {
		f.tokens = map[string]oauth.Token{}
	}
	f.tokens[providerID] = tok
}

type captureScriptBox struct {
	fn func(ctx context.Context, req ScriptRequest) (ScriptResult, error)
}

func (b captureScriptBox) Name() string { return "oauth-test-box" }

func (b captureScriptBox) Run(ctx context.Context, req ScriptRequest) (ScriptResult, error) {
	return b.fn(ctx, req)
}

func envMap(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, kv := range env {
		k, v, ok := strings.Cut(kv, "=")
		if ok {
			out[k] = v
		}
	}
	return out
}

func makeOAuthGoPlugin(t *testing.T, pluginTOML, cliTOML string) (*plugins.Plugin, string) {
	t.Helper()
	binRel := fmt.Sprintf("bin/tool-%s-%s", runtime.GOOS, runtime.GOARCH)
	return makePluginDir(t, map[string]string{
		"plugin.toml": pluginTOML,
		"cli.toml":    cliTOML,
		binRel:        "#!/bin/sh\n",
	})
}

func fetchBrokerStatus(t *testing.T, url, bearer string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	require.NoError(t, err)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}

// TestPluginCLIOAuthTokenInjectionAndBrokerLease verifies BLITZ_OAUTH_TOKENS
// injection, scoped TokenBroker lease issuance and post-exit revocation, and
// pkg/redact.Remember scrubbing across stdout, stderr, and envelope outputs
// (Implements: OAUTH-11, OAUTH-12).
func TestPluginCLIOAuthTokenInjectionAndBrokerLease(t *testing.T) {
	wsDir := evalTempDir(t)
	ws, err := OpenWorkspace(WorkspaceOptions{Dir: wsDir})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	const secretAccess = "ya29.plugincli-secret-access-token-99887766"
	expiry := time.Date(2027, 1, 2, 3, 4, 5, 0, time.UTC)
	resolver := &fakeOAuthResolver{
		tokens: map[string]oauth.Token{
			"google": {
				Provider:    "google",
				AccessToken: secretAccess,
				TokenType:   "Bearer",
				ExpiresAt:   expiry,
				Scopes:      []string{"https://www.googleapis.com/auth/gmail.readonly"},
			},
		},
	}
	broker := oauth.NewTokenBroker(resolver)
	t.Cleanup(func() { _ = broker.Close() })

	plug, hash := makeOAuthGoPlugin(t, `name = "gmail-cli"
version = "1.0.0"

[[oauth]]
provider = "google"
scopes = ["https://www.googleapis.com/auth/gmail.readonly"]
required = true
reason = "Read Gmail threads"
`, `protocol = "blitz-plugin-cli/v1"
runtime = "go"
binary = "bin/tool-{os}-{arch}"

[[commands]]
name = "sync"
summary = "Sync emails"
network = true
oauth = ["google"]
`)

	var capturedURL, capturedLeaseToken string
	var gotTokens map[string]oauthTokenEnvEntry

	box := captureScriptBox{
		fn: func(_ context.Context, req ScriptRequest) (ScriptResult, error) {
			env := envMap(req.Env)
			rawTokens := env[plugins.OAuthTokensEnvVar]
			require.NotEmpty(t, rawTokens, "BLITZ_OAUTH_TOKENS must be injected")
			require.NoError(t, json.Unmarshal([]byte(rawTokens), &gotTokens))

			capturedURL = env[plugins.OAuthTokenURLEnvVar]
			capturedLeaseToken = env[plugins.OAuthBrokerTokenEnvVar]
			require.NotEmpty(t, capturedURL, "BLITZ_OAUTH_TOKEN_URL must be injected for network command")
			require.NotEmpty(t, capturedLeaseToken, "BLITZ_OAUTH_BROKER_TOKEN must be injected for network command")

			// While running, the broker lease MUST vend the declared provider and reject undeclared ones.
			status, body := fetchBrokerStatus(t, capturedURL+"?provider=google", capturedLeaseToken)
			assert.Equal(t, http.StatusOK, status)
			assert.Contains(t, string(body), secretAccess)

			statusForbidden, _ := fetchBrokerStatus(t, capturedURL+"?provider=github", capturedLeaseToken)
			assert.Equal(t, http.StatusForbidden, statusForbidden)

			// Deliberately echo both secrets to stdout, stderr, and result.json to prove redaction (OAUTH-12).
			envelope := PluginCLIEnvelope{
				Protocol:   plugins.CLIProtocol,
				Status:     "ok",
				Message:    "leaked access=" + secretAccess + " lease=" + capturedLeaseToken,
				Artifacts:  []string{"artifact-" + secretAccess},
				NextPrompt: "next-" + capturedLeaseToken,
			}
			envJSON, err := json.Marshal(envelope)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(filepath.Join(env["BLITZ_OUTPUT_DIR"], "result.json"), envJSON, 0o600))

			_, _ = io.WriteString(req.Stdout, "stdout-leak:"+secretAccess+":"+capturedLeaseToken+"\n")
			_, _ = io.WriteString(req.Stderr, "stderr-leak:"+secretAccess+":"+capturedLeaseToken+"\n")
			return ScriptResult{ExitCode: 0}, nil
		},
	}

	runner := NewPluginCLI(PluginCLIConfig{
		Workspace:   ws,
		Box:         box,
		OAuth:       resolver,
		OAuthBroker: broker,
	})

	res, err := runner.Run(context.Background(), PluginCLIRequest{
		Plugin:  plug,
		Hash:    hash,
		Command: "sync",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)

	require.Contains(t, gotTokens, "google")
	assert.Equal(t, secretAccess, gotTokens["google"].AccessToken)
	assert.Equal(t, "Bearer", gotTokens["google"].TokenType)
	require.NotNil(t, gotTokens["google"].ExpiresAt)
	assert.Equal(t, expiry, *gotTokens["google"].ExpiresAt)

	// Verify stdout, stderr, and envelope were scrubbed via redact.Remember (OAUTH-12).
	assert.NotContains(t, res.Stdout, secretAccess)
	assert.NotContains(t, res.Stdout, capturedLeaseToken)
	assert.Contains(t, res.Stdout, "[REDACTED]")
	assert.NotContains(t, res.Stderr, secretAccess)
	assert.NotContains(t, res.Stderr, capturedLeaseToken)
	require.NotNil(t, res.Envelope)
	assert.NotContains(t, res.Envelope.Message, secretAccess)
	assert.NotContains(t, res.Envelope.Message, capturedLeaseToken)
	assert.NotContains(t, res.Envelope.Artifacts[0], secretAccess)
	assert.NotContains(t, res.Envelope.NextPrompt, capturedLeaseToken)

	// After command exit, the broker lease MUST be revoked immediately (OAUTH-11).
	statusAfter, _ := fetchBrokerStatus(t, capturedURL+"?provider=google", capturedLeaseToken)
	assert.Equal(t, http.StatusUnauthorized, statusAfter)
}

// TestPluginCLIOAuthErrors verifies typed error handling for required providers,
// graceful omission for optional providers, and least-privilege isolation for
// non-OAuth commands (Implements: OAUTH-09, OAUTH-11).
func TestPluginCLIOAuthErrors(t *testing.T) {
	wsDir := evalTempDir(t)
	ws, err := OpenWorkspace(WorkspaceOptions{Dir: wsDir})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	plug, hash := makeOAuthGoPlugin(t, `name = "oauth-err-cli"
version = "1.0.0"

[[oauth]]
provider = "google"
scopes = ["gmail.readonly"]
required = true

[[oauth]]
provider = "slack"
scopes = ["chat:write"]
required = false
`, `protocol = "blitz-plugin-cli/v1"
runtime = "go"
binary = "bin/tool-{os}-{arch}"

[[commands]]
name = "req-cmd"
network = true
oauth = ["google"]

[[commands]]
name = "opt-cmd"
network = true
oauth = ["slack"]

[[commands]]
name = "plain-cmd"
network = false
`)

	cases := []struct {
		name      string
		cmd       string
		resolver  OAuthTokenResolver
		wantErrIs error
		checkEnv  func(t *testing.T, env map[string]string)
	}{
		{
			name:      "required provider not connected",
			cmd:       "req-cmd",
			resolver:  &fakeOAuthResolver{},
			wantErrIs: oauth.ErrNotConnected,
		},
		{
			name:      "required provider with nil resolver",
			cmd:       "req-cmd",
			resolver:  nil,
			wantErrIs: oauth.ErrNotConnected,
		},
		{
			name: "required provider reauth required",
			cmd:  "req-cmd",
			resolver: &fakeOAuthResolver{
				errs: map[string]error{"google": oauth.ErrReauthRequired},
			},
			wantErrIs: oauth.ErrReauthRequired,
		},
		{
			name: "required provider insufficient scopes",
			cmd:  "req-cmd",
			resolver: &fakeOAuthResolver{
				errs: map[string]error{
					"google": &oauth.InsufficientScopesError{Provider: "google", Missing: []string{"gmail.readonly"}},
				},
			},
			wantErrIs: oauth.ErrInsufficientScopes,
		},
		{
			name:     "optional provider unconnected skips cleanly",
			cmd:      "opt-cmd",
			resolver: &fakeOAuthResolver{},
			checkEnv: func(t *testing.T, env map[string]string) {
				t.Helper()
				assert.Empty(t, env[plugins.OAuthTokensEnvVar])
			},
		},
		{
			name: "optional provider insufficient scopes skips cleanly",
			cmd:  "opt-cmd",
			resolver: &fakeOAuthResolver{
				errs: map[string]error{
					"slack": &oauth.InsufficientScopesError{Provider: "slack", Missing: []string{"chat:write"}},
				},
			},
			checkEnv: func(t *testing.T, env map[string]string) {
				t.Helper()
				assert.Empty(t, env[plugins.OAuthTokensEnvVar])
			},
		},
		{
			name: "command without oauth receives no tokens (least privilege)",
			cmd:  "plain-cmd",
			resolver: &fakeOAuthResolver{
				tokens: map[string]oauth.Token{
					"google": {Provider: "google", AccessToken: "ya29.should-not-leak-to-plain-cmd"},
				},
			},
			checkEnv: func(t *testing.T, env map[string]string) {
				t.Helper()
				assert.Empty(t, env[plugins.OAuthTokensEnvVar])
				assert.Empty(t, env[plugins.OAuthTokenURLEnvVar])
				assert.Empty(t, env[plugins.OAuthBrokerTokenEnvVar])
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seenEnv map[string]string
			runner := NewPluginCLI(PluginCLIConfig{
				Workspace: ws,
				Box: captureScriptBox{
					fn: func(_ context.Context, req ScriptRequest) (ScriptResult, error) {
						seenEnv = envMap(req.Env)
						return ScriptResult{ExitCode: 0}, nil
					},
				},
				OAuth: tc.resolver,
			})
			res, err := runner.Run(context.Background(), PluginCLIRequest{
				Plugin:  plug,
				Hash:    hash,
				Command: tc.cmd,
			})
			if tc.wantErrIs != nil {
				require.ErrorIs(t, err, tc.wantErrIs)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 0, res.ExitCode)
			if tc.checkEnv != nil {
				tc.checkEnv(t, seenEnv)
			}
		})
	}
}

// TestScriptHooksOAuthInjection verifies plugin command hooks receive fresh
// BLITZ_OAUTH_TOKENS right before spawning, register tokens with redact.Remember,
// fail closed when configured, and HTTP hooks resolve {oauth:<provider>} headers
// (Implements: OAUTH-11, OAUTH-12).
func TestScriptHooksOAuthInjection(t *testing.T) {
	wsDir := t.TempDir()
	outFile := filepath.Join(wsDir, "hook-oauth.json")
	const hookSecret = "gho_hook-secret-access-token-1234567890"

	resolver := &fakeOAuthResolver{
		tokens: map[string]oauth.Token{
			"github": {
				Provider:    "github",
				AccessToken: hookSecret,
				TokenType:   "Bearer",
				Scopes:      []string{"repo"},
			},
		},
	}

	var gotAuthHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthHeader = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{}`)
	}))
	defer srv.Close()

	h, err := NewScriptHooks(config.HooksConfig{
		PromptSubmit: []config.HookConfig{
			{
				Command:       `printf '%s' "$BLITZ_OAUTH_TOKENS" > ` + outFile,
				OAuth:         []string{"github"},
				OAuthScopes:   map[string][]string{"github": {"repo"}},
				OAuthRequired: map[string]bool{"github": true},
			},
			{
				Type:          config.HookHTTP,
				URL:           srv.URL,
				Headers:       map[string]string{"Authorization": "Bearer {oauth:github}"},
				OAuth:         []string{"github"},
				OAuthScopes:   map[string][]string{"github": {"repo"}},
				OAuthRequired: map[string]bool{"github": true},
			},
		},
	}, &ExecEnv{}, wsDir, nil)
	require.NoError(t, err)
	defer h.Close()
	h.SetOAuth(resolver)

	out := h.PromptSubmitContext(context.Background(), "s1", "hello")
	assert.False(t, out.Blocked)

	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	var parsed map[string]oauthTokenEnvEntry
	require.NoError(t, json.Unmarshal(data, &parsed))
	require.Contains(t, parsed, "github")
	assert.Equal(t, hookSecret, parsed["github"].AccessToken)
	assert.Equal(t, "Bearer "+hookSecret, gotAuthHeader)
	assert.Equal(t, "[REDACTED]", redact.Mask(hookSecret))

	// Required unconnected provider blocks when fail_closed = true.
	hFail, err := NewScriptHooks(config.HooksConfig{
		PromptSubmit: []config.HookConfig{
			{
				Command:       `echo should-not-run`,
				OAuth:         []string{"google"},
				OAuthRequired: map[string]bool{"google": true},
				FailClosed:    true,
			},
		},
	}, &ExecEnv{}, wsDir, nil)
	require.NoError(t, err)
	defer hFail.Close()
	hFail.SetOAuth(resolver)

	blocked := hFail.PromptSubmitContext(context.Background(), "s1", "hello")
	assert.True(t, blocked.Blocked)
	assert.Contains(t, blocked.Reason, oauth.ErrNotConnected.Error())
}

// TestMCPStdioOAuthLeaseLifecycle verifies stdio plugin MCP servers do not
// mint leases during buildServer probe, receive BLITZ_OAUTH_TOKENS +
// BLITZ_OAUTH_TOKEN_URL + BLITZ_OAUTH_BROKER_TOKEN on Connect, and revoke
// their lease on stop/close (Implements: OAUTH-11, OAUTH-12).
func TestMCPStdioOAuthLeaseLifecycle(t *testing.T) {
	const mcpAccess = "ya29.mcp-stdio-secret-access-token-445566"
	resolver := &fakeOAuthResolver{
		tokens: map[string]oauth.Token{
			"google": {
				Provider:    "google",
				AccessToken: mcpAccess,
				TokenType:   "Bearer",
				Scopes:      []string{"gmail.readonly"},
			},
		},
	}
	broker := oauth.NewTokenBroker(resolver)
	t.Cleanup(func() { _ = broker.Close() })

	outFile := filepath.Join(t.TempDir(), "mcp-env.txt")
	scriptPath := filepath.Join(t.TempDir(), "fake-mcp.sh")
	script := fmt.Sprintf(`#!/bin/sh
{
  printf 'TOKENS=%%s\n' "$BLITZ_OAUTH_TOKENS"
  printf 'URL=%%s\n' "$BLITZ_OAUTH_TOKEN_URL"
  printf 'LEASE=%%s\n' "$BLITZ_OAUTH_BROKER_TOKEN"
} > %q
# Stay alive until stdin closes.
cat >/dev/null
`, outFile)
	require.NoError(t, os.WriteFile(scriptPath, []byte(script), 0o700))

	cfg := config.MCPServerConfig{
		Name:          "gmail-mcp",
		Command:       "/bin/sh",
		Args:          []string{scriptPath},
		OAuth:         []string{"google"},
		OAuthScopes:   map[string][]string{"google": {"gmail.readonly"}},
		OAuthRequired: map[string]bool{"google": true},
		OAuthPlugin:   "gmail-plugin",
	}
	mgr, err := NewMCPManager([]config.MCPServerConfig{cfg}, &ExecEnv{}, nil)
	require.NoError(t, err)
	defer mgr.Close()
	mgr.SetOAuth(resolver, broker)

	// Probe during NewMCPManager MUST NOT have resolved any token.
	resolver.mu.Lock()
	assert.Empty(t, resolver.calls)
	resolver.mu.Unlock()

	require.Len(t, mgr.servers, 1)
	tr := mgr.servers[0].transport
	require.NotNil(t, tr)

	conn, err := tr.Connect(context.Background())
	require.NoError(t, err)

	// Wait until the child script has written its env file.
	var envText string
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		b, rerr := os.ReadFile(outFile)
		if rerr != nil {
			assert.NoError(c, rerr)
			return
		}
		if !strings.Contains(string(b), "LEASE=") {
			assert.Fail(c, "waiting for LEASE line")
			return
		}
		envText = string(b)
	}, 5*time.Second, 20*time.Millisecond)

	var tokensRaw, brokerURL, leaseToken string
	for _, line := range strings.Split(strings.TrimSpace(envText), "\n") {
		switch {
		case strings.HasPrefix(line, "TOKENS="):
			tokensRaw = strings.TrimPrefix(line, "TOKENS=")
		case strings.HasPrefix(line, "URL="):
			brokerURL = strings.TrimPrefix(line, "URL=")
		case strings.HasPrefix(line, "LEASE="):
			leaseToken = strings.TrimPrefix(line, "LEASE=")
		}
	}
	var parsed map[string]oauthTokenEnvEntry
	require.NoError(t, json.Unmarshal([]byte(tokensRaw), &parsed))
	assert.Equal(t, mcpAccess, parsed["google"].AccessToken)
	require.NotEmpty(t, brokerURL)
	require.NotEmpty(t, leaseToken)

	// Verify both access token and broker lease token are registered for redaction (OAUTH-12).
	assert.Equal(t, "[REDACTED]", redact.Mask(mcpAccess))
	assert.Equal(t, "[REDACTED]", redact.Mask(leaseToken))

	// Lease is active while the MCP server runs.
	status, body := fetchBrokerStatus(t, brokerURL+"?provider=google", leaseToken)
	assert.Equal(t, http.StatusOK, status)
	assert.Contains(t, string(body), mcpAccess)

	// Closing the MCP manager revokes the lease immediately (OAUTH-11).
	_ = conn.Close()
	mgr.Close()

	statusAfter, _ := fetchBrokerStatus(t, brokerURL+"?provider=google", leaseToken)
	assert.Equal(t, http.StatusUnauthorized, statusAfter)
}

// TestMCPHTTPOAuthHeaderTransport verifies HTTP MCP servers declaring oauth
// resolve {oauth:<provider>} dynamically on every HTTP request, pick up
// refreshed tokens, reject undeclared providers, and register tokens with
// redact.Remember (Implements: OAUTH-11, OAUTH-12).
func TestMCPHTTPOAuthHeaderTransport(t *testing.T) {
	const tok1 = "ya29.http-mcp-token-generation-one-1111"
	const tok2 = "ya29.http-mcp-token-generation-two-2222"

	resolver := &fakeOAuthResolver{
		tokens: map[string]oauth.Token{
			"google": {Provider: "google", AccessToken: tok1, TokenType: "Bearer"},
		},
	}

	var mu sync.Mutex
	var gotAuth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	mgr, err := NewMCPManager([]config.MCPServerConfig{
		{
			Name:        "http-oauth-mcp",
			URL:         srv.URL,
			Headers:     map[string]string{"Authorization": "Bearer {oauth:google}", "X-Static": "keep"},
			OAuth:       []string{"google"},
			OAuthScopes: map[string][]string{"google": {"gmail.readonly"}},
		},
	}, nil, nil)
	require.NoError(t, err)
	defer mgr.Close()
	mgr.SetOAuth(resolver, nil)

	client := mgr.httpClientFor(mgr.servers[0].cfg)
	req1, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp1, err := client.Do(req1)
	require.NoError(t, err)
	resp1.Body.Close()

	// Rotate token in resolver; the next HTTP request MUST receive the new token.
	resolver.setToken("google", oauth.Token{Provider: "google", AccessToken: tok2, TokenType: "Bearer"})
	req2, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp2, err := client.Do(req2)
	require.NoError(t, err)
	resp2.Body.Close()

	assert.Equal(t, []string{"Bearer " + tok1, "Bearer " + tok2}, gotAuth)
	assert.Equal(t, "[REDACTED]", redact.Mask(tok1))
	assert.Equal(t, "[REDACTED]", redact.Mask(tok2))

	// Undeclared provider in header MUST fail (least privilege).
	badClient := mgr.httpClientFor(config.MCPServerConfig{
		Name:    "sneaky",
		URL:     srv.URL,
		Headers: map[string]string{"Authorization": "Bearer {oauth:github}"},
		OAuth:   []string{"google"},
	})
	reqBad, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	_, err = badClient.Do(reqBad)
	require.Error(t, err)
	assert.ErrorContains(t, err, `undeclared OAuth provider "github"`)

	// Missing resolver returns oauth.ErrNotConnected.
	mgr.SetOAuth(nil, nil)
	reqNoRes, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	_, err = client.Do(reqNoRes)
	require.Error(t, err)
	assert.True(t, errors.Is(err, oauth.ErrNotConnected))
}

// TestOAuthHelpersEdgeCases covers optional-provider nil/unexpected errors,
// default required maps, header placeholder cache hits, and resolver errors
// (Implements: OAUTH-11, OAUTH-12).
func TestOAuthHelpersEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Empty provider list is a no-op.
	raw, lease, err := resolveOAuthTokensJSON(ctx, nil, "test", nil, nil, nil)
	require.NoError(t, err)
	assert.Empty(t, raw)
	assert.Nil(t, lease)

	// Optional provider with nil resolver skips cleanly.
	raw, lease, err = resolveOAuthTokensJSON(ctx, nil, "test", []string{"slack"}, nil, map[string]bool{"slack": false})
	require.NoError(t, err)
	assert.Empty(t, raw)
	assert.Contains(t, lease, "slack")

	// Optional provider with unexpected error logs and skips cleanly.
	raw, _, err = resolveOAuthTokensJSON(
		ctx,
		&fakeOAuthResolver{errs: map[string]error{"slack": errors.New("upstream 503")}},
		"test",
		[]string{"slack"},
		nil,
		map[string]bool{"slack": false},
	)
	require.NoError(t, err)
	assert.Empty(t, raw)

	// Default required map marks all providers required when configured is nil.
	assert.Equal(t, map[string]bool{"google": true}, requiredMapForProviders([]string{"google"}, nil))
	assert.Nil(t, cloneScopesMap(nil))
	assert.False(t, hasOAuthHeaderPlaceholders(map[string]string{"X-Test": "plain"}))

	// expandOAuthHeaderValue caches per-request hits and surfaces resolver errors.
	resolver := &fakeOAuthResolver{
		tokens: map[string]oauth.Token{"google": {Provider: "google", AccessToken: "ya29.cached-header-tok-1234"}},
		errs:   map[string]error{"slack": oauth.ErrReauthRequired},
	}
	cache := map[string]string{}
	expanded, err := expandOAuthHeaderValue(ctx, resolver, "mcp", []string{"google"}, nil, cache, "{oauth:google}:{oauth:google}")
	require.NoError(t, err)
	assert.Equal(t, "ya29.cached-header-tok-1234:ya29.cached-header-tok-1234", expanded)
	assert.Len(t, resolver.calls, 1, "repeated placeholder in one request resolves once")

	_, err = expandOAuthHeaderValue(ctx, resolver, "mcp", []string{"slack", "google"}, nil, map[string]string{}, "{oauth:slack}:{oauth:google}")
	require.ErrorIs(t, err, oauth.ErrReauthRequired)

	// pluginCLIOAuthSpec defaults undeclared provider in synthetic unit configs to required.
	provs, _, reqs := pluginCLIOAuthSpec(&plugins.Plugin{}, plugins.CLICommand{OAuth: []string{"google"}})
	assert.Equal(t, []string{"google"}, provs)
	assert.Equal(t, map[string]bool{"google": true}, reqs)
}
