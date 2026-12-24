// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/enterprise/enterprisetest"
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func connectSignedInOrg(t *testing.T) (*Server, pb.ConfigServiceClient, *enterprisetest.Service) {
	t.Helper()
	t.Cleanup(http.DefaultClient.CloseIdleConnections)
	_, s := serve(t, nil)
	secrets.SetDefault(&secrets.Memory{})
	idp := enterprisetest.NewProvider(t)
	org := enterprisetest.NewService(t, idp.URL)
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
	setEnterpriseTestGitHelper(t, s)
	return s, c, org
}

func initTestRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"config", "user.name", "Ana"},
		{"config", "user.email", "ana@acme.com"},
	} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		require.NoError(t, cmd.Run())
	}
}

func TestShareWithOrganizationFolderChecks(t *testing.T) {
	s, c, _ := connectSignedInOrg(t)
	ctx := context.Background()
	entClient, cfg, err := s.orgClient()
	require.NoError(t, err)

	t.Run("folder inside org workspaces dir is already shared", func(t *testing.T) {
		inside := filepath.Join(s.orgFolder(entClient, cfg), "existing")
		require.NoError(t, os.MkdirAll(inside, 0o700))
		_, err := c.ShareWithOrganization(ctx, connect.NewRequest(&pb.ShareWithOrganizationRequest{
			Workspace: inside,
			Name:      "Existing",
		}))
		_, info := errorReason(t, err)
		assert.Equal(t, "ALREADY_SHARED", info.Reason)
	})

	t.Run("read-only folder fails git init", func(t *testing.T) {
		ro := t.TempDir()
		require.NoError(t, os.Chmod(ro, 0o500))
		t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
		_, err := c.ShareWithOrganization(ctx, connect.NewRequest(&pb.ShareWithOrganizationRequest{
			Workspace: ro,
			Name:      "ReadOnly",
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})

	t.Run("empty folder commits empty tree and shares", func(t *testing.T) {
		emptyDir := t.TempDir()
		res, err := c.ShareWithOrganization(ctx, connect.NewRequest(&pb.ShareWithOrganizationRequest{
			Workspace: emptyDir,
			Name:      "EmptyProj",
			Handle:    "empty-proj",
		}))
		require.NoError(t, err)
		assert.Equal(t, "empty-proj", res.Msg.Workspace.Handle)
	})
}

func TestShareWithOrganizationGitAndScanErrors(t *testing.T) {
	_, c, _ := connectSignedInOrg(t)
	ctx := context.Background()

	cases := []struct {
		name  string
		setup func(t *testing.T, dir string)
	}{
		{
			name: "corrupt git index fails status",
			setup: func(t *testing.T, dir string) {
				initTestRepo(t, dir)
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".git", "index"), 0o700))
			},
		},
		{
			name: "unreadable file fails secret scan",
			setup: func(t *testing.T, dir string) {
				initTestRepo(t, dir)
				p := filepath.Join(dir, "locked.txt")
				require.NoError(t, os.WriteFile(p, []byte("hello"), 0o000))
				t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
			},
		},
		{
			name: "index lock fails git add",
			setup: func(t *testing.T, dir string) {
				initTestRepo(t, dir)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".git", "index.lock"), []byte("lock"), 0o600))
			},
		},
		{
			name: "failing pre-commit hook fails git commit",
			setup: func(t *testing.T, dir string) {
				initTestRepo(t, dir)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hi"), 0o600))
				hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
				require.NoError(t, os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o755))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			tc.setup(t, dir)
			_, err := c.ShareWithOrganization(ctx, connect.NewRequest(&pb.ShareWithOrganizationRequest{
				Workspace: dir,
				Name:      tc.name,
			}))
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		})
	}
}

func TestShareWithOrganizationRemoteConfigErrors(t *testing.T) {
	_, c, _ := connectSignedInOrg(t)
	ctx := context.Background()

	cases := []struct {
		name   string
		handle string
		setup  func(t *testing.T, dir string)
	}{
		{
			name:   "read-only git config fails remote add",
			handle: "ro-add",
			setup:  func(*testing.T, string) {},
		},
		{
			name:   "read-only git config fails remote set-url",
			handle: "ro-set",
			setup: func(t *testing.T, dir string) {
				cmd := exec.Command("git", "remote", "add", sharedRemote, "https://old.example/repo.git")
				cmd.Dir = dir
				require.NoError(t, cmd.Run())
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			initTestRepo(t, dir)
			require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("ok\n"), 0o600))
			cmd := exec.Command("git", "add", "-A")
			cmd.Dir = dir
			require.NoError(t, cmd.Run())
			cmd = exec.Command("git", "commit", "-qm", "init")
			cmd.Dir = dir
			require.NoError(t, cmd.Run())
			tc.setup(t, dir)
			gitDir := filepath.Join(dir, ".git")
			cfgFile := filepath.Join(gitDir, "config")
			require.NoError(t, os.Chmod(cfgFile, 0o400))
			require.NoError(t, os.Chmod(gitDir, 0o500))
			t.Cleanup(func() {
				_ = os.Chmod(gitDir, 0o700)
				_ = os.Chmod(cfgFile, 0o600)
			})
			_, err := c.ShareWithOrganization(ctx, connect.NewRequest(&pb.ShareWithOrganizationRequest{
				Workspace: dir,
				Name:      tc.handle,
				Handle:    tc.handle,
			}))
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		})
	}
}

func TestChangedSecretsEdgeCases(t *testing.T) {
	ctx := context.Background()

	t.Run("non-git directory returns error", func(t *testing.T) {
		_, _, err := changedSecrets(ctx, t.TempDir(), 10)
		assert.Error(t, err)
	})

	t.Run("skips symlinks and oversized files", func(t *testing.T) {
		dir := t.TempDir()
		initTestRepo(t, dir)
		require.NoError(t, os.Symlink("/nonexistent-target", filepath.Join(dir, "dangling.link")))
		big := bytes.Repeat([]byte("a"), maxShareFile+1)
		require.NoError(t, os.WriteFile(filepath.Join(dir, "big.bin"), big, 0o600))
		found, read, err := changedSecrets(ctx, dir, 10)
		require.NoError(t, err)
		assert.Empty(t, found)
		assert.Zero(t, read)
	})
}
