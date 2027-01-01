// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The service answers over its socket, opens workspaces on demand,
// refuses a second service on the socket, and removes the socket when
// The tests' services never ask the login shell; they count the asks.
var adopted atomic.Int32

func init() {
	adoptUserPath = func() int { adopted.Add(1); return 1 }
}

// A service asked to (blitzd) takes the login shell's PATH; others (a private
// one, tests') don't.
func TestRunAdoptsUserPath(t *testing.T) {
	// A bad record of workers stops it just after.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".blitz"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", "workers.json"), []byte("{"), 0o600))
	cases := []struct {
		name      string
		adopt     bool
		wantDelta int32
	}{
		{"adopt enabled", true, 1},
		{"adopt disabled", false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := adopted.Load()
			err := Run(context.Background(), Options{Socket: filepath.Join(t.TempDir(), "s.sock"), AdoptPath: tc.adopt})
			require.ErrorContains(t, err, "workers.json")
			assert.Equal(t, before+tc.wantDelta, adopted.Load())
		})
	}
}

// stopped.
func TestRun(t *testing.T) {
	oldWait := daemonLockWait
	daemonLockWait = 200 * time.Millisecond
	t.Cleanup(func() { daemonLockWait = oldWait })

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "LLM_PROVIDER"} {
		t.Setenv(k, "") // no real model
	}
	t.Chdir(t.TempDir())
	dir, err := os.MkdirTemp("/tmp", "bd") // socket paths must be short
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Socket: sock}) }()
	for deadline := time.Now().Add(10 * time.Second); !socket.Running(sock); time.Sleep(20 * time.Millisecond) {
		require.False(t, time.Now().After(deadline), "service didn't start")
	}

	c := pb.NewWorkspaceServiceClient(socket.Client(sock), socket.BaseURL)
	agents, err := c.ListAgents(context.Background(), connect.NewRequest(&pb.ListAgentsRequest{Workspace: t.TempDir()}))
	require.NoError(t, err, "list agents: %v", agents)
	require.NotEqual(t, 0, len(agents.Msg.Agents), "list agents: %v %v", agents, err)
	err = Run(context.Background(), Options{Socket: sock})
	assert.ErrorIs(t, err, socket.ErrRunning, "second service: %v", err)

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err, "serve")
	case <-time.After(15 * time.Second):
		t.Fatal("service didn't stop")
	}
	_, err = os.Stat(sock)
	assert.ErrorIs(t, err, fs.ErrNotExist, "socket left behind")
}

// modelServer is an OpenAI-compatible server that answers "done" and
// records the model each request names.
type modelServer struct {
	*httptest.Server
	mu     sync.Mutex
	models []string
}

func newModelServer(t *testing.T) *modelServer {
	t.Helper()
	m := &modelServer{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") { // Ollama's own API (/api/show) isn't a model call
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model string `json:"model"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		m.mu.Lock()
		m.models = append(m.models, req.Model)
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"resp_1","model":"fake","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":1,"input_tokens_details":{"cached_tokens":0},"output_tokens":1,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":2}}`)
	}))
	t.Cleanup(m.Close)
	return m
}

func (m *modelServer) seen() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.models...)
}

type workspaceTestClient struct {
	t          *testing.T
	workspaces pb.WorkspaceServiceClient
	sessions   pb.SessionServiceClient
	settings   pb.ConfigServiceClient
}

func newWorkspaceTestClient(t *testing.T, sock string) *workspaceTestClient {
	t.Helper()
	hc := socket.Client(sock)
	return &workspaceTestClient{
		t:          t,
		workspaces: pb.NewWorkspaceServiceClient(hc, socket.BaseURL),
		sessions:   pb.NewSessionServiceClient(hc, socket.BaseURL),
		settings:   pb.NewConfigServiceClient(hc, socket.BaseURL),
	}
}

func (c *workspaceTestClient) model(ws string) string {
	c.t.Helper()
	res, err := c.workspaces.GetModel(context.Background(), connect.NewRequest(&pb.GetModelRequest{Workspace: ws}))
	require.NoError(c.t, err)
	require.Empty(c.t, res.Msg.Unavailable)
	return res.Msg.Name
}

