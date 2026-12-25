// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/client"
	"github.com/retail-cortex/blitz/pkg/service/servicetest"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runCLISplit executes the CLI returning stdout and stderr separately.
func runCLISplit(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	cmd := newRootCommand()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err = cmd.Execute()
	stopPrivate()
	return outBuf.String(), errBuf.String(), err
}

// withFakeToolchainManager installs a deterministic local toolchain.Manager for
// the duration of t so install/uninstall tests never touch the network.
func withFakeToolchainManager(t *testing.T, lookPath func(string) (string, error), runner func(ctx context.Context, name string, args, env []string, dir string) ([]byte, error)) {
	t.Helper()
	orig := newEnvToolchainManager
	t.Cleanup(func() { newEnvToolchainManager = orig })
	newEnvToolchainManager = func() *toolchain.Manager {
		m := toolchain.NewManager()
		m.LookPath = lookPath
		m.CommandRunner = runner
		return m
	}
}

func envVarFromSlice(env []string, key string) string {
	prefix := key + "="
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return strings.TrimPrefix(entry, prefix)
		}
	}
	return ""
}

// fakeEnvRPCServer implements EnvironmentServiceHandler for deterministic RPC
// streaming and error-path tests (Implements: ENV-08).
type fakeEnvRPCServer struct {
	pb.UnimplementedEnvironmentServiceHandler
	checkResp  *pb.CheckEnvironmentResponse
	checkErr   error
	installErr error
	events     []*pb.InstallToolEvent
	uninstErr  error
	pinErr     error
	installed  []string
	uninstArgs []string
	pinned     map[string]string
}

func (f *fakeEnvRPCServer) CheckEnvironment(_ context.Context, _ *connect.Request[pb.CheckEnvironmentRequest]) (*connect.Response[pb.CheckEnvironmentResponse], error) {
	if f.checkErr != nil {
		return nil, f.checkErr
	}
	return connect.NewResponse(f.checkResp), nil
}

func (f *fakeEnvRPCServer) InstallTool(_ context.Context, req *connect.Request[pb.InstallToolRequest], stream *connect.ServerStream[pb.InstallToolEvent]) error {
	spec := req.Msg.GetToolId()
	if req.Msg.GetVersion() != "" {
		spec += "@" + req.Msg.GetVersion()
	}
	f.installed = append(f.installed, spec)
	for _, ev := range f.events {
		if err := stream.Send(ev); err != nil {
			return err
		}
	}
	return f.installErr
}

func (f *fakeEnvRPCServer) UninstallTool(_ context.Context, req *connect.Request[pb.UninstallToolRequest]) (*connect.Response[pb.UninstallToolResponse], error) {
	spec := req.Msg.GetToolId()
	if req.Msg.GetVersion() != "" {
		spec += "@" + req.Msg.GetVersion()
	}
	f.uninstArgs = append(f.uninstArgs, spec)
	if f.uninstErr != nil {
		return nil, f.uninstErr
	}
	return connect.NewResponse(&pb.UninstallToolResponse{}), nil
}

func (f *fakeEnvRPCServer) SetWorkspaceVersions(_ context.Context, req *connect.Request[pb.SetWorkspaceVersionsRequest]) (*connect.Response[pb.SetWorkspaceVersionsResponse], error) {
	if f.pinned == nil {
		f.pinned = map[string]string{}
	}
	for k, v := range req.Msg.GetVersions() {
		f.pinned[k] = v
	}
	if f.pinErr != nil {
		return nil, f.pinErr
	}
	return connect.NewResponse(&pb.SetWorkspaceVersionsResponse{}), nil
}

func withFakeEnvRPC(t *testing.T, srv *fakeEnvRPCServer) {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := pb.NewEnvironmentServiceHandler(srv)
	mux.Handle(path, handler)
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)

	orig := envDaemonClient
	t.Cleanup(func() { envDaemonClient = orig })
	envDaemonClient = func(g *globalFlags) *client.EnvironmentClient {
		if g.config != "" {
			return nil
		}
		return client.AttachEnvironmentHTTP(ts.Client(), ts.URL)
	}
}

