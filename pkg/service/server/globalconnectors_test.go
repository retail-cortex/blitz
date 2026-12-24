// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/secrets"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

type globalConnectorFixture struct {
	cfg     pb.ConfigServiceClient
	w       pb.WorkspaceServiceClient
	dir     string
	dbFile  string
	kitchen *pb.Connector
}

func setupGlobalConnectorFixture(t *testing.T) globalConnectorFixture {
	t.Helper()
	c, s := serve(t, nil)
	secrets.SetDefault(&secrets.Memory{})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	dir, _ := filepath.EvalSymlinks(t.TempDir())

	file := filepath.Join(t.TempDir(), "kitchen.db")
	conn, err := sql.Open("sqlite3", file)
	require.NoError(t, err)
	_, err = conn.Exec(`CREATE TABLE recipes(name TEXT); INSERT INTO recipes VALUES ('soup')`)
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	kitchen := &pb.Connector{
		Name:     "kitchen",
		Category: "databases",
		Kind:     "sqlite",
		Settings: map[string]string{"database": file},
		ReadOnly: true,
		Tools:    []string{"list_tables"},
		Queries:  []*pb.ConnectorQuery{{Name: "count", Description: "How many recipes", Statement: "SELECT count(*) AS n FROM recipes"}},
	}
	return globalConnectorFixture{
		cfg:     pb.NewConfigServiceClient(http.DefaultClient, srv.URL),
		w:       c.workspaces,
		dir:     dir,
		dbFile:  file,
		kitchen: kitchen,
	}
}