func (c *workspaceTestClient) rules(ws string) map[string]string {
	c.t.Helper()
	res, err := c.workspaces.ListPermissionRules(context.Background(), connect.NewRequest(&pb.ListPermissionRulesRequest{Workspace: ws}))
	require.NoError(c.t, err)
	out := map[string]string{}
	for _, r := range res.Msg.Rules {
		out[r.Effect+" "+r.Rule] = r.Source
	}
	return out
}

func (c *workspaceTestClient) turn(ws string) {
	c.t.Helper()
	bg := context.Background()
	sess, err := c.sessions.NewSession(bg, connect.NewRequest(&pb.NewSessionRequest{Workspace: ws}))
	require.NoError(c.t, err)
	stream, err := c.sessions.RunTurn(bg, connect.NewRequest(&pb.RunTurnRequest{Workspace: ws, SessionId: sess.Msg.Session.Id, Turn: &pb.Turn{Text: "hi"}}))
	require.NoError(c.t, err)
	output := ""
	for stream.Receive() {
		if f := stream.Msg().GetEvent().GetFinished(); f != nil {
			output = f.Output
			require.Nil(c.t, f.Error, "turn in %s: %v", ws, f.Error)
		}
	}
	require.NoError(c.t, stream.Err())
	assert.Equal(c.t, "done", output, "turn in %s", ws)
}

func (c *workspaceTestClient) sessionCount(ws string) int {
	c.t.Helper()
	res, err := c.sessions.ListSessions(context.Background(), connect.NewRequest(&pb.ListSessionsRequest{Workspace: ws}))
	require.NoError(c.t, err)
	return len(res.Msg.Sessions)
}

// Each workspace the service opens keeps its own configuration, the
// global settings with its own laid over them, however the client
// switches between them: its model and provider endpoint, and its
// permission rules. A global change reaches every open workspace; a
// workspace's change reaches only it.
func TestWorkspacesKeepTheirOwnSettings(t *testing.T) {
	sock := isolateService(t)
	t.Setenv("OPENAI_BASE_URL", "")
	home := os.Getenv("HOME")
	serverA, serverB := newModelServer(t), newModelServer(t)
	one, two := t.TempDir(), t.TempDir()
	writeTOML := func(dir, text string) {
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte(text), 0o600))
	}
	writeTOML(filepath.Join(home, ".blitz"), "[blitz]\ndefault_model = \"global-model\"\n\n[llm]\nprovider = \"ollama\"\n\n[llm.openai]\nbase_url = \""+serverA.URL+"/v1\"\n\n[permissions]\nread_only_defaults = false\ndeny = [\"shell(rm)\"]\n")
	writeTOML(config.WorkspaceSettingsDir("", two), "[blitz]\ndefault_model = \"b-model\"\n\n[llm.openai]\nbase_url = \""+serverB.URL+"/v1\"\n\n[permissions]\nallow = [\"shell(make)\"]\n")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Socket: sock}) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service didn't start")

	c := newWorkspaceTestClient(t, sock)
	bg := context.Background()

	// Each has its own model and rules.
	assert.Equal(t, "global-model", c.model(one))
	assert.Equal(t, "b-model", c.model(two))
	assert.Equal(t, map[string]string{"deny shell(rm)": "global"}, c.rules(one))
	assert.Equal(t, map[string]string{"deny shell(rm)": "global", "allow shell(make)": "workspace"}, c.rules(two))

	// Switching back and forth, each turn goes to its own provider.
	c.turn(one)
	c.turn(two)
	c.turn(one)
	assert.Equal(t, []string{"global-model", "global-model"}, serverA.seen(), "server A")
	assert.Equal(t, []string{"b-model"}, serverB.seen(), "server B")

	// A global change reaches both; the workspace's own settings still win.
	_, err := c.settings.AddPermission(bg, connect.NewRequest(&pb.AddPermissionRequest{Effect: "ask", Rule: "shell(git push)"}))
	require.NoError(t, err)
	_, err = c.settings.SetConfigValue(bg, connect.NewRequest(&pb.SetConfigValueRequest{Key: "blitz.default_model", Value: "global-model-2"}))
	require.NoError(t, err)
	assert.Equal(t, "global", c.rules(one)["ask shell(git push)"])
	assert.Equal(t, "global", c.rules(two)["ask shell(git push)"])
	assert.Equal(t, "global-model-2", c.model(one))
	assert.Equal(t, "b-model", c.model(two), "the workspace's own model")

	// A workspace's change reaches only it.
	_, err = c.settings.AddPermission(bg, connect.NewRequest(&pb.AddPermissionRequest{Workspace: two, Effect: "deny", Rule: "shell(curl)"}))
	require.NoError(t, err)
	_, err = c.settings.SetConfigValue(bg, connect.NewRequest(&pb.SetConfigValueRequest{Workspace: two, Key: "blitz.default_model", Value: "b-model-2"}))
	require.NoError(t, err)
	assert.Equal(t, "workspace", c.rules(two)["deny shell(curl)"])
	assert.NotContains(t, c.rules(one), "deny shell(curl)")
	assert.Equal(t, "b-model-2", c.model(two))
	assert.Equal(t, "global-model-2", c.model(one))
	c.turn(one)
	c.turn(two)
	assert.Equal(t, []string{"global-model", "global-model", "global-model-2"}, serverA.seen(), "server A")
	assert.Equal(t, []string{"b-model", "b-model-2"}, serverB.seen(), "server B")

	// Sessions share a folder but each workspace lists only its own.
	assert.Equal(t, 3, c.sessionCount(one))
	assert.Equal(t, 2, c.sessionCount(two))
}

