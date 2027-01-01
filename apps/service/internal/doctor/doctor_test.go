// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wantCheck is a doctor line a case expects: its name, status and a part
// of its detail.
type wantCheck struct {
	name   string
	status checkStatus
	text   string
}

// doctorHome isolates a home whose settings are settings, with the
// variables doctor reads cleared, and returns it with a workspace.
func doctorHome(t *testing.T, settings string) (home, ws string) {
	t.Helper()
	home = isolate(t)
	for _, k := range []string{"GOOGLE_CLOUD_PROJECT", "GOOGLE_CLOUD_LOCATION", "GOOGLE_APPLICATION_CREDENTIALS", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_PROFILE",
		"OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "BLITZ_LOG_LEVEL", "BLITZ_TELEMETRY"} {
		t.Setenv(k, "")
	}
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(home, "no-gcloud"))
	t.Setenv("GCE_METADATA_HOST", "127.0.0.1:1") // no metadata server probe
	t.Setenv("ANTHROPIC_CONFIG_DIR", filepath.Join(home, "ant"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("BLITZ_SOCKET", filepath.Join(t.TempDir(), "none.sock"))
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	if settings != "" {
		require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte(settings), 0o600))
	}
	return home, t.TempDir()
}

// anyStatus matches a check of any status.
const anyStatus checkStatus = -1

// mcpTestServer is an MCP server over HTTP with the one tool.
func mcpTestServer(t *testing.T, tool string) string {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: tool, Description: "A tool"}, func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{}, nil, nil
	})
	ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil))
	t.Cleanup(ts.Close)
	t.Cleanup(func() {
		for ss := range srv.Sessions() {
			ss.Close()
		}
	})
	return ts.URL
}

// assertChecks finds each wanted check among checks.
func assertChecks(t *testing.T, checks []Check, want []wantCheck) {
	t.Helper()
	for _, w := range want {
		found := false
		for _, c := range checks {
			if c.name == w.name && (c.status == w.status || w.status == anyStatus) && strings.Contains(c.detail, w.text) {
				found = true
			}
		}
		assert.True(t, found, "no %q check with status %d and %q in:\n%s", w.name, w.status, w.text, describeChecks(checks))
	}
}

func describeChecks(checks []Check) string {
	var b strings.Builder
	Print(&b, checks)
	return b.String()
}