func assertGlobalConnectorSaveAndStudioGuard(t *testing.T, fx globalConnectorFixture) {
	t.Helper()
	ctx := context.Background()
	list, err := fx.cfg.ListGlobalConnectors(ctx, connect.NewRequest(&pb.ListGlobalConnectorsRequest{}))
	require.NoError(t, err)
	assert.Empty(t, list.Msg.Connections)
	require.Len(t, list.Msg.Categories, 1)
	assert.Empty(t, list.Msg.Categories[0].WorkspaceDir, "no workspace")
	assert.Len(t, list.Msg.Kinds, 4)

	_, err = fx.cfg.SaveGlobalConnector(ctx, connect.NewRequest(&pb.SaveGlobalConnectorRequest{}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	saved, err := fx.cfg.SaveGlobalConnector(ctx, connect.NewRequest(&pb.SaveGlobalConnectorRequest{Connection: fx.kitchen}))
	require.NoError(t, err)
	require.Empty(t, saved.Msg.Problems)
	assert.Equal(t, "global", saved.Msg.Connection.Scope)
	bad, err := fx.cfg.SaveGlobalConnector(ctx, connect.NewRequest(&pb.SaveGlobalConnectorRequest{Connection: &pb.Connector{Name: "Bad", Category: "databases", Kind: "sqlite"}}))
	require.NoError(t, err)
	assert.NotEmpty(t, bad.Msg.Problems)

	studio, err := fx.w.ListConnectors(ctx, connect.NewRequest(&pb.ListConnectorsRequest{Workspace: fx.dir}))
	require.NoError(t, err)
	require.Len(t, studio.Msg.Connections, 1, "every workspace lists it")
	g := studio.Msg.Connections[0]
	assert.Equal(t, "global", g.Scope)
	assert.True(t, g.Enabled)
	_, err = fx.w.SaveConnector(ctx, connect.NewRequest(&pb.SaveConnectorRequest{Workspace: fx.dir, Connection: g, PreviousName: "kitchen"}))
	assert.Equal(t, "CONNECTOR_GLOBAL", reason(t, err), "Studio can't change it")
	_, err = fx.w.DeleteConnector(ctx, connect.NewRequest(&pb.DeleteConnectorRequest{Workspace: fx.dir, Category: "databases", Scope: "global", Name: "kitchen"}))
	assert.Equal(t, "CONNECTOR_GLOBAL", reason(t, err))
}

func assertGlobalConnectorTestTrySchemaAndDraft(t *testing.T, fx globalConnectorFixture) {
	t.Helper()
	ctx := context.Background()
	tested, err := fx.cfg.TestGlobalConnector(ctx, connect.NewRequest(&pb.TestGlobalConnectorRequest{Connection: fx.kitchen}))
	require.NoError(t, err)
	assert.Empty(t, tested.Msg.Problem)
	assert.Len(t, tested.Msg.Tools, 2)
	tested, err = fx.cfg.TestGlobalConnector(ctx, connect.NewRequest(&pb.TestGlobalConnectorRequest{Connection: &pb.Connector{Name: "x", Category: "email"}}))
	require.NoError(t, err)
	assert.NotEmpty(t, tested.Msg.Problem)
	tried, err := fx.cfg.TryGlobalConnectorTool(ctx, connect.NewRequest(&pb.TryGlobalConnectorToolRequest{Connection: fx.kitchen, Tool: "count"}))
	require.NoError(t, err)
	assert.JSONEq(t, `{"n":1}`, tried.Msg.Output)
	tried, err = fx.cfg.TryGlobalConnectorTool(ctx, connect.NewRequest(&pb.TryGlobalConnectorToolRequest{Connection: fx.kitchen, Tool: "count", ArgsJson: "["}))
	require.NoError(t, err)
	assert.Contains(t, tried.Msg.Problem, "JSON")
	tried, err = fx.cfg.TryGlobalConnectorTool(ctx, connect.NewRequest(&pb.TryGlobalConnectorToolRequest{Connection: fx.kitchen, Tool: "nope"}))
	require.NoError(t, err)
	assert.NotEmpty(t, tried.Msg.Problem)
	schema, err := fx.cfg.ReadGlobalConnectorSchema(ctx, connect.NewRequest(&pb.ReadGlobalConnectorSchemaRequest{Connection: fx.kitchen}))
	require.NoError(t, err)
	require.Len(t, schema.Msg.Tables, 1)
	empty := &pb.Connector{Name: "empty", Category: "databases", Kind: "sqlite", Settings: map[string]string{"database": filepath.Join(t.TempDir(), "none.db")}}
	schema, err = fx.cfg.ReadGlobalConnectorSchema(ctx, connect.NewRequest(&pb.ReadGlobalConnectorSchemaRequest{Connection: empty}))
	require.NoError(t, err)
	assert.Contains(t, schema.Msg.Problem, "no tables")
	drafted, err := fx.cfg.DraftGlobalConnectorQuery(ctx, connect.NewRequest(&pb.DraftGlobalConnectorQueryRequest{Connection: empty, Request: "anything"}))
	require.NoError(t, err)
	assert.Contains(t, drafted.Msg.Problem, "no tables", "no model is asked")
	_, err = fx.cfg.DraftGlobalConnectorQuery(ctx, connect.NewRequest(&pb.DraftGlobalConnectorQueryRequest{Connection: fx.kitchen}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "say what you're looking for")
	_, err = fx.cfg.DraftGlobalConnectorQuery(ctx, connect.NewRequest(&pb.DraftGlobalConnectorQueryRequest{}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func assertGlobalConnectorRenameDeleteAndMakeGlobal(t *testing.T, fx globalConnectorFixture) {
	t.Helper()
	ctx := context.Background()
	moved := &pb.Connector{Name: "pantry", Category: "databases", Kind: "sqlite", Settings: map[string]string{"database": fx.dbFile}}
	_, err := fx.cfg.SaveGlobalConnector(ctx, connect.NewRequest(&pb.SaveGlobalConnectorRequest{Connection: moved, PreviousName: "gone"}))
	assert.Equal(t, "CONNECTOR_NOT_FOUND", reason(t, err))
	_, err = fx.cfg.SaveGlobalConnector(ctx, connect.NewRequest(&pb.SaveGlobalConnectorRequest{Connection: moved, PreviousName: "kitchen"}))
	require.NoError(t, err)
	_, err = fx.cfg.DeleteGlobalConnector(ctx, connect.NewRequest(&pb.DeleteGlobalConnectorRequest{Category: "databases", Name: "pantry"}))
	require.NoError(t, err)
	_, err = fx.cfg.DeleteGlobalConnector(ctx, connect.NewRequest(&pb.DeleteGlobalConnectorRequest{Category: "databases", Name: "pantry"}))
	assert.Equal(t, "CONNECTOR_NOT_FOUND", reason(t, err))

	// Make Global, from Studio.
	ws, err := fx.w.SaveConnector(ctx, connect.NewRequest(&pb.SaveConnectorRequest{Workspace: fx.dir, Connection: fx.kitchen}))
	require.NoError(t, err)
	assert.Equal(t, "workspace", ws.Msg.Connection.Scope, "Studio's are the workspace's")
	made, err := fx.w.MakeConnectorGlobal(ctx, connect.NewRequest(&pb.MakeConnectorGlobalRequest{Workspace: fx.dir, Category: "databases", Name: "kitchen"}))
	require.NoError(t, err)
	require.Empty(t, made.Msg.Problems)
	assert.Equal(t, "global", made.Msg.Connection.Scope)
	list, err := fx.cfg.ListGlobalConnectors(ctx, connect.NewRequest(&pb.ListGlobalConnectorsRequest{}))
	require.NoError(t, err)
	assert.Len(t, list.Msg.Connections, 1)
	_, err = fx.w.SaveConnector(ctx, connect.NewRequest(&pb.SaveConnectorRequest{Workspace: fx.dir, Connection: fx.kitchen}))
	require.NoError(t, err)
	made, err = fx.w.MakeConnectorGlobal(ctx, connect.NewRequest(&pb.MakeConnectorGlobalRequest{Workspace: fx.dir, Category: "databases", Name: "kitchen"}))
	require.NoError(t, err)
	assert.NotEmpty(t, made.Msg.Problems, "a global one has its name")
	_, err = fx.w.MakeConnectorGlobal(ctx, connect.NewRequest(&pb.MakeConnectorGlobalRequest{Workspace: fx.dir, Category: "databases", Name: "gone"}))
	assert.Equal(t, "CONNECTOR_NOT_FOUND", reason(t, err))

	// A query's parameters go both ways; Make global refuses an untrusted file; Try says why it can't run.
	withParams := &pb.Connector{Name: "menu", Category: "databases", Kind: "sqlite", Settings: map[string]string{"database": fx.dbFile}, ReadOnly: true,
		Queries: []*pb.ConnectorQuery{{Name: "quick", Description: "Quick ones", Statement: "SELECT name FROM recipes WHERE length(name) < $1", Params: []*pb.ConnectorQueryParam{{Name: "n", Type: "integer", Description: "Letters"}}}}}
	menu, err := fx.w.SaveConnector(ctx, connect.NewRequest(&pb.SaveConnectorRequest{Workspace: fx.dir, Connection: withParams}))
	require.NoError(t, err)
	require.Empty(t, menu.Msg.Problems)
	require.Len(t, menu.Msg.Connection.Queries, 1)
	assert.Equal(t, "n", menu.Msg.Connection.Queries[0].Params[0].Name)
	assert.True(t, menu.Msg.Connection.Queries[0].ReadsOnly)
	text, err := os.ReadFile(menu.Msg.Connection.Path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(menu.Msg.Connection.Path, append(text, '\n'), 0o600))
	_, err = fx.w.MakeConnectorGlobal(ctx, connect.NewRequest(&pb.MakeConnectorGlobalRequest{Workspace: fx.dir, Category: "databases", Name: "menu"}))
	assert.Equal(t, "CONNECTOR_NOT_TRUSTED", reason(t, err))
	wsTried, err := fx.w.TryConnectorTool(ctx, connect.NewRequest(&pb.TryConnectorToolRequest{Workspace: fx.dir, Connection: &pb.Connector{Name: "x", Category: "email"}, Tool: "count"}))
	require.NoError(t, err)
	assert.NotEmpty(t, wsTried.Msg.Problem)
}

func assertGlobalConnectorCorruptConfigErrors(t *testing.T, fx globalConnectorFixture) {
	t.Helper()
	home, _ := os.UserHomeDir()
	require.NoError(t, os.WriteFile(filepath.Join(home, ".blitz", ".env.toml"), []byte("[[[ not toml"), 0o600))
	for name, call := range map[string]func() error{
		"list": func() error { return unary(fx.cfg.ListGlobalConnectors, &pb.ListGlobalConnectorsRequest{}) },
		"save": func() error {
			return unary(fx.cfg.SaveGlobalConnector, &pb.SaveGlobalConnectorRequest{Connection: fx.kitchen})
		},
		"delete": func() error {
			return unary(fx.cfg.DeleteGlobalConnector, &pb.DeleteGlobalConnectorRequest{Category: "databases", Name: "kitchen"})
		},
		"test": func() error {
			return unary(fx.cfg.TestGlobalConnector, &pb.TestGlobalConnectorRequest{Connection: fx.kitchen})
		},
		"try": func() error {
			return unary(fx.cfg.TryGlobalConnectorTool, &pb.TryGlobalConnectorToolRequest{Connection: fx.kitchen, Tool: "count"})
		},
		"schema": func() error {
			return unary(fx.cfg.ReadGlobalConnectorSchema, &pb.ReadGlobalConnectorSchemaRequest{Connection: fx.kitchen})
		},
		"draft": func() error {
			return unary(fx.cfg.DraftGlobalConnectorQuery, &pb.DraftGlobalConnectorQueryRequest{Connection: fx.kitchen, Request: "x"})
		},
	} {
		assert.Error(t, call(), name)
	}
}

// Settings' global connections over ConfigService: saved, listed in
// every workspace's Studio (which can't change them), tested, tried, read,
// renamed and deleted; Studio's Make Global moves one of the workspace's
// there (spec_047_connectors CON-18, CON-19).
func TestGlobalConnectorsOverTheAPI(t *testing.T) {
	fx := setupGlobalConnectorFixture(t)
	assertGlobalConnectorSaveAndStudioGuard(t, fx)
	assertGlobalConnectorTestTrySchemaAndDraft(t, fx)
	assertGlobalConnectorRenameDeleteAndMakeGlobal(t, fx)
	assertGlobalConnectorCorruptConfigErrors(t, fx)
}