// The service doesn't start without its configuration or its record of
// workers, and listens on the default socket ($BLITZ_SOCKET) when given
// none.
func TestRunFailsWithoutItsFiles(t *testing.T) {
	for name, tc := range map[string]struct {
		settings, workers string
		want              string
	}{
		"bad settings":       {settings: "[blitz\n", want: "failed to load configuration"},
		"bad workers record": {workers: "{", want: "workers.json"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("MODENV_PREFIX", "")
			sock := filepath.Join(t.TempDir(), "s.sock")
			t.Setenv("BLITZ_SOCKET", sock)
			dir := filepath.Join(home, ".blitz")
			require.NoError(t, os.MkdirAll(dir, 0o700))
			if tc.settings != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte(tc.settings), 0o600))
			}
			if tc.workers != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "workers.json"), []byte(tc.workers), 0o600))
			}
			err := Run(context.Background(), Options{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.NoFileExists(t, sock, "it listened")
		})
	}
}

// A workspace whose own settings don't load fails to open, as
// OPEN_FAILED; the service goes on serving the others.
func TestWorkspaceWithBadSettings(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "LLM_PROVIDER"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	ws := t.TempDir()
	settings := config.WorkspaceSettingsDir("", ws)
	require.NoError(t, os.MkdirAll(settings, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(settings, ".env.toml"), []byte("[blitz\n"), 0o600))
	dir, err := os.MkdirTemp("/tmp", "bd") // socket paths must be short
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Socket: sock}) }()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service didn't start")

	c := pb.NewWorkspaceServiceClient(socket.Client(sock), socket.BaseURL)
	_, err = c.ListAgents(context.Background(), connect.NewRequest(&pb.ListAgentsRequest{Workspace: ws}))
	var ce *connect.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, connect.CodeFailedPrecondition, ce.Code())
	_, err = c.ListAgents(context.Background(), connect.NewRequest(&pb.ListAgentsRequest{Workspace: t.TempDir()}))
	assert.NoError(t, err, "another workspace")
}

// The diagnostic log's folder is the configured one, or none when logging
// is off.
func TestLogDir(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	t.Setenv("USERPROFILE", "/home/u")
	for level, want := range map[string]string{"info": filepath.Join("/home/u", "logs"), "off": "", "nonsense": ""} {
		t.Run(level, func(t *testing.T) {
			cfg := config.DefaultConfig()
			cfg.Log.Level, cfg.Log.Dir = level, "~/logs"
			assert.Equal(t, want, logDir(cfg))
		})
	}
}

