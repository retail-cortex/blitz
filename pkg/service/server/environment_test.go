// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	eruntime "github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

func envBoolPtr(v bool) *bool { return &v }

func serveEnvironment(t *testing.T, tcMgr *toolchain.Manager, mutate func(*config.Config)) (pb.EnvironmentServiceClient, pb.LanguageServiceClient, string, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")

	cfgDir := filepath.Join(home, ".blitz")
	toolsDir := filepath.Join(cfgDir, "tools")
	binDir := filepath.Join(cfgDir, "bin")
	wsDir := t.TempDir()

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Dir = cfgDir
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "approvals.json")
		cfg.Sandbox.Shell = "off"
		cfg.Toolchain = config.ToolchainConfig{
			PreferSandbox: envBoolPtr(true),
			ToolsDir:      toolsDir,
			BinDir:        binDir,
		}
		if mutate != nil {
			mutate(cfg)
		}
		return engine.Open(ctx, cfg, engine.Options{
			Model: eruntime.NewMockLLM("gemini-3.8-flash"),
			NewModel: func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
				_, name := eruntime.ParseModelRef(ref, "")
				return eruntime.NewMockLLM(name), nil
			},
			Toolchain: tcMgr,
		})
	}, WithConfigDir(cfgDir))

	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	return pb.NewEnvironmentServiceClient(http.DefaultClient, srv.URL),
		pb.NewLanguageServiceClient(http.DefaultClient, srv.URL),
		wsDir, toolsDir, binDir
}

func findProtoTool(t *testing.T, tools []*pb.EnvironmentTool, id string) *pb.EnvironmentTool {
	t.Helper()
	for _, tool := range tools {
		if tool.GetId() == id {
			return tool
		}
	}
	t.Fatalf("tool %q not found in CheckEnvironmentResponse", id)
	return nil
}

func findProtoServer(t *testing.T, servers []*pb.LanguageServerStatus, lang string) *pb.LanguageServerStatus {
	t.Helper()
	for _, st := range servers {
		if st.GetLanguage() == lang {
			return st
		}
	}
	t.Fatalf("language server %q not found in GetLanguageStatusResponse", lang)
	return nil
}

func fakeGoplsToolchain(testBinary string) *toolchain.Manager {
	return &toolchain.Manager{
		LookPath: func(file string) (string, error) {
			if file == "go" {
				return "/usr/bin/go", nil
			}
			return "", errors.New("not found")
		},
		CommandRunner: func(_ context.Context, name string, args []string, env []string, _ string) ([]byte, error) {
			if name != "/usr/bin/go" || len(args) < 2 || args[0] != "install" {
				return nil, fmt.Errorf("unexpected command %s %v", name, args)
			}
			var gobin string
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "GOBIN="); ok {
					gobin = v
					break
				}
			}
			if gobin == "" {
				return nil, errors.New("missing GOBIN in go install env")
			}
			script := fmt.Sprintf("#!/bin/sh\nBLITZ_FAKE_LSP=1 exec %q\n", testBinary)
			if err := os.WriteFile(filepath.Join(gobin, "gopls"), []byte(script), 0o755); err != nil {
				return nil, err
			}
			return []byte("installed"), nil
		},
	}
}

func drainInstallErr(ctx context.Context, ec pb.EnvironmentServiceClient, req *pb.InstallToolRequest) error {
	stream, err := ec.InstallTool(ctx, connect.NewRequest(req))
	if err != nil {
		return err
	}
	defer stream.Close()
	for stream.Receive() {
	}
	return stream.Err()
}

func setupCleanPOSIXPath(t *testing.T) {
	t.Helper()
	cleanPath := t.TempDir()
	for _, bin := range []string{"sh", "bash"} {
		if target, err := exec.LookPath(bin); err == nil {
			require.NoError(t, os.Symlink(target, filepath.Join(cleanPath, bin)))
		}
	}
	t.Setenv("PATH", cleanPath)
}

