// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func installTestIndexPlugin(t *testing.T, store *plugins.Store, name string) plugins.Installed {
	t.Helper()
	return installTestPluginWithTOML(t, store, name, "name = \""+name+"\"\nversion = \"1.0.0\"\n\n[index]\nsearch = true\ngraph = true\nreason = \"Test plugin index\"\n")
}

func installTestPluginWithTOML(t *testing.T, store *plugins.Store, name, tomlBody string) plugins.Installed {
	t.Helper()
	src := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.MkdirAll(src, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(src, "plugin.toml"), []byte(tomlBody), 0o644))
	st, err := plugins.Fetch(context.Background(), src)
	require.NoError(t, err)
	inst, err := store.Install(st)
	require.NoError(t, err)
	return inst
}

// Implements: PIDX-09, PIDX-10
func TestFederatedSearchAndGraphRouting(t *testing.T) {
	ctx := context.Background()

	w, _ := openTestWith(t, func(c *config.Config) {
		c.Search.Enabled = true
		c.Search.Graph = true
		store := plugins.Default()
		installTestIndexPlugin(t, store, "gmail")
		installTestIndexPlugin(t, store, "slack")
		write(t, c.Tools.WorkspaceDir, "docs/design.md", "# Federated Design\n\nThe aurora sentinel architecture lives here.\n")
		write(t, c.Tools.WorkspaceDir, "pkg/router.go", "package router\n\n// RouteAurora handles federated requests.\nfunc RouteAurora() {}\n")
	})
	waitScanned(t, w, time.Time{})

	wsNS := w.URN().Namespace()
	require.Contains(t, wsNS, "urn:blitz:workspaces:")

	// Verify SearchStatus surfaces Phase from the search index.
	st := w.SearchStatus()
	assert.Equal(t, "idle", st.Phase)

	// Populate plugin indices for gmail and slack.
	mgr := w.PluginIndexManager()
	_, err := mgr.UpsertDocs(ctx, "gmail", []search.PushDoc{
		{
			Source: "inbox",
			Ref:    "msg-101",
			Title:  "Aurora Kickoff",
			Text:   "Discussing aurora sentinel rollout schedule.",
		},
		{
			Source: "sent",
			Ref:    "msg-202",
			Title:  "Sent Aurora Followup",
			Text:   "Sent aurora sentinel summary to leadership.",
		},
	})
	require.NoError(t, err)

	require.NoError(t, mgr.UpsertSubgraph(ctx, "gmail", []graph.EntityDoc{{
		Source: "threads",
		Ref:    "thread-aurora",
		Nodes: []graph.Node{
			{ID: "person:alice", Label: "Alice", Kind: graph.KindPerson},
			{ID: "thread:aurora", Label: "Aurora Rollout", Kind: graph.KindThread},
		},
		Edges: []graph.Edge{
			{SourceID: "person:alice", TargetID: "thread:aurora", Relation: "authored"},
		},
	}}))

	// 1. Default isolation: empty Namespaces / Namespace returns ONLY workspace hits and graph nodes.
	wsRes, err := w.Search(ctx, api.SearchQuery{Text: "aurora"})
	require.NoError(t, err)
	require.NotEmpty(t, wsRes.Hits)
	for _, h := range wsRes.Hits {
		assert.Equal(t, wsNS, h.Namespace)
		assert.Contains(t, h.URN, wsNS+"/")
		assert.NotEqual(t, "msg-101", h.Ref)
	}

	wsGraph, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: "RouteAurora"})
	require.NoError(t, err)
	require.NotEmpty(t, wsGraph.Nodes)
	for _, n := range wsGraph.Nodes {
		assert.Equal(t, wsNS, n.Namespace)
		assert.NotEmpty(t, n.URN)
	}

	// 2. Untrusted plugin rejection (search & graph).
	_, err = w.Search(ctx, api.SearchQuery{
		Text:       "aurora",
		Namespaces: []string{"urn:blitz:plugins:gmail"},
	})
	require.ErrorIs(t, err, ErrPluginNotTrusted)

	_, err = w.QueryGraph(ctx, api.GraphQuery{
		Operation: "overview",
		Namespace: "urn:blitz:plugins:gmail",
	})
	require.ErrorIs(t, err, ErrPluginNotTrusted)

	// Federated query fails if ANY requested plugin is untrusted.
	_, err = w.Search(ctx, api.SearchQuery{
		Text:       "aurora",
		Namespaces: []string{"workspace", "urn:blitz:plugins:gmail"},
	})
	require.ErrorIs(t, err, ErrPluginNotTrusted)

	// 3. Trust gmail -> plugin URN queries succeed.
	require.NoError(t, w.TrustPlugin("gmail", ""))

	gmailRes, err := w.Search(ctx, api.SearchQuery{
		Text:       "aurora",
		Namespaces: []string{"urn:blitz:plugins:gmail"},
	})
	require.NoError(t, err)
	require.Len(t, gmailRes.Hits, 2)
	for _, h := range gmailRes.Hits {
		assert.Equal(t, "urn:blitz:plugins:gmail", h.Namespace)
		assert.Contains(t, h.URN, "urn:blitz:plugins:gmail/")
	}

	// Partition URN filters to the requested source.
	inboxRes, err := w.Search(ctx, api.SearchQuery{
		Text:       "aurora",
		Namespaces: []string{"urn:blitz:plugins:gmail:inbox"},
	})
	require.NoError(t, err)
	require.Len(t, inboxRes.Hits, 1)
	assert.Equal(t, "inbox", inboxRes.Hits[0].Source)
	assert.Equal(t, "msg-101", inboxRes.Hits[0].Ref)

	// Plugin graph queries return URN-tagged nodes.
	pluginGraph, err := w.QueryGraph(ctx, api.GraphQuery{
		Operation: "query",
		Query:     "Alice",
		Namespace: "urn:blitz:plugins:gmail",
	})
	require.NoError(t, err)
	require.Len(t, pluginGraph.Nodes, 2)
	for _, n := range pluginGraph.Nodes {
		assert.Equal(t, "urn:blitz:plugins:gmail", n.Namespace)
		assert.Contains(t, n.URN, "urn:blitz:plugins:gmail/")
	}

	// Default search STILL remains isolated to workspace even after trusting gmail.
	wsOnly, err := w.Search(ctx, api.SearchQuery{Text: "aurora"})
	require.NoError(t, err)
	for _, h := range wsOnly.Hits {
		assert.Equal(t, wsNS, h.Namespace)
	}

	// 4. Multi-namespace RRF fusion combines workspace + gmail hits preserving Namespace and URN.
	fedRes, err := w.Search(ctx, api.SearchQuery{
		Text:       "aurora",
		Namespaces: []string{wsNS, "urn:blitz:plugins:gmail"},
	})
	require.NoError(t, err)
	seenNS := map[string]bool{}
	for _, h := range fedRes.Hits {
		seenNS[h.Namespace] = true
		assert.NotEmpty(t, h.URN)
		assert.Greater(t, h.Score, 0.0)
	}
	assert.True(t, seenNS[wsNS], "federated search must include workspace hits")
	assert.True(t, seenNS["urn:blitz:plugins:gmail"], "federated search must include gmail hits")

	// 5. Invalid and mismatched URN namespaces fail cleanly.
	invalidCases := []struct {
		name string
		ns   string
	}{
		{"malformed urn", "not-a-urn"},
		{"bare plugins collection", "urn:blitz:plugins"},
		{"mismatched workspace urn", "urn:blitz:workspaces:00000000-0000-0000-0000-000000000000"},
		{"unsupported kind", "urn:blitz:runs:11111111-1111-4111-8111-111111111111"},
		{"unknown plugin", "urn:blitz:plugins:nonexistent"},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, serr := w.Search(ctx, api.SearchQuery{Text: "aurora", Namespaces: []string{tc.ns}})
			require.Error(t, serr)
			_, gerr := w.QueryGraph(ctx, api.GraphQuery{Operation: "overview", Namespace: tc.ns})
			require.Error(t, gerr)
		})
	}

	// 6. Trust revocation purges the plugin index and blocks subsequent queries.
	gmailDir, err := mgr.PluginDir("gmail")
	require.NoError(t, err)
	require.DirExists(t, gmailDir)

	require.NoError(t, w.RevokePluginTrust("gmail"))
	_, statErr := os.Stat(gmailDir)
	assert.True(t, os.IsNotExist(statErr), "RevokePluginTrust must purge plugin index dir %s", gmailDir)

	_, err = w.Search(ctx, api.SearchQuery{
		Text:       "aurora",
		Namespaces: []string{"urn:blitz:plugins:gmail"},
	})
	require.ErrorIs(t, err, ErrPluginNotTrusted)
}