func setupSampleEnvWorkspace(t *testing.T, home string) string {
	t.Helper()
	ws := t.TempDir()
	sysBin := t.TempDir()
	t.Setenv("PATH", sysBin)

	require.NoError(t, os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/demo\n\ngo 1.24.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name":"demo"}`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, ".nvmrc"), []byte("22.14.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "pyproject.toml"), []byte("[project]\nname = \"demo\"\n"), 0o644))

	goplsDir := filepath.Join(home, ".blitz", "tools", "gopls", "0.16.2", "bin")
	require.NoError(t, os.MkdirAll(goplsDir, 0o755))
	goplsBin := filepath.Join(goplsDir, "gopls")
	require.NoError(t, os.WriteFile(goplsBin, []byte("#!/bin/sh\necho v0.16.2\n"), 0o755))
	blitzBin := filepath.Join(home, ".blitz", "bin")
	require.NoError(t, os.MkdirAll(blitzBin, 0o755))
	require.NoError(t, os.Symlink(goplsBin, filepath.Join(blitzBin, "gopls")))
	require.NoError(t, os.WriteFile(filepath.Join(sysBin, "node"), []byte("#!/bin/sh\necho v22.14.0\n"), 0o755))
	return ws
}

// TestEnvStatusTableAndJSON verifies `blitz env` and `blitz env status` table
// rendering, --dir, and --json output in local fallback mode (Implements: ENV-08).
func TestEnvStatusTableAndJSON(t *testing.T) {
	home := isolate(t)
	ws := setupSampleEnvWorkspace(t, home)

	for _, args := range [][]string{
		{"env", "--dir", ws},
		{"env", "status", "--dir", ws},
	} {
		t.Run(strings.Join(args[:len(args)-2], "_"), func(t *testing.T) {
			out, err := runCLI(t, args...)
			require.NoError(t, err)
			for _, want := range []string{"TOOL", "DETECTED", "SOURCE", "gopls", "~/.blitz", "0.16.2", "node", "system", "22.14.0 (.nvmrc)", "pyright", "missing", "blitz env install --all"} {
				assert.Contains(t, out, want)
			}
		})
	}

	t.Run("json_output", func(t *testing.T) {
		for _, args := range [][]string{
			{"env", "--json", "--dir", ws},
			{"env", "status", "--json", "--dir", ws},
		} {
			out, err := runCLI(t, args...)
			require.NoError(t, err)
			var payload envStatusOutput
			require.NoError(t, json.Unmarshal([]byte(out), &payload))
			assert.Equal(t, ws, payload.WorkspaceDir)
			assert.True(t, payload.PreferSandbox)
			assert.NotEmpty(t, payload.ToolsDir)
			assert.NotEmpty(t, payload.BinDir)

			byID := map[string]envToolOutput{}
			for _, tool := range payload.Tools {
				byID[tool.ID] = tool
			}
			assert.Equal(t, "ready", byID["gopls"].Status)
			assert.Equal(t, "blitz_sandbox", byID["gopls"].Source)
			assert.Equal(t, "0.16.2", byID["gopls"].InstalledVersion)
			assert.Equal(t, "system_path", byID["node"].Source)
			assert.Equal(t, "22.14.0", byID["node"].PinnedVersion)
			assert.Equal(t, ".nvmrc", byID["node"].PinSource)
			assert.Equal(t, "missing", byID["pyright"].Status)
			assert.Equal(t, "none", byID["pyright"].Source)
		}
	})
}

