// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryGraphOverTheAPI(t *testing.T) {
	c, _ := serve(t, nil)
	ctx := context.Background()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "auth.go"), []byte("package auth\nfunc HandleZeppelin() {}\n"), 0o644))

	w := c.workspaces
	var res *connect.Response[pb.QueryGraphResponse]
	require.Eventually(t, func() bool {
		r, err := w.QueryGraph(ctx, connect.NewRequest(&pb.QueryGraphRequest{Workspace: dir, Operation: "overview"}))
		if err != nil {
			return false
		}
		res = r
		return r.Msg.Stats != nil && r.Msg.Stats.Nodes > 0
	}, 20*time.Second, 20*time.Millisecond)
	assert.Equal(t, "overview", res.Msg.Operation)
	assert.Contains(t, res.Msg.Text, "Graph:")

	qRes, err := w.QueryGraph(ctx, connect.NewRequest(&pb.QueryGraphRequest{
		Workspace:   dir,
		Operation:   "query",
		Query:       "HandleZeppelin",
		Depth:       2,
		TokenBudget: 1000,
	}))
	require.NoError(t, err)
	assert.Equal(t, "query", qRes.Msg.Operation)
	assert.NotEmpty(t, qRes.Msg.Nodes)
}

func TestQueryGraphDisabledAndInvalidOverTheAPI(t *testing.T) {
	for name, mutate := range map[string]func(*config.Config){
		"search disabled": func(cfg *config.Config) { cfg.Search.Enabled = false },
		"graph disabled":  func(cfg *config.Config) { cfg.Search.Graph = false },
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := serve(t, mutate)
			dir := t.TempDir()
			_, err := c.workspaces.QueryGraph(context.Background(), connect.NewRequest(&pb.QueryGraphRequest{
				Workspace: dir,
				Operation: "overview",
			}))
			code, info := errorReason(t, err)
			assert.Equal(t, connect.CodeFailedPrecondition, code)
			assert.Equal(t, "GRAPH_DISABLED", info.Reason)
		})
	}

	t.Run("invalid workspace", func(t *testing.T) {
		c, _ := serve(t, nil)
		_, err := c.workspaces.QueryGraph(context.Background(), connect.NewRequest(&pb.QueryGraphRequest{
			Workspace: "relative/dir",
			Operation: "overview",
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	})
}
