// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/oauth"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testIndexedPluginManifest = `name = "mailidx"
version = "1.0.0"
description = "Indexed mail plugin"

[index]
search = true
graph = true
embeddings = true
max_docs = 5000
reason = "Indexes local messages and sender graph"
`

const testIndexedPluginCLI = `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "sync"
summary = "Sync local mail into plugin index"
index = ["read", "write"]
`

func postBrokerJSON(t *testing.T, lease pluginindex.IndexLease, path, body string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, lease.URL+path, bytes.NewBufferString(body))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+lease.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestPluginIndexRPCsAndCapabilityMapping verifies GetPluginIndexStatus,
// ClearPluginIndex, PluginIndexCapability mapping on InstalledPlugin /
// PluginReview / WorkspacePlugin, and federated SearchWorkspace / QueryGraph
// URN provenance (Implements: PIDX-09, PIDX-10, PIDX-11, PIDX-14).
func TestPluginIndexRPCsAndCapabilityMapping(t *testing.T) {
	cfgDir := t.TempDir()
	wsDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")

	idxMgr := pluginindex.NewManager(pluginindex.Config{
		BaseDir: filepath.Join(cfgDir, "plugins"),
	})
	idxBroker := pluginindex.NewBroker(idxMgr)

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Dir = cfgDir
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model:             runtime.NewMockLLM("gemini-3.8-flash"),
			PluginBox:         directTestScriptBox{},
			PluginIndex:       idxMgr,
			PluginIndexBroker: idxBroker,
		})
	}, WithConfigDir(cfgDir), WithPluginIndex(idxMgr, idxBroker))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	cfgClient := pb.NewConfigServiceClient(http.DefaultClient, srv.URL)
	wsClient := pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()

	// Install the indexed plugin.
	plugSrc := writePluginFixture(t, filepath.Join(t.TempDir(), "mailidx"), map[string]string{
		"plugin.toml": testIndexedPluginManifest,
		"cli.toml":    testIndexedPluginCLI,
		"cli/main.py": "print('ok')\n",
	})
	prev, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: plugSrc}))
	require.NoError(t, err)
	require.True(t, prev.Msg.NeedsConfirm)
	require.NotNil(t, prev.Msg.Review.GetIndex())
	assert.True(t, prev.Msg.Review.Index.Search)
	assert.True(t, prev.Msg.Review.Index.Graph)
	assert.True(t, prev.Msg.Review.Index.Embeddings)
	assert.Equal(t, int32(5000), prev.Msg.Review.Index.MaxDocs)
	assert.Equal(t, "Indexes local messages and sender graph", prev.Msg.Review.Index.Reason)
	require.Len(t, prev.Msg.Review.GetCli().GetCommands(), 1)
	assert.Equal(t, []string{"read", "write"}, prev.Msg.Review.Cli.Commands[0].Index)
	assert.Equal(t, []string{"read", "write"}, prev.Msg.Review.IndexScopes)

	inst, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source:       plugSrc,
		Confirm:      true,
		ExpectedHash: prev.Msg.Review.Hash,
	}))
	require.NoError(t, err)
	require.NotNil(t, inst.Msg.Plugin.GetIndex())
	assert.True(t, inst.Msg.Plugin.Index.Search)
	assert.Equal(t, []string{"read", "write"}, inst.Msg.Plugin.IndexScopes)

	// Trust the plugin so federated search and graph queries succeed.
	_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{
		Name: "mailidx",
		Hash: prev.Msg.Review.Hash,
	}))
	require.NoError(t, err)

	// WorkspacePlugin also surfaces [index] capability and aggregated index_scopes.
	wsList, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsList.Msg.Plugins, 1)
	require.NotNil(t, wsList.Msg.Plugins[0].GetIndex())
	assert.True(t, wsList.Msg.Plugins[0].Index.Graph)
	assert.Equal(t, []string{"read", "write"}, wsList.Msg.Plugins[0].IndexScopes)

	// Populate plugin search and graph indices through the scoped Broker HTTP API.
	lease, err := idxBroker.IssueLease(pluginindex.LeaseRequest{
		Plugin:      "mailidx",
		AllowSearch: true,
		AllowGraph:  true,
		AllowRead:   true,
		AllowWrite:  true,
	})
	require.NoError(t, err)
	defer idxBroker.Revoke(lease.ID)

	postBrokerJSON(t, lease, "/v1/search/upsert", `{"docs":[{"source":"messages","ref":"msg-42","title":"Quarterly budget review","text":"Please review the quarterly budget proposal from Alice."}]}`)
	postBrokerJSON(t, lease, "/v1/graph/upsert", `{"records":[{"source":"messages","ref":"msg-42","nodes":[{"id":"person:alice","label":"Alice","kind":"person","source":"messages","ref":"msg-42"},{"id":"topic:budget","label":"Budget","kind":"concept","source":"messages","ref":"msg-42"}],"edges":[{"source_id":"person:alice","target_id":"topic:budget","relation":"sent","confidence":"EXTRACTED","weight":1}]}]}`)

	// GetPluginIndexStatus reports counts and quotas.
	stRes, err := cfgClient.GetPluginIndexStatus(ctx, connect.NewRequest(&pb.GetPluginIndexStatusRequest{Name: "mailidx"}))
	require.NoError(t, err)
	st := stRes.Msg.GetStatus()
	require.NotNil(t, st)
	assert.Equal(t, "mailidx", st.Plugin)
	assert.Equal(t, "urn:blitz:plugins:mailidx", st.Namespace)
	assert.True(t, st.Open)
	assert.Equal(t, int32(1), st.Docs)
	assert.Equal(t, int32(2), st.Nodes)
	assert.Equal(t, int32(1), st.Edges)
	require.NotNil(t, st.Quotas)
	assert.Equal(t, int32(5000), st.Quotas.MaxDocs)

	// SearchWorkspace routes to the plugin URN and returns Namespace & URN provenance.
	searchRes, err := wsClient.SearchWorkspace(ctx, connect.NewRequest(&pb.SearchWorkspaceRequest{
		Workspace:  wsDir,
		Query:      "quarterly budget",
		Namespaces: []string{"urn:blitz:plugins:mailidx"},
	}))
	require.NoError(t, err)
	require.Len(t, searchRes.Msg.Hits, 1)
	assert.Equal(t, "urn:blitz:plugins:mailidx", searchRes.Msg.Hits[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:mailidx/messages/msg-42", searchRes.Msg.Hits[0].Urn)

	// QueryGraph routes to the plugin URN and returns Namespace & URN on nodes.
	graphRes, err := wsClient.QueryGraph(ctx, connect.NewRequest(&pb.QueryGraphRequest{
		Workspace: wsDir,
		Operation: "query",
		Query:     "Alice",
		Namespace: "urn:blitz:plugins:mailidx",
	}))
	require.NoError(t, err)
	require.NotEmpty(t, graphRes.Msg.Nodes)
	assert.Equal(t, "urn:blitz:plugins:mailidx", graphRes.Msg.Nodes[0].Namespace)
	assert.NotEmpty(t, graphRes.Msg.Nodes[0].Urn)

	// GetSearchStatus exposes phase and progress fields without error.
	wsStatus, err := wsClient.GetSearchStatus(ctx, connect.NewRequest(&pb.GetSearchStatusRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.NotNil(t, wsStatus.Msg.GetStatus())
	assert.GreaterOrEqual(t, wsStatus.Msg.Status.ProgressDone, int32(0))
	assert.GreaterOrEqual(t, wsStatus.Msg.Status.ProgressTotal, int32(0))

	// ClearPluginIndex purges index data and resets counts.
	clrRes, err := cfgClient.ClearPluginIndex(ctx, connect.NewRequest(&pb.ClearPluginIndexRequest{Name: "mailidx"}))
	require.NoError(t, err)
	assert.Equal(t, "mailidx", clrRes.Msg.Plugin)
	assert.Equal(t, "urn:blitz:plugins:mailidx", clrRes.Msg.Namespace)

	stAfter, err := cfgClient.GetPluginIndexStatus(ctx, connect.NewRequest(&pb.GetPluginIndexStatusRequest{Name: "mailidx"}))
	require.NoError(t, err)
	assert.False(t, stAfter.Msg.Status.Open)
	assert.Equal(t, int32(0), stAfter.Msg.Status.Docs)
	assert.Equal(t, int32(0), stAfter.Msg.Status.Nodes)

	// Validation & error cases.
	_, err = cfgClient.GetPluginIndexStatus(ctx, connect.NewRequest(&pb.GetPluginIndexStatusRequest{Name: ""}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = cfgClient.GetPluginIndexStatus(ctx, connect.NewRequest(&pb.GetPluginIndexStatusRequest{Name: "missing"}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = cfgClient.ClearPluginIndex(ctx, connect.NewRequest(&pb.ClearPluginIndexRequest{Name: ""}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = cfgClient.ClearPluginIndex(ctx, connect.NewRequest(&pb.ClearPluginIndexRequest{Name: "missing"}))
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	// Error mapping helper covers ErrPluginIndexNotDeclared.
	assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(toAPI(api.ErrPluginIndexNotDeclared)))
}

func assertIndexLeaseStatus(t *testing.T, lease pluginindex.IndexLease, wantStatus int) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, lease.URL+"/v1/search/query", bytes.NewBufferString(`{"query":"hello"}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+lease.Token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, wantStatus, resp.StatusCode)
}