// Implements: PIDX-10
func TestFederatedRoutingOrgPolicyDenial(t *testing.T) {
	ctx := context.Background()

	w, _ := openTestWith(t, func(c *config.Config) {
		c.Search.Enabled = true
		c.Search.Graph = true
		store := plugins.Default()
		installTestIndexPlugin(t, store, "crm")
		write(t, c.Tools.WorkspaceDir, "README.md", "Workspace org policy test.\n")
	})
	waitScanned(t, w, time.Time{})
	require.NoError(t, w.TrustPlugin("crm", ""))

	// Disable personal plugins via organization policy.
	off := false
	w.cfgMu.Lock()
	w.cfg.Org = config.OrgLayer{Defaults: "/org", Locked: "/org-locked"}
	w.cfg.Org.Policy.Plugins.Own = &off
	w.cfgMu.Unlock()

	_, err := w.Search(ctx, api.SearchQuery{
		Text:       "policy",
		Namespaces: []string{"urn:blitz:plugins:crm"},
	})
	require.ErrorIs(t, err, ErrPluginOrgDisabled)

	_, err = w.QueryGraph(ctx, api.GraphQuery{
		Operation: "overview",
		Namespace: "urn:blitz:plugins:crm",
	})
	require.ErrorIs(t, err, ErrPluginOrgDisabled)

	// Workspace search continues to work when personal plugins are disabled.
	wsRes, err := w.Search(ctx, api.SearchQuery{Text: "policy"})
	require.NoError(t, err)
	assert.NotEmpty(t, wsRes.Hits)
}