// TestEnvironmentCheck verifies CheckEnvironment detects workspace languages,
// resolves version pins, and reports sandbox paths (Implements: ENV-01, ENV-02, ENV-03, ENV-04).
func TestEnvironmentCheck(t *testing.T) {
	tcMgr := &toolchain.Manager{
		OS: "linux",
		LookPath: func(file string) (string, error) {
			if file == "go" {
				return "/usr/bin/go", nil
			}
			return "", errors.New("not found")
		},
	}
	ec, _, wsDir, toolsDir, binDir := serveEnvironment(t, tcMgr, nil)
	ctx := context.Background()

	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module demo\n\ngo 1.23\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, ".nvmrc"), []byte("22.14.0\n"), 0o644))

	nodeBin := filepath.Join(toolsDir, "node", "22.14.0", "bin", "node")
	require.NoError(t, os.MkdirAll(filepath.Dir(nodeBin), 0o755))
	require.NoError(t, os.WriteFile(nodeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Symlink(nodeBin, filepath.Join(binDir, "node")))

	res, err := ec.CheckEnvironment(ctx, connect.NewRequest(&pb.CheckEnvironmentRequest{WorkspaceDir: wsDir}))
	require.NoError(t, err)
	assert.True(t, res.Msg.GetPreferSandbox())
	assert.Equal(t, toolsDir, res.Msg.GetToolsDir())
	assert.Equal(t, binDir, res.Msg.GetBinDir())
	require.Len(t, res.Msg.GetTools(), len(toolchain.Catalog()))

	gopls := findProtoTool(t, res.Msg.GetTools(), string(toolchain.ToolGopls))
	assert.Equal(t, pb.ToolKind_TOOL_KIND_LSP, gopls.GetKind())
	assert.Equal(t, "go", gopls.GetLanguage())
	assert.True(t, gopls.GetDetectedInWorkspace())
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_MISSING, gopls.GetStatus())
	assert.Equal(t, pb.ToolSource_TOOL_SOURCE_NONE, gopls.GetSource())
	assert.True(t, gopls.GetSandboxInstallable())
	assert.NotEmpty(t, gopls.GetInstallCommand())
	assert.Empty(t, gopls.GetMissingPrerequisite())

	node := findProtoTool(t, res.Msg.GetTools(), string(toolchain.ToolNode))
	assert.Equal(t, pb.ToolKind_TOOL_KIND_RUNTIME, node.GetKind())
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_READY, node.GetStatus())
	assert.Equal(t, pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX, node.GetSource())
	assert.Equal(t, "22.14.0", node.GetInstalledVersion())
	assert.Equal(t, "22.14.0", node.GetPinnedVersion())
	assert.Equal(t, ".nvmrc", node.GetPinSource())
	assert.Contains(t, node.GetInstalledVersions(), "22.14.0")

	for _, id := range []toolchain.ToolID{toolchain.ToolNode, toolchain.ToolPyright, toolchain.ToolRLanguageServer} {
		spec, ok := toolchain.LookupTool(string(id))
		require.True(t, ok)
		protoTool := findProtoTool(t, res.Msg.GetTools(), string(id))
		assert.Equal(t, spec.InstallHint(runtime.GOOS), protoTool.GetInstallCommand())
	}
}