func assertOAuthLeaseStatus(t *testing.T, lease oauth.Lease, wantStatus int) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, lease.URL+"?provider=google", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+lease.Token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, wantStatus, resp.StatusCode)
}

type brokerRevocationEnv struct {
	cfgClient   pb.ConfigServiceClient
	wsClient    pb.WorkspaceServiceClient
	idxBroker   *pluginindex.Broker
	oauthBroker *oauth.TokenBroker
}

func newBrokerRevocationEnv(t *testing.T) brokerRevocationEnv {
	t.Helper()
	cfgDir := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")

	idxMgr := pluginindex.NewManager(pluginindex.Config{BaseDir: filepath.Join(cfgDir, "plugins")})
	idxBroker := pluginindex.NewBroker(idxMgr)
	oauthMgr := oauth.NewManager()
	oauthBroker := oauth.NewTokenBroker(oauthMgr)

	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Dir = cfgDir
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = t.TempDir()
		return engine.Open(ctx, cfg, engine.Options{
			Model:             runtime.NewMockLLM("gemini-3.8-flash"),
			PluginBox:         directTestScriptBox{},
			OAuth:             oauthMgr,
			OAuthBroker:       oauthBroker,
			PluginIndex:       idxMgr,
			PluginIndexBroker: idxBroker,
		})
	}, WithConfigDir(cfgDir), WithOAuth(oauthMgr, oauthBroker), WithPluginIndex(idxMgr, idxBroker))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	return brokerRevocationEnv{
		cfgClient:   pb.NewConfigServiceClient(http.DefaultClient, srv.URL),
		wsClient:    pb.NewWorkspaceServiceClient(http.DefaultClient, srv.URL),
		idxBroker:   idxBroker,
		oauthBroker: oauthBroker,
	}
}