// Implements: PIDX-10
func TestFuseFederatedHitsRRFOrderAndDedup(t *testing.T) {
	t.Parallel()

	wsHit := api.SearchHit{Namespace: "urn:blitz:workspaces:ws-1", URN: "urn:blitz:workspaces:ws-1/files/a.go", Source: "files", Ref: "a.go"}
	pluginHit := api.SearchHit{Namespace: "urn:blitz:plugins:gmail", URN: "urn:blitz:plugins:gmail/inbox/a.go", Source: "inbox", Ref: "a.go"}
	boosted := api.SearchHit{Namespace: "urn:blitz:plugins:slack", URN: "urn:blitz:plugins:slack/c/msg", Source: "c", Ref: "msg"}

	// Same ref in different namespaces does not collide; a hit appearing in two
	// lists gets a summed RRF score and ranks first.
	fused := fuseFederatedHits([][]api.SearchHit{
		{wsHit, boosted},
		{pluginHit, boosted},
	}, 10)
	require.Len(t, fused, 3)
	assert.Equal(t, boosted.URN, fused[0].URN)
	assert.Equal(t, boosted.Namespace, fused[0].Namespace)
	assert.Greater(t, fused[0].Score, fused[1].Score)
}

// Implements: PIDX-10, PIDX-11
func TestPluginIndexManifestEnforcementAndReview(t *testing.T) {
	ctx := context.Background()

	w, _ := openTestWith(t, func(c *config.Config) {
		c.Search.Enabled = true
		c.Search.Graph = true
		store := plugins.Default()
		installTestPluginWithTOML(t, store, "noindex", "name = \"noindex\"\nversion = \"1.0.0\"\n")
		installTestPluginWithTOML(t, store, "searchonly", "name = \"searchonly\"\nversion = \"1.0.0\"\n\n[index]\nsearch = true\nmax_docs = 500\nreason = \"Search local notes\"\n")
	})
	require.NoError(t, w.TrustPlugin("noindex", ""))
	require.NoError(t, w.TrustPlugin("searchonly", ""))

	// Plugin without [index] is rejected even when globally trusted.
	require.ErrorIs(t, w.pluginIndexAllowed("noindex"), ErrPluginIndexNotDeclared)
	_, err := w.Search(ctx, api.SearchQuery{Text: "hello", Namespaces: []string{"urn:blitz:plugins:noindex"}})
	require.ErrorIs(t, err, ErrPluginIndexNotDeclared)
	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview", Namespace: "urn:blitz:plugins:noindex"})
	require.ErrorIs(t, err, ErrPluginIndexNotDeclared)

	// Plugin with only search = true allows search but rejects graph queries.
	require.NoError(t, w.pluginIndexAllowed("searchonly"))
	_, err = w.PluginIndexManager().UpsertDocs(ctx, "searchonly", []search.PushDoc{{
		Source: "notes",
		Ref:    "note-1",
		Title:  "Solstice",
		Text:   "Solstice planning notes.",
	}})
	require.NoError(t, err)
	res, err := w.Search(ctx, api.SearchQuery{Text: "solstice", Namespaces: []string{"urn:blitz:plugins:searchonly"}})
	require.NoError(t, err)
	require.Len(t, res.Hits, 1)

	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview", Namespace: "urn:blitz:plugins:searchonly"})
	require.ErrorIs(t, err, ErrPluginIndexNotDeclared)

	// PluginReview and Plugins() surface Index capabilities and reason.
	rev, err := w.PluginReview("searchonly")
	require.NoError(t, err)
	require.NotNil(t, rev.Index)
	assert.True(t, rev.Index.Search)
	assert.False(t, rev.Index.Graph)
	assert.Equal(t, 500, rev.Index.MaxDocs)
	assert.Equal(t, "Search local notes", rev.Index.Reason)
	assert.Contains(t, rev.Summary, "Index access: search (max_docs: 500) — Search local notes")

	noIdxRev, err := w.PluginReview("noindex")
	require.NoError(t, err)
	assert.Nil(t, noIdxRev.Index)
}

