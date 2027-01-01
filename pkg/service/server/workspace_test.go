// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func openProjectTestServer(t *testing.T, cfgDir string) pb.WorkspaceServiceClient {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg, err := config.LoadWorkspace(cfgDir, dir)
		if err != nil {
			return nil, err
		}
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{Model: runtime.NewMockLLM("mock")})
	}, WithConfigDir(cfgDir))
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL)
}

func TestProjectSettingsTrustAndForget(t *testing.T) {
	cfgDir := t.TempDir()
	ws := t.TempDir()
	projectFile := filepath.Join(ws, ".blitz", "settings.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(projectFile), 0o700))
	projectCfg := "[mcp]\n[[mcp.servers]]\nname = \"demo\"\ncommand = \"echo\"\n"
	require.NoError(t, os.WriteFile(projectFile, []byte(projectCfg), 0o600))

	c := openProjectTestServer(t, cfgDir)
	ctx := context.Background()

	got, err := c.GetProjectSettings(ctx, connect.NewRequest(&pb.GetProjectSettingsRequest{Workspace: ws}))
	require.NoError(t, err)
	require.NotNil(t, got.Msg.Settings)
	hash := got.Msg.Settings.Hash
	require.NotEmpty(t, hash)

	_, err = c.TrustProject(ctx, connect.NewRequest(&pb.TrustProjectRequest{
		Workspace: ws,
		Hash:      "stale-hash",
		Trusted:   true,
	}))
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))

	trusted, err := c.TrustProject(ctx, connect.NewRequest(&pb.TrustProjectRequest{
		Workspace: ws,
		Hash:      hash,
		Trusted:   true,
	}))
	require.NoError(t, err)
	assert.True(t, trusted.Msg.Reopened)

	forgot, err := c.ForgetProjectTrust(ctx, connect.NewRequest(&pb.ForgetProjectTrustRequest{Workspace: ws}))
	require.NoError(t, err)
	assert.True(t, forgot.Msg.Reopened)

	_, err = c.TrustProject(ctx, connect.NewRequest(&pb.TrustProjectRequest{
		Workspace: ws,
		Hash:      hash,
		Trusted:   true,
	}))
	require.NoError(t, err)

	require.NoError(t, os.Chmod(cfgDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(cfgDir, 0o700) })
	_, err = c.ForgetProjectTrust(ctx, connect.NewRequest(&pb.ForgetProjectTrustRequest{Workspace: ws}))
	assert.Error(t, err)
}

func TestDeleteLogDayInternalError(t *testing.T) {
	logDir := t.TempDir()
	badLog := filepath.Join(logDir, "blitz-2026-09-20.jsonl")
	require.NoError(t, os.MkdirAll(filepath.Join(badLog, "child"), 0o700))

	s := New(nil, WithLogDir(logDir))
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c := pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL)

	_, err := c.DeleteLogDay(context.Background(), connect.NewRequest(&pb.DeleteLogDayRequest{Day: "2026-09-20"}))
	assert.Equal(t, connect.CodeInternal, connect.CodeOf(err))
}