// isolateService gives a test a home with no keys and a short socket path.
func isolateService(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	for _, k := range []string{"GEMINI_API_KEY", "GOOGLE_API_KEY", "OPENAI_API_KEY", "ANTHROPIC_API_KEY", "LLM_PROVIDER"} {
		t.Setenv(k, "")
	}
	t.Chdir(t.TempDir())
	dir, err := os.MkdirTemp("/tmp", "bd")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

// A service a client started on demand stops once idle for IdleExit, and
// a private one when its stdin (the client's pipe) closes; either way
// cleanly, its socket removed. So does any service a client asks to stop.
func TestRunStopsByItself(t *testing.T) {
	old := watchEvery
	watchEvery = 20 * time.Millisecond
	t.Cleanup(func() { watchEvery = old })
	wait := func(t *testing.T, done chan error, sock string) {
		t.Helper()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(15 * time.Second):
			t.Fatal("service didn't stop")
		}
		assert.NoFileExists(t, sock)
	}

	t.Run("idle", func(t *testing.T) {
		sock := isolateService(t)
		done := make(chan error, 1)
		go func() { done <- Run(context.Background(), Options{Socket: sock, IdleExit: 300 * time.Millisecond}) }()
		wait(t, done, sock)
	})
	t.Run("stdin closed", func(t *testing.T) {
		sock := isolateService(t)
		r, w := io.Pipe()
		done := make(chan error, 1)
		go func() { done <- Run(context.Background(), Options{Socket: sock, ExitWith: r}) }()
		for deadline := time.Now().Add(10 * time.Second); !socket.Running(sock); time.Sleep(20 * time.Millisecond) {
			require.False(t, time.Now().After(deadline), "service didn't start")
		}
		require.NoError(t, w.Close())
		wait(t, done, sock)
	})
	t.Run("stopped first, its stdin still open", func(t *testing.T) {
		sock := isolateService(t)
		r, w := io.Pipe()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, Options{Socket: sock, ExitWith: r}) }()
		for deadline := time.Now().Add(10 * time.Second); !socket.Running(sock); time.Sleep(20 * time.Millisecond) {
			require.False(t, time.Now().After(deadline), "service didn't start")
		}
		cancel()
		wait(t, done, sock)
		require.Eventually(t, func() bool {
			_, err := w.Write([]byte("x"))
			return errors.Is(err, io.ErrClosedPipe)
		}, 5*time.Second, 10*time.Millisecond, "its read of stdin ended, not left waiting")
	})
	t.Run("asked to", func(t *testing.T) {
		sock := isolateService(t)
		done := make(chan error, 1)
		go func() { done <- Run(context.Background(), Options{Socket: sock}) }()
		for deadline := time.Now().Add(10 * time.Second); !socket.Running(sock); time.Sleep(20 * time.Millisecond) {
			require.False(t, time.Now().After(deadline), "service didn't start")
		}
		c := pb.NewWorkspaceServiceClient(socket.Client(sock), socket.BaseURL)
		_, err := c.Shutdown(context.Background(), connect.NewRequest(&pb.ShutdownRequest{}))
		require.NoError(t, err)
		wait(t, done, sock)
	})
}

// A private service's run settings go over each workspace's own.
func TestRunOverridesApply(t *testing.T) {
	cfg := &config.Config{}
	cfg.Blitz.DefaultModel = "configured"
	cfg.Plugins.Dirs = []string{"/p0"}
	RunOverrides{Model: "m", Agent: "a", Agency: "HIGH", PluginDirs: []string{"/p1"}, AddDirs: []string{"/d1"}, SessionDir: "/tmp/s"}.apply(cfg)
	assert.Equal(t, "m", cfg.Blitz.DefaultModel)
	assert.Equal(t, "a", cfg.Blitz.DefaultAgent)
	assert.Equal(t, "high", cfg.Blitz.AgencyLevel)
	assert.Equal(t, []string{"/p0", "/p1"}, cfg.Plugins.Dirs)
	assert.Equal(t, []string{"/d1"}, cfg.Sandbox.AllowedPaths)
	assert.Equal(t, "/tmp/s", cfg.Session.StorageDir)

	kept := &config.Config{}
	kept.Blitz.DefaultModel = "configured"
	RunOverrides{}.apply(kept)
	assert.Equal(t, "configured", kept.Blitz.DefaultModel, "no override, the configuration's")
}