// TestEnvInstallAndUninstallLocal covers `blitz env install <tool>[@version]`,
// `blitz env install --all`, and `blitz env uninstall <tool>[@version]` using
// the local pkg/toolchain.Manager fallback (Implements: ENV-08).
func TestEnvInstallAndUninstallLocal(t *testing.T) {
	home := isolate(t)
	ws := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/demo\n\ngo 1.24.0\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "pyproject.toml"), []byte("[project]\nname = \"demo\"\n"), 0o644))

	fakeGo := filepath.Join(t.TempDir(), "go")
	fakeNPM := filepath.Join(t.TempDir(), "npm")
	require.NoError(t, os.WriteFile(fakeGo, []byte("#!/bin/sh\n"), 0o755))
	require.NoError(t, os.WriteFile(fakeNPM, []byte("#!/bin/sh\n"), 0o755))

	lookPath := func(file string) (string, error) {
		switch file {
		case "go":
			return fakeGo, nil
		case "npm":
			return fakeNPM, nil
		default:
			return "", errors.New("not found")
		}
	}
	runner := func(_ context.Context, name string, args, env []string, _ string) ([]byte, error) {
		switch name {
		case fakeGo:
			gobin := envVarFromSlice(env, "GOBIN")
			require.NotEmpty(t, gobin)
			require.NoError(t, os.WriteFile(filepath.Join(gobin, "gopls"), []byte("#!/bin/sh\necho v0.16.2\n"), 0o755))
			return []byte("ok"), nil
		case fakeNPM:
			var prefix string
			for i, a := range args {
				if a == "--prefix" && i+1 < len(args) {
					prefix = args[i+1]
				}
			}
			require.NotEmpty(t, prefix)
			binDir := filepath.Join(prefix, "node_modules", ".bin")
			require.NoError(t, os.MkdirAll(binDir, 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(binDir, "pyright-langserver"), []byte("#!/bin/sh\necho 1.1.390\n"), 0o755))
			return []byte("ok"), nil
		default:
			return nil, errors.New("unexpected command: " + name)
		}
	}
	withFakeToolchainManager(t, lookPath, runner)

	// Install explicit version gopls@0.16.2.
	stdout, stderr, err := runCLISplit(t, "env", "install", "gopls@0.16.2", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stderr, "[installing]")
	assert.Contains(t, stdout, "Installed gopls 0.16.2")
	assert.FileExists(t, filepath.Join(home, ".blitz", "tools", "gopls", "0.16.2", "bin", "gopls"))

	// Install remaining missing workspace tools with --all (installs pyright).
	stdout, stderr, err = runCLISplit(t, "env", "install", "--all", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stderr, "[installing]")
	assert.Contains(t, stdout, "Installed pyright")
	assert.FileExists(t, filepath.Join(home, ".blitz", "bin", "pyright-langserver"))

	// Running --all again reports everything is already ready.
	stdout, _, err = runCLISplit(t, "env", "install", "--all", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stdout, "All detected workspace tools are already installed")

	// Uninstall versioned tool gopls@0.16.2.
	stdout, _, err = runCLISplit(t, "env", "uninstall", "gopls@0.16.2", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Removed gopls@0.16.2 from ~/.blitz")
	assert.NoDirExists(t, filepath.Join(home, ".blitz", "tools", "gopls", "0.16.2"))

	// Uninstall all versions of pyright.
	stdout, _, err = runCLISplit(t, "env", "uninstall", "pyright", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Removed pyright from ~/.blitz")
	assert.NoDirExists(t, filepath.Join(home, ".blitz", "tools", "pyright"))
}

// TestEnvPinAndUnpinLocal covers `blitz env pin` and `blitz env unpin` via the
// local config.SaveToolchainSettings fallback (Implements: ENV-04, ENV-08).
func TestEnvPinAndUnpinLocal(t *testing.T) {
	isolate(t)
	ws := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "package.json"), []byte(`{"name":"demo"}`), 0o644))

	out, err := runCLI(t, "env", "pin", "node", "22.14.0", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, out, "Pinned node to 22.14.0")

	statusOut, err := runCLI(t, "env", "status", "--json", "--dir", ws)
	require.NoError(t, err)
	var payload envStatusOutput
	require.NoError(t, json.Unmarshal([]byte(statusOut), &payload))
	var nodeTool *envToolOutput
	for i := range payload.Tools {
		if payload.Tools[i].ID == "node" {
			nodeTool = &payload.Tools[i]
			break
		}
	}
	require.NotNil(t, nodeTool)
	assert.Equal(t, "22.14.0", nodeTool.PinnedVersion)
	assert.Equal(t, toolchain.PinSourceWorkspaceSettings, nodeTool.PinSource)

	out, err = runCLI(t, "env", "unpin", "node", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, out, "Cleared version pin for node")

	statusOut, err = runCLI(t, "env", "status", "--json", "--dir", ws)
	require.NoError(t, err)
	var afterUnpin envStatusOutput
	require.NoError(t, json.Unmarshal([]byte(statusOut), &afterUnpin))
	nodeTool = nil
	for i := range afterUnpin.Tools {
		if afterUnpin.Tools[i].ID == "node" {
			nodeTool = &afterUnpin.Tools[i]
			break
		}
	}
	require.NotNil(t, nodeTool)
	assert.Empty(t, nodeTool.PinnedVersion)
}