// TestPluginIndexPromptInjection verifies that Available Indexed Plugin
// Namespaces is injected into agent instructions ONLY for globally trusted,
// enabled, allow_agent_tools-permitted plugins declaring active [index]
// capabilities (Implements: PIDX-14).
func TestPluginIndexPromptInjection(t *testing.T) {
	allowTrue := true
	allowFalse := false
	w, _ := openTestWith(t, func(c *config.Config) {
		store := plugins.Default()
		installTestPluginWithTOML(t, store, "gmail", "name = \"gmail\"\nversion = \"1.0.0\"\ndescription = \"Gmail\"\n\n[index]\nsearch = true\ngraph = true\nreason = \"Local Gmail messages & sender relationships\"\n")
		installTestPluginWithTOML(t, store, "notes", "name = \"notes\"\nversion = \"1.0.0\"\ndescription = \"Personal notes\"\n\n[index]\nsearch = true\n")
		installTestPluginWithTOML(t, store, "plain", "name = \"plain\"\nversion = \"1.0.0\"\ndescription = \"No index\"\n")
		_, err := store.SetPreferences("gmail", nil, &allowTrue)
		require.NoError(t, err)
		_, err = store.SetPreferences("notes", nil, &allowFalse)
		require.NoError(t, err)
		_, err = store.SetPreferences("plain", nil, &allowTrue)
		require.NoError(t, err)
	})

	// Before trusting, nothing is advertised.
	assert.NotContains(t, w.pluginInstructions(), "Available Indexed Plugin Namespaces")

	// Trust all three plugins.
	require.NoError(t, w.TrustPlugin("gmail", ""))
	require.NoError(t, w.TrustPlugin("notes", ""))
	require.NoError(t, w.TrustPlugin("plain", ""))

	instr := w.pluginInstructions()
	assert.Contains(t, instr, "## Available Indexed Plugin Namespaces")
	assert.Contains(t, instr, "- urn:blitz:plugins:gmail (search, graph): Local Gmail messages & sender relationships")
	// notes has allow_agent_tools = false; plain has no [index].
	assert.NotContains(t, instr, "urn:blitz:plugins:notes")
	assert.NotContains(t, instr, "urn:blitz:plugins:plain")

	// Enabling allow_agent_tools on notes advertises it (falling back to Description when Reason is empty).
	_, err := w.pluginStoreOrDefault().SetPreferences("notes", nil, &allowTrue)
	require.NoError(t, err)
	instr = w.pluginInstructions()
	assert.Contains(t, instr, "- urn:blitz:plugins:notes (search): Personal notes")

	// Disabling gmail in store removes it immediately.
	require.NoError(t, w.pluginStoreOrDefault().SetEnabled("gmail", false))
	instr = w.pluginInstructions()
	assert.NotContains(t, instr, "urn:blitz:plugins:gmail")
	assert.Contains(t, instr, "urn:blitz:plugins:notes")

	// Org policy disabling personal plugins removes all namespaces.
	off := false
	w.cfgMu.Lock()
	w.cfg.Org = config.OrgLayer{Defaults: "/org", Locked: "/org-locked"}
	w.cfg.Org.Policy.Plugins.Own = &off
	w.cfgMu.Unlock()
	assert.Empty(t, w.pluginInstructions())
}