// TestEnvironmentValidation verifies all four EnvironmentService RPCs reject
// invalid workspaces, empty/unknown tools, and invalid versions with
// InvalidArgument (Implements: ENV-01, ENV-02, ENV-03, ENV-04).
func TestEnvironmentValidation(t *testing.T) {
	ec, _, wsDir, _, _ := serveEnvironment(t, toolchain.NewManager(), nil)
	ctx := context.Background()

	invalidCases := []struct {
		name string
		call func() error
	}{
		{"CheckEnvironment/relative workspace", func() error {
			_, err := ec.CheckEnvironment(ctx, connect.NewRequest(&pb.CheckEnvironmentRequest{WorkspaceDir: "relative/dir"}))
			return err
		}},
		{"InstallTool/relative workspace", func() error {
			return drainInstallErr(ctx, ec, &pb.InstallToolRequest{WorkspaceDir: "relative/dir", ToolId: "gopls"})
		}},
		{"InstallTool/empty tool", func() error {
			return drainInstallErr(ctx, ec, &pb.InstallToolRequest{WorkspaceDir: wsDir, ToolId: "  "})
		}},
		{"InstallTool/unknown tool", func() error {
			return drainInstallErr(ctx, ec, &pb.InstallToolRequest{WorkspaceDir: wsDir, ToolId: "no-such-tool"})
		}},
		{"InstallTool/invalid version traversal", func() error {
			return drainInstallErr(ctx, ec, &pb.InstallToolRequest{WorkspaceDir: wsDir, ToolId: "gopls", Version: "../bad"})
		}},
		{"InstallTool/whitespace version", func() error {
			return drainInstallErr(ctx, ec, &pb.InstallToolRequest{WorkspaceDir: wsDir, ToolId: "gopls", Version: "   "})
		}},
		{"UninstallTool/relative workspace", func() error {
			_, err := ec.UninstallTool(ctx, connect.NewRequest(&pb.UninstallToolRequest{WorkspaceDir: "relative", ToolId: "gopls"}))
			return err
		}},
		{"UninstallTool/empty tool", func() error {
			_, err := ec.UninstallTool(ctx, connect.NewRequest(&pb.UninstallToolRequest{WorkspaceDir: wsDir, ToolId: ""}))
			return err
		}},
		{"UninstallTool/unknown tool", func() error {
			_, err := ec.UninstallTool(ctx, connect.NewRequest(&pb.UninstallToolRequest{WorkspaceDir: wsDir, ToolId: "unknown"}))
			return err
		}},
		{"UninstallTool/invalid version", func() error {
			_, err := ec.UninstallTool(ctx, connect.NewRequest(&pb.UninstallToolRequest{WorkspaceDir: wsDir, ToolId: "gopls", Version: "1.0;rm -rf /"}))
			return err
		}},
		{"SetWorkspaceVersions/relative workspace", func() error {
			_, err := ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{WorkspaceDir: "relative"}))
			return err
		}},
		{"SetWorkspaceVersions/empty tool key", func() error {
			_, err := ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
				WorkspaceDir: wsDir,
				Versions:     map[string]string{"": "1.0.0"},
			}))
			return err
		}},
		{"SetWorkspaceVersions/unknown tool key", func() error {
			_, err := ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
				WorkspaceDir: wsDir,
				Versions:     map[string]string{"not-a-tool": "1.0.0"},
			}))
			return err
		}},
		{"SetWorkspaceVersions/invalid version", func() error {
			_, err := ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
				WorkspaceDir: wsDir,
				Versions:     map[string]string{"gopls": "../bad"},
			}))
			return err
		}},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			code, _ := errorReason(t, tc.call())
			assert.Equal(t, connect.CodeInvalidArgument, code)
		})
	}
}