func newSampleFakeEnvRPC() *fakeEnvRPCServer {
	return &fakeEnvRPCServer{
		checkResp: &pb.CheckEnvironmentResponse{
			PreferSandbox: true,
			ToolsDir:      "/home/user/.blitz/tools",
			BinDir:        "/home/user/.blitz/bin",
			Tools: []*pb.EnvironmentTool{
				{Id: "gopls", DisplayName: "gopls (Go)", Kind: pb.ToolKind_TOOL_KIND_LSP, Language: "go", DetectedInWorkspace: true, Status: pb.ToolStatus_TOOL_STATUS_MISSING, Source: pb.ToolSource_TOOL_SOURCE_NONE, PinnedVersion: "0.16.2", PinSource: "workspace_settings"},
				{Id: "node", DisplayName: "Node.js", Kind: pb.ToolKind_TOOL_KIND_RUNTIME, Language: "node", DetectedInWorkspace: true, Status: pb.ToolStatus_TOOL_STATUS_VERSION_MISMATCH, Source: pb.ToolSource_TOOL_SOURCE_SYSTEM_PATH, InstalledVersion: "20.0.0", PinnedVersion: "22.14.0", PinSource: ".nvmrc"},
			},
		},
		events: []*pb.InstallToolEvent{
			{Phase: pb.InstallPhase_INSTALL_PHASE_DOWNLOADING, Message: "Downloading archive", ProgressPercent: 45},
			{Phase: pb.InstallPhase_INSTALL_PHASE_VERIFYING, Message: "Verifying checksum"},
			{Phase: pb.InstallPhase_INSTALL_PHASE_RESTARTING_LSP, Message: "Restarting language server for go"},
			{Phase: pb.InstallPhase_INSTALL_PHASE_DONE, Message: "Installed", ProgressPercent: 100, Tool: &pb.EnvironmentTool{Id: "gopls", InstalledVersion: "0.16.2", ResolvedPath: "/home/user/.blitz/bin/gopls"}},
		},
	}
}