// Only the shared service runs the workers' schedules: it holds a
// workspace with an enabled worker; a private one, started for a run of
// its own, leaves that workspace to the others.
func TestPrivateServiceRunsNoSchedules(t *testing.T) {
	assert.True(t, Options{}.schedules(&config.Config{Workers: config.WorkersConfig{Enabled: true}}))
	assert.False(t, Options{Private: true}.schedules(&config.Config{Workers: config.WorkersConfig{Enabled: true}}))
	assert.False(t, Options{}.schedules(&config.Config{}))

	sock := isolateService(t)
	ws := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "workers", "nightly"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "workers", "nightly", "WORKER.md"), []byte("---\nschedule: daily at 3am\n---\nTidy up.\n"), 0o644))
	serve := func(o Options) func() {
		o.Socket = sock
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, o) }()
		for deadline := time.Now().Add(10 * time.Second); !socket.Running(sock); time.Sleep(20 * time.Millisecond) {
			require.False(t, time.Now().After(deadline), "service didn't start")
		}
		return func() { cancel(); <-done }
	}
	// busy asks the service what it holds open (opening the workspace here
	// to find out would race the scheduler for its lock).
	canonical, err := filepath.EvalSymlinks(ws)
	require.NoError(t, err)
	busy := func() bool {
		res, err := pb.NewWorkspaceServiceClient(socket.Client(sock), socket.BaseURL).ListWorkspaces(context.Background(), connect.NewRequest(&pb.ListWorkspacesRequest{}))
		return err == nil && slices.Contains(res.Msg.Workspaces, canonical)
	}

	// Enabled through the shared service, which then holds the workspace
	// for its schedule.
	stop := serve(Options{})
	wc := pb.NewWorkerServiceClient(socket.Client(sock), socket.BaseURL)
	list, err := wc.ListWorkers(context.Background(), connect.NewRequest(&pb.ListWorkersRequest{Workspace: ws}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Workers, 1)
	_, err = wc.EnableWorker(context.Background(), connect.NewRequest(&pb.EnableWorkerRequest{Workspace: ws, Name: "nightly", Hash: list.Msg.Workers[0].Hash}))
	require.NoError(t, err)
	stop()

	stop = serve(Options{})
	assert.Eventually(t, busy, 5*time.Second, 50*time.Millisecond, "the shared service opens it for the schedule")
	stop()

	stop = serve(Options{Private: true})
	defer stop()
	time.Sleep(500 * time.Millisecond) // a scheduler, were there one, rescans at start
	assert.False(t, busy(), "a private service leaves it alone")
}

// A plain network listener serves without TLS (h2c); if its listener closes
// unexpectedly, the socket service stops too and returns the joined error.
func TestRunPlainNetworkAndFailure(t *testing.T) {
	sock := isolateService(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	routes := http.NewServeMux()
	routes.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	n := &Network{
		Listener: ln,
		Plain:    true,
		Auth:     tokens{"ana": {ID: "u1", Roles: []string{"admin"}}},
		Routes:   routes,
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- Run(ctx, Options{Socket: sock, Network: n}) }()
	require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service didn't start")

	res, err := http.Get("http://" + ln.Addr().String() + "/healthz")
	require.NoError(t, err)
	res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode)

	// Closing the network listener externally forces ServePlain to fail and stop the service.
	require.NoError(t, ln.Close())
	select {
	case err := <-done:
		require.ErrorContains(t, err, "network listener")
	case <-time.After(15 * time.Second):
		t.Fatal("service didn't stop after network listener failed")
	}
}

// Remote configuration errors fail startup; valid remote bridges start and stop with Run.
func TestRunRemoteConfigErrorAndLifecycle(t *testing.T) {
	t.Run("remote config error", func(t *testing.T) {
		sock := isolateService(t)
		dir := filepath.Join(os.Getenv("HOME"), ".blitz")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte("[remote]\nenabled = true\n[remote.relay]\nenabled = true\n"), 0o600))
		err := Run(context.Background(), Options{Socket: sock})
		require.ErrorContains(t, err, "relay")
	})

	t.Run("remote manager starts and stops", func(t *testing.T) {
		sock := isolateService(t)
		dir := filepath.Join(os.Getenv("HOME"), ".blitz")
		require.NoError(t, os.MkdirAll(dir, 0o700))
		toml := "[remote]\nenabled = true\n[remote.relay]\nenabled = true\nurl = \"ws://127.0.0.1:1/bridge\"\n"
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.toml"), []byte(toml), 0o600))
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- Run(ctx, Options{Socket: sock}) }()
		require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service didn't start")
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(15 * time.Second):
			t.Fatal("service didn't stop")
		}
	})
}

