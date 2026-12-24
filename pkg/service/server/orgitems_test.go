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
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrgItemsNotConnectedErrors(t *testing.T) {
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	c := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	cases := []struct {
		name string
		call func() error
	}{
		{
			name: "SetOrgItem not connected",
			call: func() error {
				_, err := c.SetOrgItem(ctx, connect.NewRequest(&pb.SetOrgItemRequest{Kind: "skill", Name: "s1", On: true}))
				return err
			},
		},
		{
			name: "SyncOwnItems not connected",
			call: func() error {
				_, err := c.SyncOwnItems(ctx, connect.NewRequest(&pb.SyncOwnItemsRequest{}))
				return err
			},
		},
		{
			name: "ShareOwnItem not connected",
			call: func() error {
				_, err := c.ShareOwnItem(ctx, connect.NewRequest(&pb.ShareOwnItemRequest{Kind: "skill", Name: "s1"}))
				return err
			},
		},
		{
			name: "ListSubmissions not connected",
			call: func() error {
				_, err := c.ListSubmissions(ctx, connect.NewRequest(&pb.ListSubmissionsRequest{}))
				return err
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(tc.call()))
		})
	}
}

func TestListOrgItemsEmptyAndLegacyPolicyFiles(t *testing.T) {
	s, c, org := connectSignedInOrg(t)
	ctx := context.Background()

	t.Run("empty when no policy synced yet", func(t *testing.T) {
		got, err := c.ListOrgItems(ctx, connect.NewRequest(&pb.ListOrgItemsRequest{}))
		require.NoError(t, err)
		assert.Empty(t, got.Msg.Items)
	})

	t.Run("lists legacy rules and guardrails from policy dir", func(t *testing.T) {
		org.Mu.Lock()
		org.Policy = map[string]any{
			"schema": 2,
			"rules":  []map[string]any{{"kind": "rule", "name": "legacy", "body": "# Legacy rule\n"}},
			"explain": map[string]any{
				"rules.legacy": map[string]any{"level": "org", "who": "Acme"},
			},
		}
		org.Mu.Unlock()
		entClient, _, err := s.orgClient()
		require.NoError(t, err)
		_, _, err = s.refreshOrg(ctx, entClient, s.brandingDir(entClient))
		require.NoError(t, err)

		got, err := c.ListOrgItems(ctx, connect.NewRequest(&pb.ListOrgItemsRequest{Kind: "rule"}))
		require.NoError(t, err)
		require.Len(t, got.Msg.Items, 1)
		assert.Equal(t, "legacy", got.Msg.Items[0].Name)
		assert.Equal(t, "locked", got.Msg.Items[0].Lock)
		assert.NotEmpty(t, got.Msg.Items[0].DecidedBy)
	})
}

func TestOrgItemsUnreachableErrors(t *testing.T) {
	s, c, org := connectSignedInOrg(t)
	ctx := context.Background()
	skillDir := filepath.Join(config.ConfigDir(s.configDir), "skills", "mine")
	require.NoError(t, os.MkdirAll(skillDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: mine\ndescription: Mine\n---\nHello.\n"), 0o600))

	org.Close()

	_, err := c.ShareOwnItem(ctx, connect.NewRequest(&pb.ShareOwnItemRequest{Kind: "skill", Name: "mine"}))
	assert.Error(t, err)
	_, err = c.ListSubmissions(ctx, connect.NewRequest(&pb.ListSubmissionsRequest{}))
	assert.Error(t, err)
}