// TestPluginGraphPartitionIsolation verifies that Workspace.QueryGraph scoped
// to a plugin partition URN (urn:blitz:plugins:<p>:<partition>) confines
// overview, query, neighbors, and path results strictly to that partition
// (Implements: PIDX-10).
func TestPluginGraphPartitionIsolation(t *testing.T) {
	ctx := context.Background()

	w, _ := openTestWith(t, func(c *config.Config) {
		c.Search.Enabled = true
		c.Search.Graph = true
		store := plugins.Default()
		installTestIndexPlugin(t, store, "gmail")
	})
	require.NoError(t, w.TrustPlugin("gmail", ""))

	mgr := w.PluginIndexManager()
	require.NoError(t, mgr.UpsertSubgraph(ctx, "gmail", []graph.EntityDoc{
		{
			Source: "inbox",
			Ref:    "doc-inbox",
			Nodes: []graph.Node{
				{ID: "inbox:alice", Label: "Alice Aurora", Kind: graph.KindPerson},
				{ID: "inbox:msg", Label: "Inbox Aurora Thread", Kind: graph.KindThread},
			},
			Edges: []graph.Edge{
				{SourceID: "inbox:alice", TargetID: "inbox:msg", Relation: "authored"},
			},
		},
		{
			Source: "sent",
			Ref:    "doc-sent",
			Nodes: []graph.Node{
				{ID: "sent:bob", Label: "Bob Aurora", Kind: graph.KindPerson},
				{ID: "sent:msg", Label: "Sent Aurora Thread", Kind: graph.KindThread},
			},
			Edges: []graph.Edge{
				{SourceID: "sent:bob", TargetID: "sent:msg", Relation: "authored"},
			},
		},
	}))

	// Overview scoped to "inbox" only reports inbox counts, hubs, and text.
	ov, err := w.QueryGraph(ctx, api.GraphQuery{
		Operation: "overview",
		Namespace: "urn:blitz:plugins:gmail:inbox",
	})
	require.NoError(t, err)
	require.NotNil(t, ov.Stats)
	assert.Equal(t, 1, ov.Stats.Docs)
	assert.Equal(t, 2, ov.Stats.Nodes)
	assert.Equal(t, 1, ov.Stats.Edges)
	assert.NotContains(t, ov.Text, "Bob Aurora")
	for _, h := range ov.Hubs {
		assert.Contains(t, h.ID, "inbox:")
	}

	// Query scoped to "inbox" returns only inbox nodes and edges.
	qr, err := w.QueryGraph(ctx, api.GraphQuery{
		Operation: "query",
		Query:     "Aurora",
		Namespace: "urn:blitz:plugins:gmail:inbox",
	})
	require.NoError(t, err)
	require.Len(t, qr.Nodes, 2)
	for _, n := range qr.Nodes {
		assert.Equal(t, "inbox", n.Source)
	}
	assert.NotContains(t, qr.Text, "Bob Aurora")

	// Path from inbox node to sent node inside inbox scope finds no path.
	pr, err := w.QueryGraph(ctx, api.GraphQuery{
		Operation: "path",
		Query:     "inbox:alice",
		Target:    "sent:bob",
		Namespace: "urn:blitz:plugins:gmail:inbox",
	})
	require.NoError(t, err)
	assert.Equal(t, "no path found", pr.Summary)
	assert.Empty(t, pr.Nodes)
}
