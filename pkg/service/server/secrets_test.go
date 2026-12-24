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
	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Secrets are added, listed by name (never value), replaced and deleted,
// globally and for a workspace.
func TestSecretsOverTheAPI(t *testing.T) {
	store := &secrets.Memory{}
	secrets.SetDefault(store)
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	cfg := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()
	names := func(ws string) []string {
		res, err := cfg.ListSecrets(ctx, connect.NewRequest(&pb.ListSecretsRequest{Workspace: ws}))
		require.NoError(t, err)
		assert.Equal(t, "memory", res.Msg.Store)
		if ws == "" {
			assert.Equal(t, "urn:blitz:global:secrets:", res.Msg.Prefix)
		} else {
			assert.Regexp(t, `^urn:blitz:.+-[0-9a-f]{8}:secrets:$`, res.Msg.Prefix)
		}
		var out []string
		for _, x := range res.Msg.Secrets {
			out = append(out, x.Key)
			assert.NotNil(t, x.Updated)
		}
		return out
	}

	_, err := cfg.SetSecret(ctx, connect.NewRequest(&pb.SetSecretRequest{Key: "token", Value: "global-token-1"}))
	require.NoError(t, err)
	_, err = cfg.SetSecret(ctx, connect.NewRequest(&pb.SetSecretRequest{Workspace: dir, Key: "db", Value: "workspace-db-1"}))
	require.NoError(t, err)
	assert.Equal(t, []string{"token"}, names(""))
	assert.Equal(t, []string{"db"}, names(dir))
	v, err := store.Get(secrets.URN("global", "token"))
	require.NoError(t, err)
	assert.Equal(t, "global-token-1", v)

	_, err = cfg.SetSecret(ctx, connect.NewRequest(&pb.SetSecretRequest{Key: "bad key", Value: "x"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = cfg.ListSecrets(ctx, connect.NewRequest(&pb.ListSecretsRequest{Workspace: "relative"}))
	assert.Error(t, err)

	_, err = cfg.DeleteSecret(ctx, connect.NewRequest(&pb.DeleteSecretRequest{Workspace: dir, Key: "db"}))
	require.NoError(t, err)
	assert.Empty(t, names(dir))
}

func TestSecretsErrorPaths(t *testing.T) {
	secrets.SetDefault(&secrets.Memory{})
	cfgDir := t.TempDir()
	s := New(nil, WithConfigDir(cfgDir))
	t.Cleanup(func() { s.Close() })
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	cfg := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	scopeCases := []struct {
		name string
		call func() error
	}{
		{
			name: "SetSecret invalid workspace",
			call: func() error {
				_, err := cfg.SetSecret(ctx, connect.NewRequest(&pb.SetSecretRequest{Workspace: "relative", Key: "k", Value: "v"}))
				return err
			},
		},
		{
			name: "DeleteSecret invalid workspace",
			call: func() error {
				_, err := cfg.DeleteSecret(ctx, connect.NewRequest(&pb.DeleteSecretRequest{Workspace: "relative", Key: "k"}))
				return err
			},
		},
	}
	for _, tc := range scopeCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(tc.call()))
		})
	}

	idxPath := filepath.Join(config.ConfigDir(cfgDir), "secret-names.toml")
	require.NoError(t, os.MkdirAll(filepath.Dir(idxPath), 0o700))
	require.NoError(t, os.WriteFile(idxPath, []byte("[[[ invalid toml"), 0o600))

	corruptCases := []struct {
		name string
		call func() error
	}{
		{
			name: "ListSecrets corrupt index",
			call: func() error {
				_, err := cfg.ListSecrets(ctx, connect.NewRequest(&pb.ListSecretsRequest{}))
				return err
			},
		},
		{
			name: "DeleteSecret corrupt index",
			call: func() error {
				_, err := cfg.DeleteSecret(ctx, connect.NewRequest(&pb.DeleteSecretRequest{Key: "k"}))
				return err
			},
		},
	}
	for _, tc := range corruptCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.call())
		})
	}
}