func (e brokerRevocationEnv) issueBoth(t *testing.T, plugin string) (pluginindex.IndexLease, oauth.Lease) {
	t.Helper()
	il, err := e.idxBroker.IssueLease(pluginindex.LeaseRequest{
		Plugin: plugin, AllowSearch: true, AllowRead: true, AllowWrite: true,
	})
	require.NoError(t, err)
	ol, err := e.oauthBroker.IssueLease(plugin, map[string][]string{"google": {"read"}})
	require.NoError(t, err)
	return il, ol
}

// TestPluginBrokerRevocationAndQuotaClamping verifies:
//  1. Hook/MCP-only index_scopes surface across Review, InstalledPlugin, and WorkspacePlugin (PIDX-11, PIDX-14).
//  2. Manifest max_docs > DefaultMaxDocs clamps to DefaultMaxDocs (PIDX-09, PIDX-11).
//  3. Active PluginIndexBroker and OAuth TokenBroker leases are revoked before Close/Purge in
//     ClearPluginIndex, SetPluginEnabled(false), RevokePluginTrust, and RemovePlugin (PLG-52, OAUTH-11, PIDX-12, PIDX-14).
func TestPluginBrokerRevocationAndQuotaClamping(t *testing.T) {
	env := newBrokerRevocationEnv(t)
	wsDir := t.TempDir()
	ctx := context.Background()

	plugSrc := writePluginFixture(t, filepath.Join(t.TempDir(), "mcphook"), map[string]string{
		"plugin.toml": "name = \"mcphook\"\nversion = \"1.0.0\"\n[index]\nsearch = true\nmax_docs = 500000\n",
		"hooks.toml":  "[[stop]]\ncommand = \"echo ok\"\nindex = [\"write\"]\n",
		"mcp.toml":    "[[servers]]\nname = \"idx-mcp\"\nurl = \"https://example.com/mcp\"\nindex = [\"read\"]\n",
	})
	prev, err := env.cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: plugSrc}))
	require.NoError(t, err)
	assert.Equal(t, []string{"read", "write"}, prev.Msg.Review.IndexScopes)

	inst, err := env.cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source: plugSrc, Confirm: true, ExpectedHash: prev.Msg.Review.Hash,
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{"read", "write"}, inst.Msg.Plugin.IndexScopes)

	_, err = env.cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{Name: "mcphook", Hash: prev.Msg.Review.Hash}))
	require.NoError(t, err)

	wsList, err := env.wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
	require.NoError(t, err)
	require.Len(t, wsList.Msg.Plugins, 1)
	assert.Equal(t, []string{"read", "write"}, wsList.Msg.Plugins[0].IndexScopes)

	// Clamped max_docs: 500000 -> DefaultMaxDocs.
	stRes, err := env.cfgClient.GetPluginIndexStatus(ctx, connect.NewRequest(&pb.GetPluginIndexStatusRequest{Name: "mcphook"}))
	require.NoError(t, err)
	assert.Equal(t, int32(pluginindex.DefaultMaxDocs), stRes.Msg.Status.Quotas.MaxDocs)

	actions := []struct {
		name string
		run  func() error
	}{
		{"ClearPluginIndex", func() error {
			_, err := env.cfgClient.ClearPluginIndex(ctx, connect.NewRequest(&pb.ClearPluginIndexRequest{Name: "mcphook"}))
			return err
		}},
		{"SetPluginEnabled(false)", func() error {
			if _, err := env.cfgClient.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{Name: "mcphook", Enabled: false})); err != nil {
				return err
			}
			_, err := env.cfgClient.SetPluginEnabled(ctx, connect.NewRequest(&pb.SetPluginEnabledRequest{Name: "mcphook", Enabled: true}))
			return err
		}},
		{"RevokePluginTrust", func() error {
			_, err := env.cfgClient.RevokePluginTrust(ctx, connect.NewRequest(&pb.RevokePluginTrustRequest{Name: "mcphook"}))
			return err
		}},
		{"RemovePlugin", func() error {
			_, err := env.cfgClient.RemovePlugin(ctx, connect.NewRequest(&pb.RemovePluginRequest{Name: "mcphook"}))
			return err
		}},
	}
	for _, tc := range actions {
		t.Run(tc.name, func(t *testing.T) {
			il, ol := env.issueBoth(t, "mcphook")
			require.NoError(t, tc.run())
			assertIndexLeaseStatus(t, il, http.StatusUnauthorized)
			assertOAuthLeaseStatus(t, ol, http.StatusUnauthorized)
		})
	}
}