// An unwritable session storage path fails engine.Open cleanly through the service opener.
func TestWorkspaceOpenEngineError(t *testing.T) {
	sock := isolateService(t)
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(blockingFile, []byte("x"), 0o600))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Options{Socket: sock, Run: RunOverrides{SessionDir: blockingFile}})
	}()
	t.Cleanup(func() { cancel(); <-done })
	require.Eventually(t, func() bool { return socket.Running(sock) }, 10*time.Second, 20*time.Millisecond, "service didn't start")

	c := pb.NewWorkspaceServiceClient(socket.Client(sock), socket.BaseURL)
	_, err := c.ListAgents(context.Background(), connect.NewRequest(&pb.ListAgentsRequest{Workspace: t.TempDir()}))
	var ce *connect.Error
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, connect.CodeFailedPrecondition, ce.Code())
}

// watch exits immediately when ctx is cancelled before IdleExit elapses.
func TestWatchCancelsBeforeIdleExit(t *testing.T) {
	old := watchEvery
	watchEvery = 20 * time.Millisecond
	t.Cleanup(func() { watchEvery = old })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stopped := false
	watch(ctx, func() { stopped = true }, Options{IdleExit: time.Hour}, func() time.Duration { return 0 })
	assert.False(t, stopped)
}

// acquireDaemonLock prevents concurrent acquisition, waits until the first
// holder releases, and times out with socket.ErrRunning when still held.
func TestAcquireDaemonLock(t *testing.T) {
	t.Run("prevents concurrent acquisition and times out while held", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "nested", "blitz.sock")
		release, err := acquireDaemonLock(context.Background(), sock, time.Second)
		require.NoError(t, err)
		t.Cleanup(release)

		_, err = acquireDaemonLock(context.Background(), sock, 0)
		require.ErrorIs(t, err, socket.ErrRunning)

		_, err = acquireDaemonLock(context.Background(), sock, 120*time.Millisecond)
		require.ErrorIs(t, err, socket.ErrRunning)
	})

	t.Run("waits until first holder releases", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "blitz.sock")
		firstRelease, err := acquireDaemonLock(context.Background(), sock, time.Second)
		require.NoError(t, err)
		t.Cleanup(firstRelease)

		type result struct {
			release func()
			err     error
		}
		acquired := make(chan result, 1)
		go func() {
			rel, err := acquireDaemonLock(context.Background(), sock, 2*time.Second)
			acquired <- result{release: rel, err: err}
		}()

		select {
		case res := <-acquired:
			if res.release != nil {
				res.release()
			}
			t.Fatalf("second caller acquired lock before first holder released (err=%v)", res.err)
		case <-time.After(80 * time.Millisecond):
		}

		firstRelease()

		var second result
		select {
		case second = <-acquired:
		case <-time.After(2 * time.Second):
			t.Fatal("second caller did not acquire lock after first holder released")
		}
		require.NoError(t, second.err)
		require.NotNil(t, second.release)
		second.release()

		thirdRelease, err := acquireDaemonLock(context.Background(), sock, 0)
		require.NoError(t, err)
		thirdRelease()
	})
}

// acquireDaemonLock honours context cancellation and surfaces directory errors.
func TestAcquireDaemonLockErrors(t *testing.T) {
	t.Run("respects context cancellation", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "blitz.sock")
		cancelledCtx, cancelNow := context.WithCancel(context.Background())
		cancelNow()
		_, err := acquireDaemonLock(cancelledCtx, sock, time.Second)
		require.ErrorIs(t, err, context.Canceled)

		release, err := acquireDaemonLock(context.Background(), sock, time.Second)
		require.NoError(t, err)
		t.Cleanup(release)

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			rel, err := acquireDaemonLock(ctx, sock, 5*time.Second)
			if rel != nil {
				rel()
			}
			errCh <- err
		}()
		time.AfterFunc(80*time.Millisecond, cancel)

		select {
		case err := <-errCh:
			require.ErrorIs(t, err, context.Canceled)
		case <-time.After(2 * time.Second):
			t.Fatal("acquireDaemonLock did not unblock on context cancellation")
		}
	})

	t.Run("fails when parent directory cannot be created", func(t *testing.T) {
		blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
		require.NoError(t, os.WriteFile(blockingFile, []byte("x"), 0o600))
		_, err := acquireDaemonLock(context.Background(), filepath.Join(blockingFile, "blitz.sock"), 0)
		require.Error(t, err)
		assert.NotErrorIs(t, err, socket.ErrRunning)
	})
}