// TestEnvDaemonRPCPaths covers status, install (including streaming progress
// and --all), uninstall, pin, and unpin over EnvironmentService RPC
// (Implements: ENV-08).
func TestEnvDaemonRPCPaths(t *testing.T) {
	isolate(t)
	ws := t.TempDir()
	srv := newSampleFakeEnvRPC()
	withFakeEnvRPC(t, srv)

	out, err := runCLI(t, "env", "status", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, out, "version mismatch")
	assert.Contains(t, out, "22.14.0 (.nvmrc)")
	assert.Contains(t, out, "0.16.2 (workspace_settings)")

	stdout, stderr, err := runCLISplit(t, "env", "install", "--all", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stderr, "[downloading 45%] Downloading archive")
	assert.Contains(t, stderr, "[verifying] Verifying checksum")
	assert.Contains(t, stderr, "[restarting_lsp] Restarting language server for go")
	assert.Contains(t, stdout, "Installed gopls 0.16.2 (/home/user/.blitz/bin/gopls)")
	assert.Equal(t, []string{"gopls@0.16.2", "node@22.14.0"}, srv.installed)

	stdout, _, err = runCLISplit(t, "env", "uninstall", "gopls@0.16.2", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Removed gopls@0.16.2 from ~/.blitz")
	assert.Equal(t, []string{"gopls@0.16.2"}, srv.uninstArgs)

	stdout, _, err = runCLISplit(t, "env", "pin", "go", "1.24.0", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Pinned go to 1.24.0")
	assert.Equal(t, "1.24.0", srv.pinned["go"])

	stdout, _, err = runCLISplit(t, "env", "unpin", "go", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Cleared version pin for go")
	assert.Equal(t, "", srv.pinned["go"])
}

// TestEnvLiveDaemonIntegration verifies `blitz env` talks to a real running
// blitzd socket automatically when available (Implements: ENV-08).
func TestEnvLiveDaemonIntegration(t *testing.T) {
	isolate(t)
	ws := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/live\n\ngo 1.24.0\n"), 0o644))

	sock := filepath.Join(t.TempDir(), "blitz.sock")
	t.Setenv("BLITZ_SOCKET", sock)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = servicetest.Run(ctx, sock)
	}()
	t.Cleanup(func() {
		cancel()
		servicetest.Stopped(t, done, 20*time.Second)
	})
	require.NoError(t, waitService(ctx, sock, done))

	// Pin via live daemon RPC, verify via status --json, then unpin.
	out, err := runCLI(t, "env", "pin", "gopls", "0.16.2", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, out, "Pinned gopls to 0.16.2")

	statusJSON, err := runCLI(t, "env", "status", "--json", "--dir", ws)
	require.NoError(t, err)
	var payload envStatusOutput
	require.NoError(t, json.Unmarshal([]byte(statusJSON), &payload))
	found := false
	for _, tool := range payload.Tools {
		if tool.ID == "gopls" {
			found = true
			assert.True(t, tool.Detected)
			assert.Equal(t, "0.16.2", tool.PinnedVersion)
		}
	}
	assert.True(t, found)

	out, err = runCLI(t, "env", "unpin", "gopls", "--dir", ws)
	require.NoError(t, err)
	assert.Contains(t, out, "Cleared version pin for gopls")
}

// TestEnvErrors covers invalid arguments, unknown tools, bad versions, invalid
// directories, and RPC/local failure propagation (Implements: ENV-08).
func TestEnvErrors(t *testing.T) {
	isolate(t)
	ws := t.TempDir()
	missingDir := filepath.Join(ws, "does-not-exist")

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{"install_no_args", []string{"env", "install", "--dir", ws}, exitUsage, "specify a tool"},
		{"install_all_with_arg", []string{"env", "install", "--all", "gopls", "--dir", ws}, exitUsage, "cannot combine --all"},
		{"install_unknown_tool", []string{"env", "install", "bogus-lsp", "--dir", ws}, exitUsage, "unknown tool"},
		{"install_empty_spec", []string{"env", "install", "   ", "--dir", ws}, exitUsage, "tool name is required"},
		{"install_bad_version", []string{"env", "install", "gopls@../bad", "--dir", ws}, exitUsage, "invalid version"},
		{"install_empty_version_after_at", []string{"env", "install", "gopls@", "--dir", ws}, exitUsage, "invalid version"},
		{"uninstall_unknown_tool", []string{"env", "uninstall", "bogus", "--dir", ws}, exitUsage, "unknown tool"},
		{"uninstall_bad_version", []string{"env", "uninstall", "gopls@../bad", "--dir", ws}, exitUsage, "invalid version"},
		{"uninstall_not_installed_version", []string{"env", "uninstall", "gopls@9.9.9", "--dir", ws}, exitFailure, "not installed"},
		{"pin_unknown_tool", []string{"env", "pin", "bogus", "1.0.0", "--dir", ws}, exitUsage, "unknown tool"},
		{"pin_empty_tool", []string{"env", "pin", "  ", "1.0.0", "--dir", ws}, exitUsage, "tool name is required"},
		{"pin_bad_version", []string{"env", "pin", "node", "../bad", "--dir", ws}, exitUsage, "invalid version"},
		{"unpin_unknown_tool", []string{"env", "unpin", "bogus", "--dir", ws}, exitUsage, "unknown tool"},
		{"status_missing_dir", []string{"env", "status", "--dir", missingDir}, exitUsage, "cannot use --dir"},
		{"install_missing_dir", []string{"env", "install", "gopls", "--dir", missingDir}, exitUsage, "cannot use --dir"},
		{"uninstall_missing_dir", []string{"env", "uninstall", "gopls", "--dir", missingDir}, exitUsage, "cannot use --dir"},
		{"pin_missing_dir", []string{"env", "pin", "node", "22.0.0", "--dir", missingDir}, exitUsage, "cannot use --dir"},
		{"unpin_missing_dir", []string{"env", "unpin", "node", "--dir", missingDir}, exitUsage, "cannot use --dir"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCLI(t, tc.args...)
			require.Error(t, err)
			assert.Equal(t, tc.wantCode, exitCodeFor(err), "err=%v", err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}

	t.Run("rpc_errors_propagate", func(t *testing.T) {
		srv := &fakeEnvRPCServer{
			checkErr:   connect.NewError(connect.CodeInternal, errors.New("check boom")),
			installErr: connect.NewError(connect.CodeInternal, errors.New("install boom")),
			uninstErr:  connect.NewError(connect.CodeInternal, errors.New("uninstall boom")),
			pinErr:     connect.NewError(connect.CodeInternal, errors.New("pin boom")),
		}
		withFakeEnvRPC(t, srv)

		_, err := runCLI(t, "env", "status", "--dir", ws)
		require.ErrorContains(t, err, "check boom")

		_, err = runCLI(t, "env", "install", "--all", "--dir", ws)
		require.ErrorContains(t, err, "check boom")

		_, err = runCLI(t, "env", "install", "gopls", "--dir", ws)
		require.ErrorContains(t, err, "install boom")

		_, err = runCLI(t, "env", "uninstall", "gopls", "--dir", ws)
		require.ErrorContains(t, err, "uninstall boom")

		_, err = runCLI(t, "env", "pin", "node", "22.14.0", "--dir", ws)
		require.ErrorContains(t, err, "pin boom")

		_, err = runCLI(t, "env", "unpin", "node", "--dir", ws)
		require.ErrorContains(t, err, "pin boom")
	})

	t.Run("local_install_failure_propagates", func(t *testing.T) {
		withFakeToolchainManager(t, func(string) (string, error) {
			return "", errors.New("no go binary")
		}, nil)
		_, err := runCLI(t, "env", "install", "gopls", "--dir", ws)
		require.ErrorContains(t, err, "go prerequisite")
	})
}

// TestEnvCompletionAndHelpers covers shell completion and formatting helpers
// for `blitz env` (Implements: ENV-08).
func TestEnvCompletionAndHelpers(t *testing.T) {
	isolate(t)

	assert.Contains(t, shellComplete(t, "env", "install", ""), "gopls")
	assert.Empty(t, shellComplete(t, "env", "install", "gopls", ""))
	assert.Contains(t, shellComplete(t, "env", "uninstall", ""), "pyright")
	assert.Contains(t, shellComplete(t, "env", "pin", ""), "go")
	assert.Contains(t, shellComplete(t, "env", "pin", ""), "gopls")
	assert.Empty(t, shellComplete(t, "env", "pin", "node", ""))
	assert.Contains(t, shellComplete(t, "env", "unpin", ""), "python")

	assert.Equal(t, "-", formatEnvPin("", ""))
	assert.Equal(t, "22.14.0", formatEnvPin("22.14.0", ""))
	assert.Equal(t, "22.14.0 (.nvmrc)", formatEnvPin("22.14.0", ".nvmrc"))

	assert.Equal(t, 0, installEventPercent(toolchain.InstallEvent{}))
	assert.Equal(t, 50, installEventPercent(toolchain.InstallEvent{BytesDownloaded: 50, TotalBytes: 100}))
	assert.Equal(t, 100, installEventPercent(toolchain.InstallEvent{BytesDownloaded: 150, TotalBytes: 100}))

	var buf bytes.Buffer
	writeEnvProgress(&buf, "downloading", "   ", 0)
	assert.Empty(t, buf.String())
	writeEnvInstalled(&buf, "starpls", "", "")
	assert.Contains(t, buf.String(), "Installed starpls (~/.blitz)")

	assert.Equal(t, "", protoKindName(pb.ToolKind_TOOL_KIND_UNSPECIFIED))
	assert.Equal(t, "ready", protoStatusName(pb.ToolStatus_TOOL_STATUS_READY))
	assert.Equal(t, "blitz_sandbox", protoSourceName(pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX))
	assert.Equal(t, "installing", protoPhaseName(pb.InstallPhase_INSTALL_PHASE_INSTALLING))
	assert.Equal(t, "done", protoPhaseName(pb.InstallPhase_INSTALL_PHASE_DONE))
	assert.Equal(t, "failed", protoPhaseName(pb.InstallPhase_INSTALL_PHASE_FAILED))
	assert.Equal(t, "installing", protoPhaseName(pb.InstallPhase_INSTALL_PHASE_UNSPECIFIED))
}