// TestEnvironmentInstallStreamsProgressAndRestartsLSP verifies InstallTool
// streams progress phases, installs into ~/.blitz, automatically restarts the
// Go language server so F12 Definition works immediately, and UninstallTool
// transitions the server back to MISSING (Implements: ENV-02, ENV-03, ENV-04, ENV-06, ENV-07).
func TestEnvironmentInstallStreamsProgressAndRestartsLSP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake LSP uses POSIX sh")
	}
	setupCleanPOSIXPath(t)

	ec, lc, wsDir, _, binDir := serveEnvironment(t, fakeGoplsToolchain(os.Args[0]), nil)
	ctx := context.Background()

	goSrc := "package main\nfunc Foo() {}\n\nvar _ = Foo\n"
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module example.com/demo\n\ngo 1.23\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "main.go"), []byte(goSrc), 0o644))

	statusBefore, err := lc.GetLanguageStatus(ctx, connect.NewRequest(&pb.GetLanguageStatusRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Equal(t, pb.ServerState_SERVER_STATE_MISSING, findProtoServer(t, statusBefore.Msg.GetServers(), "go").GetState())

	doc, err := lc.OpenDocument(ctx, connect.NewRequest(&pb.OpenDocumentRequest{
		Workspace: wsDir, Client: "env-test", Path: "main.go", Text: goSrc, Version: 1,
	}))
	require.NoError(t, err)
	assert.Equal(t, pb.ServerState_SERVER_STATE_MISSING, doc.Msg.GetState())

	stream, err := ec.InstallTool(ctx, connect.NewRequest(&pb.InstallToolRequest{
		WorkspaceDir: wsDir, ToolId: string(toolchain.ToolGopls), Version: "0.16.2",
	}))
	require.NoError(t, err)
	defer stream.Close()

	var phases []pb.InstallPhase
	var lastEvent *pb.InstallToolEvent
	for stream.Receive() {
		ev := stream.Msg()
		phases = append(phases, ev.GetPhase())
		lastEvent = ev
	}
	require.NoError(t, stream.Err())
	assert.Contains(t, phases, pb.InstallPhase_INSTALL_PHASE_INSTALLING)
	assert.Contains(t, phases, pb.InstallPhase_INSTALL_PHASE_RESTARTING_LSP)
	require.NotNil(t, lastEvent)
	assert.Equal(t, pb.InstallPhase_INSTALL_PHASE_DONE, lastEvent.GetPhase())
	assert.Equal(t, int32(100), lastEvent.GetProgressPercent())
	require.NotNil(t, lastEvent.GetTool())
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_READY, lastEvent.GetTool().GetStatus())
	assert.Equal(t, pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX, lastEvent.GetTool().GetSource())
	assert.Equal(t, "0.16.2", lastEvent.GetTool().GetInstalledVersion())
	assert.Equal(t, filepath.Join(binDir, "gopls"), lastEvent.GetTool().GetResolvedPath())
	assert.True(t, lastEvent.GetTool().GetDetectedInWorkspace())

	def, err := lc.Definition(ctx, connect.NewRequest(&pb.DefinitionRequest{
		Workspace: wsDir, Document: doc.Msg.GetDocument(), Version: 1, Position: &pb.TextPosition{Line: 4, Column: 9},
	}))
	require.NoError(t, err)
	require.Len(t, def.Msg.GetLocations(), 1)
	assert.Equal(t, int32(2), def.Msg.GetLocations()[0].GetLine())

	statusAfter, err := lc.GetLanguageStatus(ctx, connect.NewRequest(&pb.GetLanguageStatusRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Equal(t, pb.ServerState_SERVER_STATE_READY, findProtoServer(t, statusAfter.Msg.GetServers(), "go").GetState())

	_, err = ec.UninstallTool(ctx, connect.NewRequest(&pb.UninstallToolRequest{
		WorkspaceDir: wsDir, ToolId: string(toolchain.ToolGopls), Version: "0.16.2",
	}))
	require.NoError(t, err)

	statusRemoved, err := lc.GetLanguageStatus(ctx, connect.NewRequest(&pb.GetLanguageStatusRequest{Workspace: wsDir}))
	require.NoError(t, err)
	assert.Equal(t, pb.ServerState_SERVER_STATE_MISSING, findProtoServer(t, statusRemoved.Msg.GetServers(), "go").GetState())
}

// TestEnvironmentInstallCancellationAndFailure verifies InstallTool stops
// promptly with CodeCanceled when the caller cancels its context, and emits an
// INSTALL_PHASE_FAILED event when an installation fails
// (Implements: ENV-02, ENV-03).
func TestEnvironmentInstallCancellationAndFailure(t *testing.T) {
	started := make(chan struct{})
	cancelMgr := &toolchain.Manager{
		LookPath: func(file string) (string, error) {
			if file == "go" {
				return "/usr/bin/go", nil
			}
			return "", errors.New("not found")
		},
		CommandRunner: func(ctx context.Context, _ string, _ []string, _ []string, _ string) ([]byte, error) {
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	ecCancel, _, wsDir, _, _ := serveEnvironment(t, cancelMgr, nil)

	cancelCtx, cancel := context.WithCancel(context.Background())
	stream, err := ecCancel.InstallTool(cancelCtx, connect.NewRequest(&pb.InstallToolRequest{
		WorkspaceDir: wsDir,
		ToolId:       string(toolchain.ToolGopls),
		Version:      "0.16.2",
	}))
	require.NoError(t, err)
	defer stream.Close()

	done := make(chan error, 1)
	go func() {
		for stream.Receive() {
		}
		done <- stream.Err()
	}()

	select {
	case <-started:
		cancel()
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("install command did not start")
	}

	select {
	case err := <-done:
		assert.Equal(t, connect.CodeCanceled, connect.CodeOf(err))
	case <-time.After(5 * time.Second):
		t.Fatal("InstallTool did not exit after cancellation")
	}

	// Non-cancellation install failure emits INSTALL_PHASE_FAILED and returns error.
	failMgr := &toolchain.Manager{
		LookPath: func(file string) (string, error) {
			if file == "go" {
				return "/usr/bin/go", nil
			}
			return "", errors.New("not found")
		},
		CommandRunner: func(_ context.Context, _ string, _ []string, _ []string, _ string) ([]byte, error) {
			return []byte("boom"), errors.New("exit status 1")
		},
	}
	ecFail, _, failWS, _, _ := serveEnvironment(t, failMgr, nil)
	failStream, err := ecFail.InstallTool(context.Background(), connect.NewRequest(&pb.InstallToolRequest{
		WorkspaceDir: failWS,
		ToolId:       string(toolchain.ToolGopls),
		Version:      "0.16.2",
	}))
	require.NoError(t, err)
	defer failStream.Close()

	var phases []pb.InstallPhase
	for failStream.Receive() {
		phases = append(phases, failStream.Msg().GetPhase())
	}
	assert.Error(t, failStream.Err())
	assert.Contains(t, phases, pb.InstallPhase_INSTALL_PHASE_FAILED)
}

// TestEnvironmentSetWorkspaceVersions verifies SetWorkspaceVersions persists
// prefer_sandbox and per-workspace version pins, updates CheckEnvironment
// resolution, and supports clearing pins (Implements: ENV-02, ENV-04, ENV-07).
func TestEnvironmentSetWorkspaceVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub used for fake binaries")
	}

	sysBin := t.TempDir()
	t.Setenv("PATH", sysBin)

	ec, _, wsDir, toolsDir, binDir := serveEnvironment(t, toolchain.NewManager(), nil)
	ctx := context.Background()

	gopls15 := filepath.Join(toolsDir, "gopls", "0.15.0", "bin", "gopls")
	gopls16 := filepath.Join(toolsDir, "gopls", "0.16.2", "bin", "gopls")
	goplsSys := filepath.Join(sysBin, "gopls")
	for _, p := range []string{gopls15, gopls16, goplsSys} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	}
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Symlink(gopls15, filepath.Join(binDir, "gopls")))

	// Pin gopls = 0.16.2 and language alias go = 1.23.0.
	_, err := ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
		WorkspaceDir: wsDir,
		Versions:     map[string]string{"gopls": "0.16.2", "go": "1.23.0"},
	}))
	require.NoError(t, err)

	res, err := ec.CheckEnvironment(ctx, connect.NewRequest(&pb.CheckEnvironmentRequest{WorkspaceDir: wsDir}))
	require.NoError(t, err)
	assert.True(t, res.Msg.GetPreferSandbox())
	gopls := findProtoTool(t, res.Msg.GetTools(), string(toolchain.ToolGopls))
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_READY, gopls.GetStatus())
	assert.Equal(t, pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX, gopls.GetSource())
	assert.Equal(t, "0.16.2", gopls.GetPinnedVersion())
	assert.Equal(t, toolchain.PinSourceWorkspaceSettings, gopls.GetPinSource())
	assert.Equal(t, gopls16, gopls.GetResolvedPath())

	// Toggle prefer_sandbox = false -> system PATH takes precedence.
	_, err = ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
		WorkspaceDir:  wsDir,
		PreferSandbox: envBoolPtr(false),
	}))
	require.NoError(t, err)

	res, err = ec.CheckEnvironment(ctx, connect.NewRequest(&pb.CheckEnvironmentRequest{WorkspaceDir: wsDir}))
	require.NoError(t, err)
	assert.False(t, res.Msg.GetPreferSandbox())
	gopls = findProtoTool(t, res.Msg.GetTools(), string(toolchain.ToolGopls))
	assert.Equal(t, pb.ToolSource_TOOL_SOURCE_SYSTEM_PATH, gopls.GetSource())
	assert.Equal(t, goplsSys, gopls.GetResolvedPath())

	// Toggle prefer_sandbox = true and clear gopls pin.
	_, err = ec.SetWorkspaceVersions(ctx, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{
		WorkspaceDir:  wsDir,
		PreferSandbox: envBoolPtr(true),
		Versions:      map[string]string{"gopls": ""},
	}))
	require.NoError(t, err)

	res, err = ec.CheckEnvironment(ctx, connect.NewRequest(&pb.CheckEnvironmentRequest{WorkspaceDir: wsDir}))
	require.NoError(t, err)
	assert.True(t, res.Msg.GetPreferSandbox())
	gopls = findProtoTool(t, res.Msg.GetTools(), string(toolchain.ToolGopls))
	assert.Empty(t, gopls.GetPinnedVersion())
	assert.Equal(t, filepath.Join(binDir, "gopls"), gopls.GetResolvedPath())
}