// searxng answers searches with two results, or fails with HTTP 500.
func searxng(t *testing.T, fail bool) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		io.WriteString(w, `{"results":[{"title":"Go","url":"https://go.dev","content":"x"},{"title":"Go2","url":"https://go.dev/doc","content":"y"}]}`)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// failingModel is an OpenAI-compatible server that refuses every request.
func failingModel(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"nope"}}`, http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/v1"
}

// doctor reports each setting it checks: credentials for every provider,
// the log, telemetry, models, the sandbox, permissions, web search, the
// browser, MCP servers, hooks, sessions, the audit log and memory.
func TestDoctorChecks(t *testing.T) {
	tests := []struct {
		name     string
		settings func(t *testing.T) string
		env      map[string]string
		online   bool
		want     []wantCheck
	}{
		{name: "anthropic without a key", settings: lit("[llm]\nprovider = \"anthropic\"\n"),
			want: []wantCheck{{"credentials", statusWarn, "no api_key"}}},
		{name: "anthropic with a token", settings: lit("[llm]\nprovider = \"anthropic\"\n"), env: map[string]string{"ANTHROPIC_AUTH_TOKEN": "tok"},
			want: []wantCheck{{"credentials", statusOK, "ANTHROPIC_AUTH_TOKEN is set"}}},
		{name: "bedrock", settings: lit("[llm]\nprovider = \"bedrock\"\n[llm.bedrock]\nregion = \"us-east-1\"\n"),
			want: []wantCheck{{"credentials", statusOK, `AWS's credential chain, region "us-east-1"`}}},
		{name: "azure", settings: lit("[llm]\nprovider = \"azure\"\n[llm.azure]\nresource = \"res\"\n"),
			want: []wantCheck{{"credentials", statusOK, `Azure resource "res", auth "api_key"`}}},
		{name: "api with a token script", settings: lit("[llm]\nprovider = \"api\"\n[llm.api]\nbase_url = \"https://gateway.example.com\"\nmodel = \"gpt-5\"\ntoken_script = \"echo t\"\n[llm.api.headers]\nX-Tenant = \"secret-tenant\"\nX-Api-Key = \"{{TOKEN_SCRIPT}}\"\n"),
			want: []wantCheck{{"credentials", statusOK, "API at https://gateway.example.com, headers X-Api-Key, X-Tenant; gpt-5 speaks responses at /responses; models listed at /models; the token from a shell token_script (use --online to confirm)"}}},
		{name: "api that can't build", settings: lit("[llm]\nprovider = \"api\"\n[llm.api]\nbase_url = \"https://gateway.example.com\"\n"),
			want: []wantCheck{{"credentials", statusFail, "[llm.api] needs at least one header"}}},
		{name: "claude on vertex", settings: lit("[llm]\nprovider = \"vertex-anthropic\"\n"),
			want: []wantCheck{{"credentials", statusFail, "Claude on Vertex AI, Google Cloud ADC needs a project"}}},
		{name: "antigravity with socket", settings: func(t *testing.T) string {
			binDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(binDir, "antigravity"), []byte("#!/bin/sh\n"), 0o755))
			t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
			return "[llm]\nprovider = \"antigravity\"\n[llm.antigravity]\ntransport = \"socket\"\nsocket_path = \"/tmp/test.sock\"\n"
		}, want: []wantCheck{{"credentials", statusOK, "Google Antigravity via ACP socket (/tmp/test.sock)"}}},
		{name: "antigravity agy binary", settings: func(t *testing.T) string {
			binDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(binDir, "agy"), []byte("#!/bin/sh\n"), 0o755))
			t.Setenv("PATH", binDir)
			return "[llm]\nprovider = \"antigravity\"\n"
		}, want: []wantCheck{{"credentials", statusOK, "Google Antigravity via ACP ("}}},
		{name: "antigravity ignores GUI launcher fallback", settings: func(t *testing.T) string {
			binDir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(binDir, "antigravity"), []byte("#!/bin/sh\n"), 0o755))
			t.Setenv("PATH", binDir)
			return "[llm]\nprovider = \"antigravity\"\n"
		}, want: []wantCheck{{"credentials", statusWarn, "not found on PATH"}}},
		{name: "antigravity missing binary", settings: func(t *testing.T) string {
			t.Setenv("PATH", t.TempDir())
			return "[llm]\nprovider = \"antigravity\"\n"
		}, want: []wantCheck{{"credentials", statusWarn, "not found on PATH"}}},
		{name: "key command", settings: lit("[llm]\nprovider = \"openai\"\n[llm.openai]\napi_key_command = \"echo k\"\n"),
			want: []wantCheck{{"credentials", statusOK, "api_key_command"}}},
		{name: "no key", settings: lit("[llm]\nprovider = \"openai\"\n"),
			want: []wantCheck{{"credentials", statusFail, `no API key for provider "openai"`}}},
		{name: "a key", settings: lit("[llm]\nprovider = \"openai\"\n[llm.openai]\napi_key = \"sk-test-1234567890wxyz\"\n"),
			want: []wantCheck{{"credentials", statusOK, "API key for openai: sk-…wxyz"}}},
		{name: "log level unknown", settings: lit("[log]\nlevel = \"loud\"\n"),
			want: []wantCheck{{"log", statusWarn, "loud"}}},
		{name: "log off", settings: lit("[log]\nlevel = \"off\"\n"),
			want: []wantCheck{{"log", statusOK, "off"}}},
		{name: "log on", settings: lit("[log]\nlevel = \"debug\"\n"),
			want: []wantCheck{{"log", statusOK, "debug level to"}}},
		{name: "telemetry without endpoint", settings: lit("[telemetry]\nenabled = true\n"),
			want: []wantCheck{{"telemetry", statusWarn, "no endpoint set"}}},
		{name: "telemetry with content", settings: lit("[telemetry]\nenabled = true\nendpoint = \"http://127.0.0.1:4318\"\ncapture_content = true\n"),
			want: []wantCheck{{"telemetry", statusOK, "OTLP/HTTP to http://127.0.0.1:4318; including prompts"}}},
		{name: "telemetry from the environment", settings: lit("[telemetry]\nenabled = true\n"), env: map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:4318"},
			want: []wantCheck{{"telemetry", statusOK, "OTEL_EXPORTER_OTLP_* endpoint; names, timings"}}},
		{name: "fallback and pin that don't build", settings: lit("[llm]\nfallback_models = [\"nowhere/x\"]\n[agent_models]\nqa = \"nowhere/y\"\n"),
			want: []wantCheck{{"fallback 1", statusWarn, "nowhere/x: "}, {"pin qa", statusWarn, "nowhere/y: "}}},
		{name: "online model", online: true, settings: func(t *testing.T) string {
			home := os.Getenv("HOME")
			fakeModel(t, home)
			data, err := os.ReadFile(filepath.Join(home, ".blitz", ".env.toml"))
			require.NoError(t, err)
			return string(data)
		}, want: []wantCheck{{"model", statusOK, "initialised"}, {"model request", statusOK, "model responded"}, {"credentials", statusOK, "ollama needs no API key"}}},
		{name: "online model refusing", online: true, settings: func(t *testing.T) string {
			return fmt.Sprintf("[llm]\nprovider = \"ollama\"\n[llm.openai]\nbase_url = %q\nmodel = \"fake\"\n", failingModel(t))
		}, want: []wantCheck{{"model request", statusFail, ""}}},
		{name: "bad permission rule", settings: lit("[permissions]\nallow = [\"nonsense(\"]\n"),
			want: []wantCheck{{"sandbox", statusFail, "[permissions]"}}},
		{name: "auto approve", settings: lit("[blitz]\nauto_approve = true\n"),
			want: []wantCheck{{"permissions", anyStatus, "bypass"}}}, // OK with the OS sandbox, else a warning
		{name: "rules", settings: lit("[permissions]\nallow = [\"shell(ls)\"]\ndeny = [\"shell(rm)\", \"web(*.internal)\"]\n"),
			want: []wantCheck{{"permission rules", statusOK, "2 deny, "}}},
		{name: "unknown search provider", settings: lit("[web]\nsearch_provider = \"nope\"\n"),
			want: []wantCheck{{"sandbox", statusFail, "unknown web.search_provider"}}},
		{name: "search offline", settings: func(t *testing.T) string {
			return fmt.Sprintf("[web]\nsearch_provider = \"searxng\"\nsearch_url = %q\n", searxng(t, false))
		}, want: []wantCheck{{"web search", statusOK, "searxng (use --online"}}},
		{name: "search online", online: true, settings: func(t *testing.T) string {
			return fmt.Sprintf("[web]\nsearch_provider = \"searxng\"\nsearch_url = %q\nallow_private = true\n", searxng(t, false))
		}, want: []wantCheck{{"web search", statusOK, "searxng: 2 results"}}},
		{name: "search online failing", online: true, settings: func(t *testing.T) string {
			return fmt.Sprintf("[web]\nsearch_provider = \"searxng\"\nsearch_url = %q\nallow_private = true\n", searxng(t, true))
		}, want: []wantCheck{{"web search", statusFail, "searxng: "}}},
		{name: "browser missing", settings: lit("[web]\nenabled = true\n[browser]\nenabled = true\npath = \"/no/such/chrome\"\n"),
			want: []wantCheck{{"browser", statusWarn, "the browser tool can't run"}}},
		{name: "mcp servers", settings: lit("[[mcp.servers]]\nname = \"gone\"\ncommand = \"no-such-mcp-server\"\n\n[[mcp.servers]]\nname = \"web\"\nurl = \"http://127.0.0.1:1/mcp\"\n\n[[mcp.servers]]\nname = \"off\"\nurl = \"http://127.0.0.1:1/mcp\"\ndisabled = true\n"),
			want: []wantCheck{{"mcp gone", statusFail, `command "no-such-mcp-server" not found`}, {"mcp web", statusOK, "configured (use --online to connect)"}, {"mcp off", statusOK, "disabled"}}},
		// Online, a server that can't be reached fails, and a server for
		// another agent is connected to too.
		{name: "mcp online", online: true, settings: func(t *testing.T) string {
			return fmt.Sprintf("[[mcp.servers]]\nname = \"dead\"\nurl = \"http://127.0.0.1:1/mcp\"\n\n[[mcp.servers]]\nname = \"live\"\nurl = %q\n\n[[mcp.servers]]\nname = \"qa-only\"\nurl = %q\nagents = [\"qa\"]\n\n[[mcp.servers]]\nname = \"off\"\nurl = \"http://127.0.0.1:1/mcp\"\ndisabled = true\n", mcpTestServer(t, "echo"), mcpTestServer(t, "qa_echo"))
		}, want: []wantCheck{{"mcp dead", statusFail, "unavailable"}, {"mcp live", statusOK, "1 tools"}, {"mcp qa-only", statusOK, "1 tools"}, {"mcp off", statusOK, "disabled"}}},
		{name: "hooks", settings: lit("[[hooks.stop]]\ncommand = \"no-such-hook-tool --flag\"\n\n[[hooks.stop]]\ncommand = \"true\"\n"),
			want: []wantCheck{{"hook", statusWarn, "no-such-hook-tool not found"}, {"hook", statusOK, "true"}}},
		{name: "open sessions folder, no audit", settings: func(t *testing.T) string {
			dir := filepath.Join(t.TempDir(), "sessions")
			require.NoError(t, os.MkdirAll(dir, 0o755))
			require.NoError(t, os.Chmod(dir, 0o755))
			return fmt.Sprintf("[session]\nstorage_dir = %q\n[audit]\nenabled = false\n", dir)
		}, want: []wantCheck{{"sessions", statusWarn, "accessible by others"}, {"audit log", statusWarn, "disabled"}}},
		{name: "no skills", settings: lit("[skills]\nenabled = false\n"),
			want: []wantCheck{{"config parse", statusOK, ""}}},
		{name: "script sandbox os", settings: lit("[skills.policy]\nsandbox = \"os\"\n"),
			want: []wantCheck{{"skills", statusOK, "loaded"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, ws := doctorHome(t, "")
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			if tt.settings != nil {
				settings := tt.settings(t)
				require.NoError(t, os.WriteFile(filepath.Join(os.Getenv("HOME"), ".blitz", ".env.toml"), []byte(settings), 0o600))
			}
			checks := Run(context.Background(), Options{Dir: ws, Online: tt.online})
			assertChecks(t, checks, tt.want)
		})
	}
}

