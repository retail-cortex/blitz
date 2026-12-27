// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func indexUnixClient(sockPath string) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	return &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", sockPath)
			},
		},
	}
}

func postIndexJSON(t *testing.T, client *http.Client, url, bearer string, payload any) (int, []byte) {
	t.Helper()
	raw, err := json.Marshal(payload)
	require.NoError(t, err)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, bytes.NewReader(raw))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}

// TestSeatbeltAllowUnixSockets verifies Seatbelt allows only explicitly listed
// per-lease Unix sockets when AllowNetwork is false and strictly rejects
// sockets inside ~/.blitz/run or matching guarded service sockets
// (Implements: PIDX-13).
func TestSeatbeltAllowUnixSockets(t *testing.T) {
	guardSockets(t, "/u/.blitz/run", "/srv/blitz.sock")

	leaseSock := "/tmp/bzi-test/index.sock"
	profile := seatbeltProfile(OSSandboxSpec{
		AllowNetwork: false,
		AllowUnixSockets: []string{
			leaseSock,
			"/u/.blitz/run/blitz.sock",
			"/srv/blitz.sock",
			"relative/not-allowed.sock",
		},
	})

	assert.Contains(t, profile, fmt.Sprintf("(allow network-outbound (remote unix-socket (literal %q)))", leaseSock))
	assert.NotContains(t, profile, "(allow network* (remote unix-socket))", "explicit socket allow-list must not emit blanket unix-socket allow")
	assert.NotContains(t, profile, "(allow network-outbound (remote unix-socket (literal \"/u/.blitz/run/blitz.sock\")))")
	assert.NotContains(t, profile, "(allow network-outbound (remote unix-socket (literal \"/srv/blitz.sock\")))")
	assert.NotContains(t, profile, "relative/not-allowed.sock")

	denyIdx := strings.Index(profile, "(deny network-outbound file-write*\n")
	require.Greater(t, denyIdx, 0, profile)
	assert.Greater(t, denyIdx, strings.LastIndex(profile, "(allow"), "denyServiceSockets must come last:\n%s", profile)
}

// TestBwrapAllowUnixSockets verifies Linux bubblewrap bind-mounts only
// explicitly listed existing per-lease Unix sockets without exposing
// ~/.blitz/run or guarded service sockets (Implements: PIDX-13).
func TestBwrapAllowUnixSockets(t *testing.T) {
	base := evalTempDir(t)
	run := filepath.Join(base, "run")
	require.NoError(t, os.MkdirAll(run, 0o700))
	inRun := filepath.Join(run, "blitz.sock")
	require.NoError(t, os.WriteFile(inRun, nil, 0o600))
	guarded := filepath.Join(base, "custom.sock")
	require.NoError(t, os.WriteFile(guarded, nil, 0o600))
	leaseSock := filepath.Join(base, "lease-index.sock")
	require.NoError(t, os.WriteFile(leaseSock, nil, 0o600))
	missingSock := filepath.Join(base, "missing.sock")

	guardSockets(t, run, inRun, guarded)
	args := bwrapArgs("bwrap", OSSandboxSpec{
		AllowNetwork:     false,
		AllowUnixSockets: []string{leaseSock, inRun, guarded, missingSock},
	}, nil, nil)
	joined := strings.Join(args, " ")

	assert.Contains(t, joined, "--bind "+leaseSock+" "+leaseSock)
	assert.Contains(t, joined, "--tmpfs "+run)
	assert.Contains(t, joined, "--unshare-net")
	assert.NotContains(t, joined, "--bind "+inRun)
	assert.NotContains(t, joined, "--bind "+guarded)
	assert.NotContains(t, joined, missingSock)
}