// TestInstallProgressPercent verifies byte-based progress percentage clamping
// and completion reporting (Implements: ENV-02).
func TestInstallProgressPercent(t *testing.T) {
	cases := []struct {
		name string
		ev   toolchain.InstallEvent
		want int32
	}{
		{"done phase always 100", toolchain.InstallEvent{Phase: toolchain.PhaseDone}, 100},
		{"unknown total bytes", toolchain.InstallEvent{Phase: toolchain.PhaseDownloading, BytesDownloaded: 50, TotalBytes: 0}, 0},
		{"zero downloaded", toolchain.InstallEvent{Phase: toolchain.PhaseDownloading, BytesDownloaded: 0, TotalBytes: 100}, 0},
		{"halfway", toolchain.InstallEvent{Phase: toolchain.PhaseDownloading, BytesDownloaded: 50, TotalBytes: 100}, 50},
		{"clamped above 100", toolchain.InstallEvent{Phase: toolchain.PhaseDownloading, BytesDownloaded: 150, TotalBytes: 100}, 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, installProgressPercent(tc.ev))
		})
	}
}

// TestInstallStreamRelay verifies stream-send error cancellation, fallback
// failure emission, and default completion message handling (Implements: ENV-02).
func TestInstallStreamRelay(t *testing.T) {
	t.Run("send error cancels install context and stops further sends", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		relay := &installStream{
			sendFn: func(*pb.InstallToolEvent) error {
				calls++
				return errors.New("broken stream")
			},
			ctx:    ctx,
			cancel: cancel,
		}
		relay.onEvent(toolchain.InstallEvent{Phase: toolchain.PhaseDownloading, Message: "step 1"})
		relay.onEvent(toolchain.InstallEvent{Phase: toolchain.PhaseInstalling, Message: "step 2"})
		assert.Equal(t, 1, calls)
		assert.ErrorIs(t, ctx.Err(), context.Canceled)
		assert.ErrorContains(t, relay.finish("gopls", toolchain.ToolState{}, nil), "broken stream")
	})

	t.Run("finish emits failed event when none was emitted yet", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var sent []*pb.InstallToolEvent
		relay := &installStream{
			sendFn: func(ev *pb.InstallToolEvent) error {
				sent = append(sent, ev)
				return nil
			},
			ctx:    ctx,
			cancel: cancel,
		}
		err := relay.finish("gopls", toolchain.ToolState{}, errors.New("disk full"))
		assert.ErrorContains(t, err, "disk full")
		require.Len(t, sent, 1)
		assert.Equal(t, pb.InstallPhase_INSTALL_PHASE_FAILED, sent[0].GetPhase())
		assert.Equal(t, "disk full", sent[0].GetMessage())
	})

	t.Run("finish uses default done message when none buffered", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var sent []*pb.InstallToolEvent
		relay := &installStream{
			sendFn: func(ev *pb.InstallToolEvent) error {
				sent = append(sent, ev)
				return nil
			},
			ctx:    ctx,
			cancel: cancel,
		}
		require.NoError(t, relay.finish("gopls", toolchain.ToolState{Status: toolchain.StatusReady}, nil))
		require.Len(t, sent, 1)
		assert.Equal(t, pb.InstallPhase_INSTALL_PHASE_DONE, sent[0].GetPhase())
		assert.Equal(t, "Installed gopls", sent[0].GetMessage())
		assert.Equal(t, int32(100), sent[0].GetProgressPercent())
	})
}

// TestEnvironmentCanceledRPCs verifies CheckEnvironment, UninstallTool, and
// SetWorkspaceVersions return CodeCanceled when invoked with a canceled
// context against an already-open workspace (Implements: ENV-01, ENV-02, ENV-04).
func TestEnvironmentCanceledRPCs(t *testing.T) {
	_, s := serve(t, nil)
	dir := t.TempDir()
	_, err := s.workspace(context.Background(), dir)
	require.NoError(t, err)

	svc := environmentService{s: s}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()

	_, err = svc.CheckEnvironment(canceled, connect.NewRequest(&pb.CheckEnvironmentRequest{WorkspaceDir: dir}))
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(err))

	_, err = svc.UninstallTool(canceled, connect.NewRequest(&pb.UninstallToolRequest{WorkspaceDir: dir, ToolId: "gopls"}))
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(err))

	_, err = svc.SetWorkspaceVersions(canceled, connect.NewRequest(&pb.SetWorkspaceVersionsRequest{WorkspaceDir: dir, Versions: map[string]string{"gopls": "0.16.2"}}))
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(err))
}