func lit(s string) func(*testing.T) string { return func(*testing.T) string { return s } }

// The settings file's own problems: readable by others, or not parsing
// (which ends the checks).
func TestDoctorSettingsFile(t *testing.T) {
	home, ws := doctorHome(t, "[blitz]\n")
	path := filepath.Join(home, ".blitz", ".env.toml")
	require.NoError(t, os.Chmod(path, 0o644))
	assertChecks(t, Run(context.Background(), Options{Dir: ws, Online: false}), []wantCheck{{"config file", statusWarn, "readable by others"}})

	// A setting Blitz doesn't know is said, not dropped (CFG-48).
	require.NoError(t, os.WriteFile(path, []byte("[permissions]\ndenny = [\"shell(rm*)\"]\n"), 0o600))
	assertChecks(t, Run(context.Background(), Options{Dir: ws, Online: false}), []wantCheck{{"settings", statusWarn, "unknown setting permissions.denny"}})

	require.NoError(t, os.WriteFile(path, []byte("[llm\n"), 0o600))
	checks := Run(context.Background(), Options{Dir: ws, Online: false})
	assertChecks(t, checks, []wantCheck{{"config parse", statusFail, ""}})
	assert.Len(t, checks, 2, "nothing is checked past settings that don't parse")
}

// Without bash on PATH, doctor fails; without git, it warns.
func TestDoctorNeedsBash(t *testing.T) {
	_, ws := doctorHome(t, "")
	t.Setenv("PATH", t.TempDir())
	assertChecks(t, Run(context.Background(), Options{Dir: ws, Online: false}), []wantCheck{
		{"bash", statusFail, "not found on PATH"}, {"git", statusWarn, "not found on PATH"},
	})
}

// Installed plugins: enabled, disabled, and changed since installed.
func TestDoctorPlugins(t *testing.T) {
	_, ws := doctorHome(t, "")
	src := pluginDir(t)
	store := plugins.Default()
	st, err := plugins.Fetch(context.Background(), src)
	require.NoError(t, err)
	_, err = store.Install(st)
	require.NoError(t, err)
	assertChecks(t, Run(context.Background(), Options{Dir: ws, Online: false}), []wantCheck{{"plugin kit", statusOK, "1.0.0"}})
	require.NoError(t, store.SetEnabled("kit", false))
	assertChecks(t, Run(context.Background(), Options{Dir: ws, Online: false}), []wantCheck{{"plugin kit", statusOK, "1.0.0, disabled"}})
	home := os.Getenv("HOME")
	var changed bool
	filepath.WalkDir(filepath.Join(home, ".blitz"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !changed && d.Name() == "hi.md" {
			changed = os.WriteFile(p, []byte("changed"), 0o644) == nil
		}
		return nil
	})
	require.True(t, changed, "the installed plugin's command wasn't found")
	assertChecks(t, Run(context.Background(), Options{Dir: ws, Online: false}), []wantCheck{{"plugin kit", statusWarn, "its files changed"}})
}

// The workspace's memory files and rules, and its project settings as
// they wait for trust, are trusted or declined.
func TestDoctorWorkspace(t *testing.T) {
	doctorHome(t, "")
	ws := projectDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(ws, "BLITZ.md"), []byte("Use tabs."), 0o644))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".blitz", "rules"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".blitz", "rules", "go.md"), []byte("---\npaths: [\"**/*.go\"]\n---\nGo rules"), 0o644))
	// A project may not set credentials, nor what isn't a setting.
	settings := filepath.Join(ws, ".blitz", "settings.toml")
	data, err := os.ReadFile(settings)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(settings, append(data, "\n[llm.openai]\napi_key = \"sk-x\"\n[nonsense]\nkey = 1\n"...), 0o644))
	o := Options{Dir: ws}
	assertChecks(t, Run(context.Background(), o), []wantCheck{
		{"project memory", statusOK, "BLITZ.md (+1 path-scoped rules)"},
		{"project settings", statusWarn, "new, not loaded"},
		{"project setting", statusWarn, "llm.openai.api_key ignored"},
		{"project setting", statusWarn, "nonsense.key ignored"},
	})

	cfg := mustConfig(t, ws)
	p, err := engine.ReviewProject(cfg)
	require.NoError(t, err)
	require.NoError(t, engine.TrustProject(cfg, p.Hash, false))
	assertChecks(t, Run(context.Background(), o), []wantCheck{{"project settings", statusOK, "declined"}})
	require.NoError(t, engine.TrustProject(cfg, p.Hash, true))
	assertChecks(t, Run(context.Background(), o), []wantCheck{{"project settings", statusOK, "trusted"}})
}