// TestPluginCLIIndexLeaseDeliveryAndRevocation verifies PluginCLI issues
// loopback HTTP leases for network=true commands and per-lease Unix sockets for
// network=false commands, enforces read-only vs read-write permissions, scrubs
// broker tokens from output, and revokes leases on exit (Implements: PIDX-12, PIDX-13).
func TestPluginCLIIndexLeaseDeliveryAndRevocation(t *testing.T) {
	wsDir := evalTempDir(t)
	ws, err := OpenWorkspace(WorkspaceOptions{Dir: wsDir})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	mgr := pluginindex.NewManager(pluginindex.Config{BaseDir: evalTempDir(t)})
	t.Cleanup(func() { _ = mgr.Close() })
	broker := pluginindex.NewBroker(mgr)
	t.Cleanup(func() { _ = broker.Close() })

	plug, hash := makeOAuthGoPlugin(t, `name = "notes-idx"
version = "1.0.0"

[index]
search = true
graph = true
reason = "Index notes"
`, `protocol = "blitz-plugin-cli/v1"
runtime = "go"
binary = "bin/tool-{os}-{arch}"

[[commands]]
name = "sync-online"
summary = "Sync and upsert over loopback HTTP"
network = true
index = ["read", "write"]

[[commands]]
name = "query-offline"
summary = "Read-only query over Unix socket"
network = false
index = ["read"]

[[commands]]
name = "plain"
summary = "No index permissions"
network = false
`)

	hooks, _ := decisionHooks(api.DecisionOnce)

	// 1. Online command (network = true): receives BLITZ_INDEX_URL, upserts doc, token scrubbed, revoked on exit.
	var capturedURL, capturedToken string
	onlineRunner := NewPluginCLI(PluginCLIConfig{
		Workspace:   ws,
		Hooks:       hooks,
		IndexBroker: broker,
		Redactor:    redact.New(),
		Box: captureScriptBox{fn: func(_ context.Context, req ScriptRequest) (ScriptResult, error) {
			env := envMap(req.Env)
			assert.Empty(t, req.AllowUnixSockets)
			assert.Empty(t, env[plugins.IndexSocketEnvVar])
			assert.Equal(t, "urn:blitz:plugins:notes-idx", env[plugins.IndexNamespaceEnvVar])
			capturedURL = env[plugins.IndexURLEnvVar]
			capturedToken = env[plugins.IndexBrokerTokenEnvVar]
			require.NotEmpty(t, capturedURL)
			require.NotEmpty(t, capturedToken)

			code, body := postIndexJSON(t, &http.Client{Timeout: 5 * time.Second}, capturedURL+"/v1/search/upsert", capturedToken,
				pluginindex.SearchUpsertRequest{
					Docs: []pluginindex.BrokerSearchDoc{{
						PushDoc: search.PushDoc{
							Source: "notes",
							Ref:    "n-1",
							Title:  "Nebula Plan",
							Text:   "Nebula launch checklist for offline search.",
						},
					}},
				})
			require.Equal(t, http.StatusOK, code, string(body))
			_, _ = io.WriteString(req.Stdout, "leaked="+capturedToken+"\n")
			return ScriptResult{ExitCode: 0}, nil
		}},
	})

	res, err := onlineRunner.Run(context.Background(), PluginCLIRequest{
		Plugin: plug, Hash: hash, Command: "sync-online",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.NotContains(t, res.Stdout, capturedToken, "broker token must be scrubbed from stdout")

	// Lease must be revoked immediately after Run returns.
	code, _ := postIndexJSON(t, &http.Client{Timeout: 5 * time.Second}, capturedURL+"/v1/search/query", capturedToken,
		pluginindex.SearchQueryRequest{Query: "Nebula"})
	assert.Equal(t, http.StatusUnauthorized, code)

	// 2. Offline read-only command (network = false): receives BLITZ_INDEX_SOCKET + AllowUnixSockets, query succeeds, write 403, socket cleaned up on exit.
	var capturedSock string
	offlineRunner := NewPluginCLI(PluginCLIConfig{
		Workspace:   ws,
		Hooks:       hooks,
		IndexBroker: broker,
		Redactor:    redact.New(),
		Box: captureScriptBox{fn: func(_ context.Context, req ScriptRequest) (ScriptResult, error) {
			env := envMap(req.Env)
			assert.Empty(t, env[plugins.IndexURLEnvVar])
			capturedSock = env[plugins.IndexSocketEnvVar]
			tok := env[plugins.IndexBrokerTokenEnvVar]
			require.NotEmpty(t, capturedSock)
			require.NotEmpty(t, tok)
			assert.Equal(t, []string{capturedSock}, req.AllowUnixSockets)
			assert.Equal(t, "urn:blitz:plugins:notes-idx", env[plugins.IndexNamespaceEnvVar])

			uClient := indexUnixClient(capturedSock)
			// Read succeeds.
			qCode, qBody := postIndexJSON(t, uClient, "http://localhost/v1/search/query", tok,
				pluginindex.SearchQueryRequest{Query: "Nebula"})
			require.Equal(t, http.StatusOK, qCode, string(qBody))
			var sqResp pluginindex.SearchQueryResponse
			require.NoError(t, json.Unmarshal(qBody, &sqResp))
			require.Len(t, sqResp.Hits, 1)
			assert.Equal(t, "n-1", sqResp.Hits[0].Ref)

			// Write rejected with 403 on read-only lease.
			wCode, _ := postIndexJSON(t, uClient, "http://localhost/v1/search/upsert", tok,
				pluginindex.SearchUpsertRequest{
					Docs: []pluginindex.BrokerSearchDoc{{PushDoc: search.PushDoc{Ref: "n-2", Text: "denied"}}},
				})
			assert.Equal(t, http.StatusForbidden, wCode)
			return ScriptResult{ExitCode: 0}, nil
		}},
	})

	res, err = offlineRunner.Run(context.Background(), PluginCLIRequest{
		Plugin: plug, Hash: hash, Command: "query-offline",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	_, statErr := os.Stat(capturedSock)
	assert.True(t, os.IsNotExist(statErr), "per-lease Unix socket must be removed immediately after exit")

	// 3. Command without index permissions receives no index env vars.
	plainRunner := NewPluginCLI(PluginCLIConfig{
		Workspace:   ws,
		Hooks:       hooks,
		IndexBroker: broker,
		Box: captureScriptBox{fn: func(_ context.Context, req ScriptRequest) (ScriptResult, error) {
			env := envMap(req.Env)
			assert.Empty(t, req.AllowUnixSockets)
			assert.Empty(t, env[plugins.IndexURLEnvVar])
			assert.Empty(t, env[plugins.IndexSocketEnvVar])
			assert.Empty(t, env[plugins.IndexBrokerTokenEnvVar])
			assert.Empty(t, env[plugins.IndexNamespaceEnvVar])
			return ScriptResult{ExitCode: 0}, nil
		}},
	})
	res, err = plainRunner.Run(context.Background(), PluginCLIRequest{
		Plugin: plug, Hash: hash, Command: "plain",
	})
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
}

// TestMCPAndHookIndexLeaseDelivery verifies stdio MCP servers and command hooks
// declaring index permissions receive scoped loopback leases and revoke them on
// teardown (Implements: PIDX-12, PIDX-13).
func TestMCPAndHookIndexLeaseDelivery(t *testing.T) {
	mgr := pluginindex.NewManager(pluginindex.Config{BaseDir: evalTempDir(t)})
	t.Cleanup(func() { _ = mgr.Close() })
	broker := pluginindex.NewBroker(mgr)
	t.Cleanup(func() { _ = broker.Close() })

	// 1. MCP stdioPluginEnv lease issuance and revocation.
	mcpMgr := &MCPManager{}
	mcpMgr.SetPluginIndexBroker(broker)
	prep := mcpMgr.stdioPluginEnv(config.MCPServerConfig{
		Name:        "mail-mcp",
		Command:     "/bin/true",
		Index:       []string{plugins.IndexAccessRead, plugins.IndexAccessWrite},
		IndexPlugin: "mail-idx",
		IndexSearch: true,
	})
	require.NotNil(t, prep)
	envSlice, revoke, err := prep(context.Background())
	require.NoError(t, err)
	require.NotNil(t, revoke)
	env := envMap(envSlice)
	assert.NotEmpty(t, env[plugins.IndexURLEnvVar])
	assert.NotEmpty(t, env[plugins.IndexBrokerTokenEnvVar])
	assert.Equal(t, "urn:blitz:plugins:mail-idx", env[plugins.IndexNamespaceEnvVar])

	code, _ := postIndexJSON(t, &http.Client{Timeout: 5 * time.Second}, env[plugins.IndexURLEnvVar]+"/v1/search/upsert", env[plugins.IndexBrokerTokenEnvVar],
		pluginindex.SearchUpsertRequest{
			Docs: []pluginindex.BrokerSearchDoc{{PushDoc: search.PushDoc{Source: "mcp", Ref: "m-1", Text: "mcp indexed doc"}}},
		})
	require.Equal(t, http.StatusOK, code)

	revoke()
	code, _ = postIndexJSON(t, &http.Client{Timeout: 5 * time.Second}, env[plugins.IndexURLEnvVar]+"/v1/search/query", env[plugins.IndexBrokerTokenEnvVar],
		pluginindex.SearchQueryRequest{Query: "mcp"})
	assert.Equal(t, http.StatusUnauthorized, code)

	// 2. ScriptHooks command hook receives lease env and revokes on exit.
	if runtime.GOOS == "windows" {
		return
	}
	hookCfg := config.HookConfig{
		Command:     `printf '%s|%s|%s' "$BLITZ_INDEX_URL" "$BLITZ_INDEX_NAMESPACE" "$BLITZ_INDEX_BROKER_TOKEN"`,
		Index:       []string{plugins.IndexAccessRead},
		IndexPlugin: "mail-idx",
		IndexSearch: true,
	}
	sh, err := NewScriptHooks(config.HooksConfig{
		PostTool: []config.HookConfig{hookCfg},
	}, nil, evalTempDir(t), nil)
	require.NoError(t, err)
	sh.SetPluginIndexBroker(broker)
	out, outcome, err := sh.command(context.Background(), hookCfg, []byte(`{}`))
	require.NoError(t, err)
	assert.Nil(t, outcome)
	parts := strings.Split(out, "|")
	require.Len(t, parts, 3)
	assert.True(t, strings.HasPrefix(parts[0], "http://127.0.0.1:"))
	assert.Equal(t, "urn:blitz:plugins:mail-idx", parts[1])
	assert.NotEmpty(t, parts[2])
	// Token already revoked after hook exit.
	code, _ = postIndexJSON(t, &http.Client{Timeout: 5 * time.Second}, parts[0]+"/v1/search/query", parts[2],
		pluginindex.SearchQueryRequest{Query: "mcp"})
	assert.Equal(t, http.StatusUnauthorized, code)
}

// TestPluginCLISandboxedIndexHTTPAndUnixSocket runs a real sandboxed Python
// micro-CLI inside the OS sandbox (Seatbelt on macOS / bwrap on Linux) to prove
// live upsert and query over BOTH loopback HTTP (network=true) and offline Unix
// domain socket (network=false) (Implements: PIDX-12, PIDX-13).
func TestPluginCLISandboxedIndexHTTPAndUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX OS sandbox test")
	}
	pyBin, err := SystemPython()
	if err != nil {
		t.Skipf("python unavailable: %v", err)
	}
	wsDir := evalTempDir(t)
	ws, err := OpenWorkspace(WorkspaceOptions{Dir: wsDir, BlockedPaths: config.DefaultBlockedPaths})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	box, _, err := NewScriptBox(ScriptBoxConfig{Mode: "os", Blocked: ws.Blocked()})
	if err != nil {
		t.Skipf("OS script sandbox unavailable: %v", err)
	}

	mgr := pluginindex.NewManager(pluginindex.Config{BaseDir: evalTempDir(t)})
	t.Cleanup(func() { _ = mgr.Close() })
	broker := pluginindex.NewBroker(mgr)
	t.Cleanup(func() { _ = broker.Close() })

	script := fmt.Sprintf(`#!%s
import http.client, json, os, socket, sys, urllib.parse

class UnixHTTPConnection(http.client.HTTPConnection):
    def __init__(self, sock_path):
        super().__init__("localhost")
        self.sock_path = sock_path
    def connect(self):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.connect(self.sock_path)
        self.sock = s

def request(method, path, payload=None):
    token = os.environ["BLITZ_INDEX_BROKER_TOKEN"]
    headers = {"Authorization": "Bearer " + token}
    body = None
    if payload is not None:
        headers["Content-Type"] = "application/json"
        body = json.dumps(payload).encode("utf-8")
    sock_path = os.environ.get("BLITZ_INDEX_SOCKET", "")
    if sock_path:
        conn = UnixHTTPConnection(sock_path)
    else:
        u = urllib.parse.urlparse(os.environ["BLITZ_INDEX_URL"])
        conn = http.client.HTTPConnection(u.hostname, u.port, timeout=10)
    conn.request(method, path, body=body, headers=headers)
    resp = conn.getresponse()
    data = resp.read().decode("utf-8")
    conn.close()
    if resp.status != 200:
        sys.stderr.write(f"HTTP {resp.status}: {data}\n")
        sys.exit(2)
    return json.loads(data)

cmd = sys.argv[1]
if cmd == "upsert-http":
    res = request("POST", "/v1/search/upsert", {
        "namespace": os.environ["BLITZ_INDEX_NAMESPACE"],
        "docs": [{"source": "mail", "ref": "m-http", "title": "HTTP Note", "text": "Quantum flux capacitor over loopback HTTP."}]
    })
    print(json.dumps(res))
elif cmd == "upsert-unix":
    res = request("POST", "/v1/search/upsert", {
        "namespace": os.environ["BLITZ_INDEX_NAMESPACE"],
        "docs": [{"source": "mail", "ref": "m-unix", "title": "Unix Note", "text": "Zephyr offline indexing over Unix domain socket."}]
    })
    print(json.dumps(res))
elif cmd == "query-unix":
    res = request("POST", "/v1/search/query", {
        "namespace": os.environ["BLITZ_INDEX_NAMESPACE"],
        "query": sys.argv[2],
        "limit": 5,
    })
    print(json.dumps(res))
`, pyBin)

	binRel := fmt.Sprintf("bin/tool-%s-%s", runtime.GOOS, runtime.GOARCH)
	dir := evalTempDir(t)
	filesToWrite := map[string]string{
		"plugin.toml": `name = "sandbox-idx"
version = "1.0.0"

[index]
search = true
reason = "Index messages inside sandbox"
`,
		"cli.toml": `protocol = "blitz-plugin-cli/v1"
runtime = "go"
binary = "bin/tool-{os}-{arch}"

[[commands]]
name = "upsert-http"
summary = "Upsert via loopback HTTP"
network = true
index = ["write"]

[[commands]]
name = "upsert-unix"
summary = "Upsert via offline Unix socket"
network = false
index = ["write"]

[[commands]]
name = "query-unix"
summary = "Query via offline Unix socket"
network = false
index = ["read"]
`,
		binRel: script,
	}
	for rel, content := range filesToWrite {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		mode := os.FileMode(0o644)
		if rel == binRel {
			mode = 0o755
		}
		require.NoError(t, os.WriteFile(full, []byte(content), mode))
	}
	plug, err := plugins.Read(dir)
	require.NoError(t, err)
	hash, err := plugins.Hash(dir)
	require.NoError(t, err)

	hooks, _ := decisionHooks(api.DecisionOnce)
	runner := NewPluginCLI(PluginCLIConfig{
		Workspace:   ws,
		Hooks:       hooks,
		Box:         box,
		IndexBroker: broker,
		Redactor:    redact.New(),
	})

	// 1. Sandboxed loopback HTTP upsert (network = true).
	res, err := runner.Run(context.Background(), PluginCLIRequest{
		Plugin: plug, Hash: hash, Command: "upsert-http",
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, "stderr=%s stdout=%s", res.Stderr, res.Stdout)
	assert.Contains(t, res.Stdout, `"upserted": 1`)

	// 2. Sandboxed offline Unix socket upsert (network = false).
	res, err = runner.Run(context.Background(), PluginCLIRequest{
		Plugin: plug, Hash: hash, Command: "upsert-unix",
	})
	require.NoError(t, err)
	require.Equal(t, 0, res.ExitCode, "stderr=%s stdout=%s", res.Stderr, res.Stdout)
	assert.Contains(t, res.Stdout, `"upserted": 1`)

	// 3. Sandboxed offline Unix socket query finds both indexed docs.
	for _, tc := range []struct {
		query   string
		wantRef string
	}{
		{"Quantum", "m-http"},
		{"Zephyr", "m-unix"},
	} {
		res, err = runner.Run(context.Background(), PluginCLIRequest{
			Plugin: plug, Hash: hash, Command: "query-unix", Args: []string{tc.query},
		})
		require.NoError(t, err)
		require.Equal(t, 0, res.ExitCode, "stderr=%s stdout=%s", res.Stderr, res.Stdout)
		var sqResp pluginindex.SearchQueryResponse
		require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &sqResp))
		require.Len(t, sqResp.Hits, 1)
		assert.Equal(t, tc.wantRef, sqResp.Hits[0].Ref)
	}
}
