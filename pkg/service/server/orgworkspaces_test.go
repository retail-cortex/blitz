// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgFolderBrandingAndHostFallback(t *testing.T) {
	s, _, org := connectSignedInOrg(t)
	ctx := context.Background()
	c, cfg, err := s.orgClient()
	require.NoError(t, err)
	cfg.Enterprise.WorkspacesDir = t.TempDir()

	t.Run("uses signed branding name", func(t *testing.T) {
		org.Mu.Lock()
		org.Branding = map[string]any{"name": "Brand Corp"}
		org.Mu.Unlock()
		_, err := c.RefreshBranding(ctx, s.brandingDir(c))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(cfg.Enterprise.WorkspacesDir, "Brand Corp"), s.orgFolder(c, cfg))
	})

	t.Run("falls back to host when branding name sanitizes empty", func(t *testing.T) {
		org.Mu.Lock()
		org.Branding = map[string]any{"name": "..."}
		org.Mu.Unlock()
		_, err := c.RefreshBranding(ctx, s.brandingDir(c))
		require.NoError(t, err)
		wantHost := strings.ReplaceAll(c.Host(), ":", "_")
		assert.Equal(t, filepath.Join(cfg.Enterprise.WorkspacesDir, wantHost), s.orgFolder(c, cfg))
	})
}

func TestSetHelperOnNonGitDirFails(t *testing.T) {
	s, _, _ := connectSignedInOrg(t)
	err := s.setHelper(context.Background(), t.TempDir(), "https://org.example")
	assert.Error(t, err)
}

func TestOpenOrgWorkspaceFilesystemErrors(t *testing.T) {
	t.Run("MkdirAll fails when parent is a file", func(t *testing.T) {
		s, c, org := connectSignedInOrg(t)
		org.AddWorkspace(t, "plans", "Plans", "editor")
		blocker := filepath.Join(t.TempDir(), "file")
		require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
		cfgFile := filepath.Join(config.ConfigDir(s.configDir), ".env.toml")
		require.NoError(t, os.MkdirAll(filepath.Dir(cfgFile), 0o700))
		raw := "[enterprise]\nurl = " + `"` + org.URL + `"` + "\nworkspaces_dir = " + `"` + blocker + `"` + "\n"
		require.NoError(t, os.WriteFile(cfgFile, []byte(raw), 0o600))

		_, err := c.OpenOrgWorkspace(context.Background(), connect.NewRequest(&pb.OpenOrgWorkspaceRequest{Handle: "plans"}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})

	t.Run("MkdirTemp fails when org folder is read-only", func(t *testing.T) {
		s, c, org := connectSignedInOrg(t)
		org.AddWorkspace(t, "plans", "Plans", "editor")
		entClient, cfg, err := s.orgClient()
		require.NoError(t, err)
		folder := s.orgFolder(entClient, cfg)
		require.NoError(t, os.MkdirAll(folder, 0o700))
		require.NoError(t, os.Chmod(folder, 0o500))
		t.Cleanup(func() { _ = os.Chmod(folder, 0o700) })

		_, err = c.OpenOrgWorkspace(context.Background(), connect.NewRequest(&pb.OpenOrgWorkspaceRequest{Handle: "plans"}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})
}

func TestGitCredentialRefreshFailure(t *testing.T) {
	t.Cleanup(http.DefaultClient.CloseIdleConnections)
	_, s := serve(t, nil)
	secrets.SetDefault(&secrets.Memory{})
	idp := enterprisetest.NewProvider(t)
	org := enterprisetest.NewService(t, idp.URL)
	org.ExpiresIn = -60
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	_, err := c.ConnectEnterprise(ctx, connect.NewRequest(&pb.ConnectEnterpriseRequest{Url: org.URL}))
	require.NoError(t, err)
	stream, err := c.EnterpriseSignIn(ctx, connect.NewRequest(&pb.EnterpriseSignInRequest{Device: true}))
	require.NoError(t, err)
	for stream.Receive() {
	}
	require.NoError(t, stream.Err())
	_ = stream.Close()

	u, err := url.Parse(org.URL)
	require.NoError(t, err)
	org.Close()

	_, err = c.GitCredential(ctx, connect.NewRequest(&pb.GitCredentialRequest{
		Protocol: u.Scheme,
		Host:     u.Host,
	}))
	assert.Error(t, err)
}