// isolate gives a test a home of its own, no model keys, and a temporary
// working directory, and returns the home.
func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", filepath.Join(home, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(home, "AppData", "Local"))
	t.Setenv("MODENV_PREFIX", "")
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "LLM_PROVIDER"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	return home
}

// projectDir is a workspace with project settings waiting for trust.
func projectDir(t *testing.T) string {
	t.Helper()
	ws := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".blitz"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".blitz", "settings.toml"), []byte("[permissions]\ndeny = [\"web(*)\"]\n\n[[hooks.stop]]\ncommand = \"true\"\n"), 0o644))
	return ws
}

// mustConfig is the workspace's configuration, as Run loads it.
func mustConfig(t *testing.T, ws string) *config.Config {
	t.Helper()
	cfg, err := Options{Dir: ws}.load()
	require.NoError(t, err)
	return cfg
}

// fakeModel points home's settings at an OpenAI-compatible server that
// answers "done".
func fakeModel(t *testing.T, home string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_1","model":"fake","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":1,"input_tokens_details":{"cached_tokens":0},"output_tokens":1,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":2}}`)
	}))
	t.Cleanup(srv.Close)
	dir := filepath.Join(home, ".blitz")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	settings := fmt.Sprintf("[llm]\nprovider = \"ollama\"\n\n[llm.openai]\nbase_url = %q\nmodel = \"fake\"\n", srv.URL+"/v1")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte(settings), 0o600))
}

// pluginDir is a plugin's source folder: a command and a hook.
func pluginDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "kit")
	for p, c := range map[string]string{
		"plugin.toml":    "name = \"kit\"\nversion = \"1.0.0\"\ndescription = \"A kit\"\n",
		"commands/hi.md": "---\ndescription: Say hi\n---\nSay hi.\n",
		"hooks.toml":     "[[stop]]\ncommand = \"true\"\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, p), []byte(c), 0o644))
	}
	return dir
}

// Options load the workspace's settings with the CLI's overrides.
func TestOptionsLoad(t *testing.T) {
	isolate(t)
	ws, extra := t.TempDir(), t.TempDir()
	cfg, err := Options{Dir: ws, Model: "m", Agent: "a", Agency: "HIGH", PluginDirs: []string{"/p"}, AddDirs: []string{extra}}.load()
	require.NoError(t, err)
	assert.Equal(t, "m", cfg.Blitz.DefaultModel)
	assert.Equal(t, "a", cfg.Blitz.DefaultAgent)
	assert.Equal(t, "high", cfg.Blitz.AgencyLevel)
	assert.Contains(t, cfg.Plugins.Dirs, "/p")
	assert.Contains(t, cfg.Sandbox.AllowedPaths, extra)
	_, err = Options{Dir: filepath.Join(ws, "missing")}.load()
	assert.Error(t, err)
}

func TestDoctorPricingCheck(t *testing.T) {
	home := isolate(t)
	os.MkdirAll(filepath.Join(home, ".blitz"), 0o700)
	os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte("[blitz]\ndefault_model = \"mystery-model-1\"\n"), 0o600)
	checks := Run(context.Background(), Options{Online: false})
	found := false
	for _, c := range checks {
		t.Run(c.name, func(t *testing.T) {
			if c.name == "pricing" {
				found = true
				assert.Equal(t, statusWarn, c.status, "pricing check %+v", c)
				assert.Contains(t, c.detail, "mystery-model-1", "pricing check %+v", c)
			}
		})
	}
	assert.True(t, found, "doctor has no pricing check")
}

// doctor checks the sign-in the provider uses: a project and ADC for
// Gemini on Vertex AI, an ant profile for Claude with OAuth.
func TestDoctorSignInCheck(t *testing.T) {
	for _, tc := range []struct {
		name     string
		settings string
		setup    func(t *testing.T, home string)
		status   checkStatus
		detail   string
	}{
		{name: "ADC without a project", settings: "[llm]\nprovider = \"gemini\"\n[llm.gemini]\nauth = \"adc\"\n",
			status: statusFail, detail: "needs a project"},
		{name: "ADC without credentials", settings: "[llm]\nprovider = \"gemini\"\n[llm.gemini]\nauth = \"adc\"\nproject_id = \"p\"\n",
			status: statusWarn, detail: "gcloud auth application-default login"},
		{name: "ADC from gcloud's login", settings: "[llm]\nprovider = \"gemini\"\n[llm.gemini]\nauth = \"adc\"\nproject_id = \"p\"\n",
			setup: func(t *testing.T, home string) {
				dir := filepath.Join(home, "gcloud")
				t.Setenv("CLOUDSDK_CONFIG", dir)
				require.NoError(t, os.MkdirAll(dir, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(dir, "application_default_credentials.json"), []byte("{}"), 0o600))
			},
			status: statusOK, detail: "project p, location global: gcloud's application-default login"},
		{name: "Claude on Vertex AI", settings: "[llm]\nprovider = \"anthropic\"\n[llm.anthropic]\nauth = \"adc\"\nproject_id = \"claude-p\"\nlocation = \"us-east5\"\n",
			setup: func(t *testing.T, home string) {
				t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(home, "key.json"))
			},
			status: statusOK, detail: "Claude on Vertex AI, Google Cloud ADC, project claude-p, location us-east5: GOOGLE_APPLICATION_CREDENTIALS"},
		{name: "OAuth without a profile", settings: "[llm]\nprovider = \"anthropic\"\n[llm.anthropic]\nauth = \"oauth\"\nprofile = \"work\"\n",
			status: statusFail, detail: "no `ant auth login` profile \"work\""},
		{name: "OAuth with ant's profile", settings: "[llm]\nprovider = \"anthropic\"\n[llm.anthropic]\nauth = \"oauth\"\n",
			setup: func(t *testing.T, home string) {
				require.NoError(t, os.MkdirAll(filepath.Join(home, "ant", "credentials"), 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(home, "ant", "credentials", "default.json"), []byte("{}"), 0o600))
			},
			status: statusOK, detail: "profile \"default\""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := isolate(t)
			t.Setenv("GOOGLE_CLOUD_PROJECT", "")
			t.Setenv("GOOGLE_CLOUD_LOCATION", "")
			t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", "")
			t.Setenv("CLOUDSDK_CONFIG", filepath.Join(home, "no-gcloud"))
			// Building the model looks for ADC; not finding a file, Google's
			// libraries would probe for a metadata server (and outlive the
			// test). Naming one skips the probe; nothing asks it for a token.
			t.Setenv("GCE_METADATA_HOST", "127.0.0.1:1")
			t.Setenv("ANTHROPIC_CONFIG_DIR", filepath.Join(home, "ant"))
			t.Setenv("ANTHROPIC_PROFILE", "")
			if tc.setup != nil {
				tc.setup(t, home)
			}
			require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte(tc.settings), 0o600))
			var got *Check
			for _, c := range Run(context.Background(), Options{Online: false}) {
				if c.name == "credentials" {
					got = &c
				}
			}
			require.NotNil(t, got, "doctor has no credentials check")
			assert.Equal(t, tc.status, got.status, "%+v", got)
			assert.Contains(t, got.detail, tc.detail)
			if got.status == statusOK {
				assert.Contains(t, got.detail, "(use --online to confirm)", "offline, found credentials aren't tried")
			}
		})
	}
}

// With --online the model request tries the credentials, so the
// credentials line doesn't suggest --online.
func TestCheckADCOnline(t *testing.T) {
	home := isolate(t)
	t.Setenv("GOOGLE_CLOUD_LOCATION", "")
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(home, "key.json"))
	for _, tc := range []struct{ confirm, want string }{
		{"", "Google Cloud ADC, project p, location global: GOOGLE_APPLICATION_CREDENTIALS"},
		{" (use --online to confirm)", "Google Cloud ADC, project p, location global: GOOGLE_APPLICATION_CREDENTIALS (use --online to confirm)"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			st, detail := checkADC("gemini", "p", "", tc.confirm)
			assert.Equal(t, statusOK, st)
			assert.Equal(t, tc.want, detail)
		})
	}
}

func TestDoctorSkillsCheck(t *testing.T) {
	home := isolate(t)
	cp := filepath.Join(home, ".blitz")
	for name, doc := range map[string]string{
		"ok":     "---\nname: ok-skill\nscripts:\n  - name: run\n    language: python\n    inline_code: \"print(1)\"\n---\n",
		"net":    "---\nname: net-skill\nexecution_hints: {custom_hints: {network: \"true\"}}\nscripts:\n  - name: run\n    language: python\n    inline_code: \"print(1)\"\n---\n",
		"broken": "---\nname: broken\nexecution_hints: {hitl_tier: TIER_9}\n---\n",
		"plain":  "---\nname: plain\n---\nJust instructions.\n",
	} {
		os.MkdirAll(filepath.Join(cp, "skills", name), 0o700)
		os.WriteFile(filepath.Join(cp, "skills", name, "SKILL.md"), []byte(doc), 0o600)
	}
	os.WriteFile(filepath.Join(cp, ".env.toml"), []byte("[skills.policy]\nsandbox = \"docker\"\n"), 0o600)
	byName := map[string][]Check{}
	for _, c := range Run(context.Background(), Options{Online: false}) {
		byName[c.name] = append(byName[c.name], c)
	}
	has := func(name string, st checkStatus, text string) {
		t.Helper()
		for _, c := range byName[name] {
			if c.status == st && strings.Contains(c.detail, text) {
				return
			}
		}
		t.Errorf("no %q check with %q: %+v", name, text, byName[name])
	}
	builtins, err := skills.Builtins()
	require.NoError(t, err)
	builtinWithScripts := 0
	for _, s := range builtins {
		if len(s.Scripts) > 0 {
			builtinWithScripts++
		}
	}
	has("skills policy", statusWarn, `sandbox = "docker"`)
	has("skills", statusWarn, "TIER_9")
	has("skill net-skill", statusWarn, "needs the network")
	has("skills", statusOK, fmt.Sprintf("%d with scripts, 1 blocked", builtinWithScripts+2))
	assert.Len(t, byName["skill ok-skill"], 0, "ok-skill reported: %+v", byName["skill ok-skill"])
}

// The small pieces: a short secret is all masked, the ping's context is
// a standalone one, a nil context is fine, and a file isn't a workspace.
func TestDoctorPieces(t *testing.T) {
	assert.Equal(t, "*****", maskSecret("abcde"))
	assert.Equal(t, "sk-…6789", maskSecret("sk-abcdef6789"))
	var c standaloneContext
	assert.Nil(t, c.UserContent())
	assert.Equal(t, "doctor", c.InvocationID())
	assert.Equal(t, "doctor", c.AgentName())
	assert.Nil(t, c.ReadonlyState())
	assert.Equal(t, "user", c.UserID())
	assert.Equal(t, "blitz", c.AppName())
	assert.Equal(t, "doctor", c.SessionID())
	assert.Empty(t, c.Branch())

	_, ws := doctorHome(t, "")
	assert.NotEmpty(t, Run(context.Background(), Options{Dir: ws}))
	file := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err := Options{Dir: file}.load()
	assert.ErrorContains(t, err, "not a directory")

	var b strings.Builder
	failed := Print(&b, []Check{{"a", statusOK, "fine"}, {"b", statusFail, "broken"}, {"c", statusWarn, "hm"}})
	assert.Equal(t, 1, failed)
	assert.Contains(t, b.String(), "broken")
}

// Which key and key command a provider uses; auto_approve as bypass.
func TestDoctorKeysAndAutoApprove(t *testing.T) {
	for _, p := range []string{"openai", "anthropic", "gemini", "", "ollama"} {
		cfg := &config.Config{}
		cfg.LLM.Provider = p
		cfg.LLM.OpenAI.APIKeyCommand, cfg.LLM.Anthropic.APIKeyCommand, cfg.LLM.Gemini.APIKeyCommand = "op-o", "op-a", "op-g"
		cfg.LLM.OpenAI.APIKey, cfg.LLM.Anthropic.APIKey, cfg.LLM.Gemini.APIKey = "k-o", "k-a", "k-g"
		want := map[string][2]string{"openai": {"op-o", "k-o"}, "anthropic": {"op-a", "k-a"}, "gemini": {"op-g", "k-g"}, "": {"op-g", "k-g"}, "ollama": {"", "k-o"}}[p]
		assert.Equal(t, want[0], keyCommandFor(cfg), p)
		assert.Equal(t, want[1], apiKeyFor(cfg), p)
	}

	_, ws := doctorHome(t, "[blitz]\nauto_approve = true\n")
	assertChecks(t, Run(context.Background(), Options{Dir: ws}), []wantCheck{{"permissions", anyStatus, "bypass"}})
	_, ws = doctorHome(t, "[[hooks.stop]]\nargs = [\"definitely-not-a-command-x\", \"-v\"]\n")
	assertChecks(t, Run(context.Background(), Options{Dir: ws}), []wantCheck{{"hook", anyStatus, "definitely-not-a-command-x"}})
}

// A plugin index that doesn't parse fails the plugins check; project
// settings that don't parse are warned about.
func TestDoctorBrokenPluginsAndProject(t *testing.T) {
	home, ws := doctorHome(t, "")
	dir := filepath.Join(home, ".blitz", "plugins")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "installed.toml"), []byte("not = [toml"), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(ws, ".blitz"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".blitz", "settings.toml"), []byte("[permissions\n"), 0o644))
	assertChecks(t, Run(context.Background(), Options{Dir: ws}), []wantCheck{
		{"plugins", statusFail, "installed.toml"},
		{"project settings", statusWarn, ""},
	})
}

// The api provider's check names its headers, never their values (a value
// can be a credential), and says when there's no token script.
func TestCheckAPI(t *testing.T) {
	c := config.APIConfig{BaseURL: "https://gateway.example.com", Headers: map[string]string{"X-Api-Key": "static-secret"}}
	st, detail := checkAPI(c, "")
	assert.Equal(t, statusOK, st)
	assert.Equal(t, "API at https://gateway.example.com, headers X-Api-Key; models listed at /models", detail)
	assert.NotContains(t, detail, "static-secret")

	// Another server's list names its own headers, or that it has none
	// (the gateway's aren't sent to it, MDL-115).
	c.ModelsPath = "https://catalog.example.com/models"
	_, detail = checkAPI(c, "")
	assert.Contains(t, detail, "models listed at https://catalog.example.com/models with no headers")
	c.ModelsHeaders = map[string]string{"X-Catalog": "catalog-secret"}
	_, detail = checkAPI(c, "")
	assert.Contains(t, detail, "models listed at https://catalog.example.com/models with headers X-Catalog")
	assert.NotContains(t, detail, "catalog-secret")
	c.ModelsHeaders, c.ModelsPath = nil, ""

	c.Model, c.ModelsPath = "gemini-3-pro", config.NoModelsList
	c.APIs = map[string]string{"*": config.GatewayVertex}
	c.Paths = map[string]string{config.GatewayVertex: "/v1/projects/p/locations/global/publishers/google/models/{model}:{method}"}
	_, detail = checkAPI(c, "")
	assert.Equal(t, "API at https://gateway.example.com, headers X-Api-Key; gemini-3-pro speaks vertex at /v1/projects/p/locations/global/publishers/google/models/{model}:{method}", detail)
}

// Ollama's address is shown as the model's factory resolves it: its own
// base_url first.
func TestOllamaURL(t *testing.T) {
	for _, tc := range []struct {
		name           string
		ollama, openai string
		want           string
	}{
		{"its own", "http://gpu-box:11434/v1", "https://api.openai.com/v1", "http://gpu-box:11434/v1"},
		{"its own over [llm.openai]'s", "http://gpu-box:11434/v1", "http://other:8080/v1", "http://gpu-box:11434/v1"},
		{"[llm.openai]'s, not OpenAI's", "", "http://other:8080/v1", "http://other:8080/v1"},
		{"OpenAI's default: this machine", "", "https://api.openai.com/v1", "http://localhost:11434/v1"},
		{"none", "", "", "http://localhost:11434/v1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var llm config.LLMConfig
			llm.Ollama.BaseURL, llm.OpenAI.BaseURL = tc.ollama, tc.openai
			assert.Equal(t, tc.want, ollamaURL(llm))
		})
	}
}

// A guardrail file with a problem shows in the report, as Studio shows
// it; good ones say nothing.
func TestDoctorGuardrails(t *testing.T) {
	doctorHome(t, "")
	ws := projectDir(t)
	dir := filepath.Join(ws, ".agents", "guardrails")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.md"), []byte("---\nstage: [nonsense\n---\nCheck it."), 0o644))
	checks := Run(context.Background(), Options{Dir: ws})
	var got []string
	for _, c := range checks {
		if c.name == "guardrails" {
			got = append(got, c.detail)
			assert.Equal(t, statusWarn, c.status)
		}
	}
	require.Len(t, got, 1)
	assert.Contains(t, got[0], filepath.Join(dir, "broken.md"))
	assert.Contains(t, got[0], "front matter")
}

func TestDoctorEnterpriseProviderWithoutURL(t *testing.T) {
	_, ws := doctorHome(t, "[llm]\nprovider = \"enterprise\"\n")
	checks := Run(context.Background(), Options{Dir: ws})
	assertChecks(t, checks, []wantCheck{
		{"organization", statusFail, "no organization URL set"},
	})
	for _, c := range checks {
		assert.NotContains(t, c.detail, "no API key for provider")
	}
}

// TestDoctorToolchainChecks verifies workspace-detected language servers and
// runtimes are reported with sandbox/system source, version, and install hints
// (Implements: ENV-08).
func TestDoctorToolchainChecks(t *testing.T) {
	home, ws := doctorHome(t, "")
	sysBin := t.TempDir()
	t.Setenv("PATH", sysBin)

	// Workspace with Go (sandbox), Node (system matching pin), pnpm (mismatch),
	// and Python (missing).
	require.NoError(t, os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/test\n\ngo 1.24.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name":"app","packageManager":"pnpm@9.15.4"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".nvmrc"), []byte("22.14.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "pyproject.toml"), []byte("[project]\nname = \"demo\"\n"), 0o644))

	// Install fake gopls into ~/.blitz/tools/gopls/0.16.2/bin/gopls and link ~/.blitz/bin/gopls.
	goplsVerBin := filepath.Join(home, ".blitz", "tools", "gopls", "0.16.2", "bin")
	require.NoError(t, os.MkdirAll(goplsVerBin, 0o755))
	goplsTarget := filepath.Join(goplsVerBin, "gopls")
	require.NoError(t, os.WriteFile(goplsTarget, []byte("#!/bin/sh\necho v0.16.2\n"), 0o755))
	blitzBin := filepath.Join(home, ".blitz", "bin")
	require.NoError(t, os.MkdirAll(blitzBin, 0o755))
	require.NoError(t, os.Symlink(goplsTarget, filepath.Join(blitzBin, "gopls")))

	// Install fake node (matching pin) and pnpm (mismatched version) on system PATH.
	require.NoError(t, os.WriteFile(filepath.Join(sysBin, "node"), []byte("#!/bin/sh\necho v22.14.0\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sysBin, "pnpm"), []byte("#!/bin/sh\necho 8.15.0\n"), 0o755))

	checks := Run(context.Background(), Options{Dir: ws})
	assertChecks(t, checks, []wantCheck{
		{"env gopls", statusOK, "~/.blitz/bin (0.16.2)"},
		{"env node", statusOK, "system (22.14.0, pinned 22.14.0)"},
		{"env pnpm", statusWarn, "system (8.15.0) does not match pinned 9.15.4; run 'blitz env install pnpm@9.15.4'"},
		{"env pyright", statusWarn, "missing; run 'blitz env install pyright'"},
	})
	for _, c := range checks {
		assert.NotEqual(t, "env rust-analyzer", c.name, "undetected tools must not be reported")
		assert.NotEqual(t, "env starpls", c.name, "undetected tools must not be reported")
	}
}

// TestFormatToolchainCheck covers all status, source, pin, prerequisite, and
// error branches of toolchain doctor formatting (Implements: ENV-08).
func TestFormatToolchainCheck(t *testing.T) {
	cases := []struct {
		name       string
		state      toolchain.ToolState
		wantStatus checkStatus
		wantDetail string
	}{
		{
			name: "sandbox ready with version",
			state: toolchain.ToolState{
				Spec:          toolchain.ToolSpec{ID: toolchain.ToolGopls},
				Detected:      true,
				Status:        toolchain.StatusReady,
				Source:        toolchain.SourceBlitzSandbox,
				ActiveVersion: "0.16.2",
			},
			wantStatus: statusOK,
			wantDetail: "~/.blitz/bin (0.16.2)",
		},
		{
			name: "system ready with binary path fallback",
			state: toolchain.ToolState{
				Spec:       toolchain.ToolSpec{ID: toolchain.ToolNode},
				Detected:   true,
				Status:     toolchain.StatusReady,
				Source:     toolchain.SourceSystemPath,
				BinaryPath: "/usr/local/bin/node",
			},
			wantStatus: statusOK,
			wantDetail: "system (/usr/local/bin/node)",
		},
		{
			name: "ready without version or path",
			state: toolchain.ToolState{
				Spec:     toolchain.ToolSpec{ID: toolchain.ToolStarpls},
				Detected: true,
				Status:   toolchain.StatusReady,
				Source:   toolchain.SourceBlitzSandbox,
			},
			wantStatus: statusOK,
			wantDetail: "~/.blitz/bin",
		},
		{
			name: "version mismatch with unknown active version",
			state: toolchain.ToolState{
				Spec:          toolchain.ToolSpec{ID: toolchain.ToolNode},
				Detected:      true,
				Status:        toolchain.StatusVersionMismatch,
				Source:        toolchain.SourceSystemPath,
				PinnedVersion: "22.14.0",
			},
			wantStatus: statusWarn,
			wantDetail: "system (unknown) does not match pinned 22.14.0; run 'blitz env install node@22.14.0'",
		},
		{
			name: "missing with pin and prerequisite",
			state: toolchain.ToolState{
				Spec:                toolchain.ToolSpec{ID: toolchain.ToolPyright},
				Detected:            true,
				Status:              toolchain.StatusMissing,
				Source:              toolchain.SourceNone,
				PinnedVersion:       "1.1.390",
				PrerequisiteMissing: "node",
			},
			wantStatus: statusWarn,
			wantDetail: "missing; run 'blitz env install pyright@1.1.390' (requires node)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, detail := formatToolchainCheck(tc.state)
			assert.Equal(t, tc.wantStatus, st)
			assert.Equal(t, tc.wantDetail, detail)
		})
	}
}

// TestCheckToolchainError verifies checkWorkspace errors surface as warnings
// (Implements: ENV-08).
func TestCheckToolchainError(t *testing.T) {
	orig := checkWorkspace
	t.Cleanup(func() { checkWorkspace = orig })
	checkWorkspace = func(string, *config.Config) ([]toolchain.ToolState, error) {
		return nil, errors.New("probe failed")
	}
	var checks []Check
	checkToolchain(&config.Config{}, func(name string, st checkStatus, format string, a ...any) {
		checks = append(checks, Check{name, st, fmt.Sprintf(format, a...)})
	})
	require.Len(t, checks, 1)
	assert.Equal(t, "toolchain", checks[0].name)
	assert.Equal(t, statusWarn, checks[0].status)
	assert.Contains(t, checks[0].detail, "probe failed")
}

type wslCheckCase struct {
	name           string
	goos           string
	cmdShell       string
	termShell      string
	sandboxMode    string
	findErr        error
	distros        []string
	listErr        error
	bwrapErr       error
	wantCount      int
	wantChecks     []wantCheck
	wantBwrapCalls int
}

func runCheckWSLCases(t *testing.T, cases []wslCheckCase) {
	t.Helper()
	origGOOS, origFind, origList, origProbe := doctorGOOS, wslFindExe, wslListDistros, wslBwrapProbe
	t.Cleanup(func() {
		doctorGOOS, wslFindExe, wslListDistros, wslBwrapProbe = origGOOS, origFind, origList, origProbe
	})
	const wslExe = `C:\Windows\System32\wsl.exe`

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doctorGOOS = func() string { return tc.goos }
			wslFindExe = func() (string, error) {
				if tc.findErr != nil {
					return "", tc.findErr
				}
				return wslExe, nil
			}
			wslListDistros = func(context.Context) ([]string, error) { return tc.distros, tc.listErr }
			bwrapCalls := 0
			wslBwrapProbe = func(_ context.Context, exe, _ string) error {
				bwrapCalls++
				assert.Equal(t, wslExe, exe)
				return tc.bwrapErr
			}

			cfg := &config.Config{
				Tools:   config.ToolsConfig{CommandShell: tc.cmdShell, TerminalShell: tc.termShell},
				Sandbox: config.SandboxConfig{Shell: tc.sandboxMode},
			}
			var got []Check
			checkWSL(context.Background(), cfg, func(name string, st checkStatus, format string, a ...any) {
				got = append(got, Check{name, st, fmt.Sprintf(format, a...)})
			})
			assert.Len(t, got, tc.wantCount)
			assert.Equal(t, tc.wantBwrapCalls, bwrapCalls)
			assertChecks(t, got, tc.wantChecks)
		})
	}
}

// TestCheckWSLAvailability verifies Windows Subsystem for Linux doctor checks
// for OS gating, missing wsl.exe, and distro enumeration (Implements: ENV-02, SEC-08).
func TestCheckWSLAvailability(t *testing.T) {
	runCheckWSLCases(t, []wslCheckCase{
		{name: "non-windows skips wsl checks", goos: "linux", cmdShell: "wsl"},
		{name: "windows without wsl configured and wsl.exe missing skips", goos: "windows", findErr: errors.New("not found")},
		{name: "command_shell wsl with wsl.exe missing fails", goos: "windows", cmdShell: "wsl", findErr: errors.New("not found"), wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusFail, text: "wsl.exe not found"}}},
		{name: "terminal_shell wsl distro with wsl.exe missing fails", goos: "windows", termShell: "wsl:Ubuntu-24.04", findErr: errors.New("not found"), wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusFail, text: "wsl.exe not found"}}},
		{name: "list distros error warns when wsl unused", goos: "windows", listErr: errors.New("rpc error"), wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusWarn, text: "failed to list distros"}}},
		{name: "list distros error fails when wsl configured", goos: "windows", cmdShell: "wsl", listErr: errors.New("rpc error"), wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusFail, text: "failed to list distros"}}},
		{name: "zero distros warns", goos: "windows", wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusWarn, text: "no distributions installed"}}},
		{name: "zero distros with explicit distro fails", goos: "windows", cmdShell: "wsl:Ubuntu-24.04", wantCount: 2, wantChecks: []wantCheck{{name: "wsl", status: statusWarn, text: "no distributions installed"}, {name: "wsl", status: statusFail, text: `"Ubuntu-24.04" not found (installed: none)`}}},
		{name: "installed distros without wsl shell reports OK", goos: "windows", distros: []string{"Ubuntu-24.04", "Debian"}, wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusOK, text: "Ubuntu-24.04, Debian"}}},
		{name: "configured distro comparison is case-insensitive", goos: "windows", cmdShell: "wsl:ubuntu-24.04", sandboxMode: "off", distros: []string{"Ubuntu-24.04", "Debian"}, wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusOK, text: "Ubuntu-24.04, Debian"}}},
		{name: "missing command_shell distro fails and skips bwrap", goos: "windows", cmdShell: "wsl:Fedora", distros: []string{"Ubuntu-24.04", "Debian"}, wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusFail, text: `"Fedora" not found (installed: Ubuntu-24.04, Debian)`}}},
		{name: "missing terminal_shell distro fails", goos: "windows", termShell: "wsl:Arch", distros: []string{"Ubuntu-24.04"}, wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusFail, text: `"Arch" not found (installed: Ubuntu-24.04)`}}},
	})
}

// TestCheckWSLBwrap verifies Bubblewrap-in-WSL sandbox diagnostics and exact
// remediation hints under off, auto, and required modes (Implements: ENV-02, SEC-08).
func TestCheckWSLBwrap(t *testing.T) {
	runCheckWSLCases(t, []wslCheckCase{
		{name: "sandbox off skips bwrap probe", goos: "windows", cmdShell: "wsl:Ubuntu-24.04", sandboxMode: "off", distros: []string{"Ubuntu-24.04"}, wantCount: 1, wantChecks: []wantCheck{{name: "wsl", status: statusOK, text: "Ubuntu-24.04"}}},
		{name: "working bwrap reports OK", goos: "windows", cmdShell: "wsl:Ubuntu-24.04", sandboxMode: "required", distros: []string{"Ubuntu-24.04"}, wantCount: 2, wantBwrapCalls: 1, wantChecks: []wantCheck{{name: "wsl", status: statusOK, text: "Ubuntu-24.04"}, {name: "wsl sandbox", status: statusOK, text: "bubblewrap (bwrap) working in Ubuntu-24.04"}}},
		{name: "missing bwrap under required fails with exact remediation", goos: "windows", cmdShell: "wsl:Ubuntu-24.04", sandboxMode: "required", distros: []string{"Ubuntu-24.04"}, bwrapErr: errors.New("exec: bwrap not found"), wantCount: 2, wantBwrapCalls: 1, wantChecks: []wantCheck{{name: "wsl", status: statusOK, text: "Ubuntu-24.04"}, {name: "wsl sandbox", status: statusFail, text: "wsl -d Ubuntu-24.04 -- sudo apt-get install -y bubblewrap"}}},
		{name: "missing bwrap under auto warns with exact remediation", goos: "windows", cmdShell: "wsl", sandboxMode: "auto", distros: []string{"Ubuntu-24.04"}, bwrapErr: errors.New("exit status 1"), wantCount: 2, wantBwrapCalls: 1, wantChecks: []wantCheck{{name: "wsl", status: statusOK, text: "Ubuntu-24.04"}, {name: "wsl sandbox", status: statusWarn, text: "wsl -- sudo apt-get install -y bubblewrap"}}},
	})
}
