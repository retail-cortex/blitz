// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	eruntime "github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/service/servicetest"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

func envBoolPtr(v bool) *bool { return &v }

func attachEnvironment(t *testing.T, tcMgr *toolchain.Manager) (*Remote, string, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")

	cfgDir := filepath.Join(home, ".blitz")
	toolsDir := filepath.Join(cfgDir, "tools")
	binDir := filepath.Join(cfgDir, "bin")

	s := servicetest.New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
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
		return engine.Open(ctx, cfg, engine.Options{
			Model: eruntime.NewMockLLM("gemini-3.8-flash"),
			NewModel: func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
				_, name := eruntime.ParseModelRef(ref, "")
				return eruntime.NewMockLLM(name), nil
			},
			Toolchain: tcMgr,
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	r, err := AttachHTTP(context.Background(), http.DefaultClient, srv.URL, t.TempDir(), nil)
	require.NoError(t, err)
	return r, srv.URL, toolsDir, binDir
}

func findClientTool(t *testing.T, tools []*pb.EnvironmentTool, id string) *pb.EnvironmentTool {
	t.Helper()
	for _, tool := range tools {
		if tool.GetId() == id {
			return tool
		}
	}
	t.Fatalf("tool %q not found", id)
	return nil
}

// TestEnvironmentClientLifecycleAndStreaming verifies Remote and
// EnvironmentClient wrappers for CheckEnvironment, InstallTool streaming,
// SetWorkspaceVersions, and UninstallTool (Implements: ENV-01..ENV-08).
func TestEnvironmentClientLifecycleAndStreaming(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub used for fake binary")
	}

	t.Setenv("PATH", t.TempDir())
	tcMgr := &toolchain.Manager{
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
				return nil, errors.New("missing GOBIN")
			}
			if err := os.WriteFile(filepath.Join(gobin, "gopls"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
				return nil, err
			}
			return []byte("ok"), nil
		},
	}

	r, baseURL, toolsDir, binDir := attachEnvironment(t, tcMgr)
	ctx := context.Background()
	require.NoError(t, os.WriteFile(filepath.Join(r.Dir(), "go.mod"), []byte("module demo\n\ngo 1.23\n"), 0o644))

	// Check via Remote wrapper.
	checked, err := r.CheckEnvironment(ctx)
	require.NoError(t, err)
	assert.True(t, checked.GetPreferSandbox())
	assert.Equal(t, toolsDir, checked.GetToolsDir())
	assert.Equal(t, binDir, checked.GetBinDir())
	gopls := findClientTool(t, checked.GetTools(), string(toolchain.ToolGopls))
	assert.True(t, gopls.GetDetectedInWorkspace())
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_MISSING, gopls.GetStatus())

	// Install via Remote wrapper and capture streamed progress events.
	var phases []pb.InstallPhase
	installed, err := r.InstallTool(ctx, string(toolchain.ToolGopls), "0.16.2", func(ev *pb.InstallToolEvent) {
		phases = append(phases, ev.GetPhase())
	})
	require.NoError(t, err)
	require.NotNil(t, installed)
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_READY, installed.GetStatus())
	assert.Equal(t, pb.ToolSource_TOOL_SOURCE_BLITZ_SANDBOX, installed.GetSource())
	assert.Equal(t, "0.16.2", installed.GetInstalledVersion())
	assert.Contains(t, phases, pb.InstallPhase_INSTALL_PHASE_INSTALLING)
	assert.Contains(t, phases, pb.InstallPhase_INSTALL_PHASE_DONE)

	// Standalone EnvironmentClient over HTTP shares the same service.
	ec := AttachEnvironmentHTTP(http.DefaultClient, baseURL)
	require.NoError(t, ec.SetWorkspaceVersions(ctx, r.Dir(), envBoolPtr(false), map[string]string{"gopls": "0.16.2"}))

	checked, err = ec.CheckEnvironment(ctx, r.Dir())
	require.NoError(t, err)
	assert.False(t, checked.GetPreferSandbox())
	assert.Equal(t, "0.16.2", findClientTool(t, checked.GetTools(), string(toolchain.ToolGopls)).GetPinnedVersion())

	// Restore prefer_sandbox via Remote and uninstall.
	require.NoError(t, r.SetWorkspaceVersions(ctx, envBoolPtr(true), map[string]string{"gopls": ""}))
	require.NoError(t, r.UninstallTool(ctx, string(toolchain.ToolGopls), "0.16.2"))

	checked, err = r.CheckEnvironment(ctx)
	require.NoError(t, err)
	assert.Equal(t, pb.ToolStatus_TOOL_STATUS_MISSING, findClientTool(t, checked.GetTools(), string(toolchain.ToolGopls)).GetStatus())
}

// TestEnvironmentClientValidationCancellationAndErrors verifies client error
// propagation for invalid requests, context cancellation during streaming
// install, and unreachable sockets/servers (Implements: ENV-01..ENV-08).
func TestEnvironmentClientValidationCancellationAndErrors(t *testing.T) {
	started := make(chan struct{})
	tcMgr := &toolchain.Manager{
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

	r, _, _, _ := attachEnvironment(t, tcMgr)
	ctx := context.Background()

	// Validation errors from the service.
	_, err := r.InstallTool(ctx, "unknown-tool", "", nil)
	assert.Error(t, err)
	assert.Error(t, r.UninstallTool(ctx, "gopls", "../bad"))
	assert.Error(t, r.SetWorkspaceVersions(ctx, nil, map[string]string{"gopls": "../bad"}))

	// Cancellation during streaming install returns context.Canceled.
	cancelCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() {
		_, err := r.InstallTool(cancelCtx, string(toolchain.ToolGopls), "0.16.2", nil)
		done <- err
	}()
	select {
	case <-started:
		cancel()
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("install did not start")
	}
	select {
	case err := <-done:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("InstallTool did not return on cancel")
	}

	// Unreachable HTTP server and missing Unix socket surface errors cleanly.
	closedSrv := httptest.NewServer(http.NotFoundHandler())
	closedSrv.Close()
	ec := AttachEnvironmentHTTP(http.DefaultClient, closedSrv.URL)
	_, err = ec.CheckEnvironment(ctx, r.Dir())
	assert.Error(t, err)
	_, err = ec.InstallTool(ctx, r.Dir(), "gopls", "", nil)
	assert.Error(t, err)
	assert.Error(t, ec.UninstallTool(ctx, r.Dir(), "gopls", ""))
	assert.Error(t, ec.SetWorkspaceVersions(ctx, r.Dir(), nil, nil))

	sockClient := AttachEnvironment(filepath.Join(t.TempDir(), "missing.sock"))
	_, err = sockClient.CheckEnvironment(ctx, r.Dir())
	assert.Error(t, err)
}
