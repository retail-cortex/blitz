// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Implements: PIDX-09
func TestManagerIsolationAndStorageLayout(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()

	mgr := NewManager(Config{
		BaseDir:  base,
		Governor: indexer.NewGovernor(1),
		Pacer:    indexer.UnthrottledPacer(),
	})
	defer mgr.Close()

	// Lazy opening: neither plugin is open until first read/write.
	assert.False(t, mgr.IsOpen("gmail"))
	assert.False(t, mgr.IsOpen("slack"))

	// Ingest distinct content into two plugins.
	_, err := mgr.UpsertDocs(ctx, "gmail", []search.PushDoc{{
		Source: "messages",
		Ref:    "msg-1",
		Title:  "Alpha Email",
		Text:   "Confidential quarterly forecast for project aurora.",
	}})
	require.NoError(t, err)
	assert.True(t, mgr.IsOpen("gmail"))
	assert.False(t, mgr.IsOpen("slack"))

	_, err = mgr.UpsertDocs(ctx, "slack", []search.PushDoc{{
		Source: "channels",
		Ref:    "chan-1",
		Title:  "Release Channel",
		Text:   "Deploying release candidate zeta to staging.",
	}})
	require.NoError(t, err)
	assert.True(t, mgr.IsOpen("slack"))

	// Verify isolated on-disk paths and 0o700 directory mode.
	for _, name := range []string{"gmail", "slack"} {
		dir, err := mgr.PluginDir(name)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(base, name, "index"), dir)
		info, err := os.Stat(dir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm())
		_, err = os.Stat(filepath.Join(dir, "index.db"))
		require.NoError(t, err)
	}

	// Strict isolation: gmail never sees slack docs and vice versa.
	gmailHits, err := mgr.Search(ctx, "gmail", search.Query{Text: "aurora"})
	require.NoError(t, err)
	require.Len(t, gmailHits, 1)
	assert.Equal(t, "urn:blitz:plugins:gmail", gmailHits[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:gmail/messages/msg-1", gmailHits[0].URN)

	crossHits, err := mgr.Search(ctx, "gmail", search.Query{Text: "zeta"})
	require.NoError(t, err)
	assert.Empty(t, crossHits)

	slackHits, err := mgr.Search(ctx, "slack", search.Query{Text: "zeta"})
	require.NoError(t, err)
	require.Len(t, slackHits, 1)
	assert.Equal(t, "urn:blitz:plugins:slack", slackHits[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:slack/channels/chan-1", slackHits[0].URN)

	// Invalid plugin names are rejected.
	_, err = mgr.PluginDir("../escape")
	require.Error(t, err)
	_, err = mgr.PluginDir("")
	require.Error(t, err)
}

// Implements: PIDX-09
func TestManagerGraphIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mgr := NewManager(Config{
		BaseDir:  t.TempDir(),
		Governor: indexer.NewGovernor(1),
		Pacer:    indexer.UnthrottledPacer(),
	})
	defer mgr.Close()

	require.NoError(t, mgr.UpsertSubgraph(ctx, "gmail", []graph.EntityDoc{{
		Ref: "thread-1",
		Nodes: []graph.Node{
			{ID: "person:alice", Label: "Alice", Kind: graph.KindPerson},
			{ID: "thread:t1", Label: "Aurora Thread", Kind: graph.KindThread},
		},
		Edges: []graph.Edge{{SourceID: "person:alice", TargetID: "thread:t1", Relation: "started"}},
	}}))
	require.NoError(t, mgr.WithGraph(ctx, "gmail", func(g *graph.Index) error {
		assert.Equal(t, 2, g.Stats().Nodes)
		return nil
	}))
	require.NoError(t, mgr.WithGraph(ctx, "slack", func(g *graph.Index) error {
		assert.Equal(t, 0, g.Stats().Nodes)
		return nil
	}))
	require.NoError(t, mgr.DeleteSubgraphDocs(ctx, "gmail", []string{"thread-1"}))
	require.NoError(t, mgr.WithGraph(ctx, "gmail", func(g *graph.Index) error {
		assert.Equal(t, 0, g.Stats().Nodes)
		return nil
	}))
}

// Implements: PIDX-09
func TestManagerQuotas(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mgr := NewManager(Config{
		BaseDir: t.TempDir(),
		Pacer:   indexer.UnthrottledPacer(),
		Quotas: Quotas{
			MaxDocs:     2,
			MaxNodes:    2,
			MaxEdges:    1,
			MaxDocBytes: 64,
		},
	})
	defer mgr.Close()

	// Doc byte cap enforced.
	_, err := mgr.UpsertDocs(ctx, "p1", []search.PushDoc{{
		Ref:  "too-big",
		Text: string(make([]byte, 65)),
	}})
	require.ErrorIs(t, err, search.ErrDocTooLarge)

	// Doc count cap enforced.
	_, err = mgr.UpsertDocs(ctx, "p1", []search.PushDoc{
		{Ref: "d1", Text: "one"},
		{Ref: "d2", Text: "two"},
	})
	require.NoError(t, err)
	_, err = mgr.UpsertDocs(ctx, "p1", []search.PushDoc{{Ref: "d3", Text: "three"}})
	require.ErrorIs(t, err, search.ErrQuotaExceeded)

	// Node/edge quotas enforced.
	require.NoError(t, mgr.UpsertSubgraph(ctx, "p1", []graph.EntityDoc{{
		Ref: "g1",
		Nodes: []graph.Node{
			{ID: "a", Kind: graph.KindEntity},
			{ID: "b", Kind: graph.KindEntity},
		},
		Edges: []graph.Edge{{SourceID: "a", TargetID: "b", Relation: "links_to"}},
	}}))
	err = mgr.UpsertSubgraph(ctx, "p1", []graph.EntityDoc{{
		Ref:   "g2",
		Nodes: []graph.Node{{ID: "c", Kind: graph.KindEntity}},
	}})
	require.ErrorIs(t, err, graph.ErrQuotaExceeded)

	// SetQuotas short-circuits without closing open handle when quotas are unchanged.
	require.NoError(t, mgr.SetQuotas("p1", Quotas{MaxDocs: 5, MaxNodes: 5, MaxEdges: 5, MaxDocBytes: 1024}))
	_, err = mgr.UpsertDocs(ctx, "p1", []search.PushDoc{{Ref: "d3", Text: "three"}})
	require.NoError(t, err)
	assert.True(t, mgr.IsOpen("p1"))

	require.NoError(t, mgr.SetQuotas("p1", Quotas{MaxDocs: 5, MaxNodes: 5, MaxEdges: 5, MaxDocBytes: 1024}))
	assert.True(t, mgr.IsOpen("p1"), "unchanged SetQuotas must not close open handle")

	require.NoError(t, mgr.SetQuotas("p1", Quotas{MaxDocs: 6, MaxNodes: 5, MaxEdges: 5, MaxDocBytes: 1024}))
	assert.False(t, mgr.IsOpen("p1"), "changed SetQuotas must close open handle so next access reopens with new limits")
}

// Implements: PIDX-09, PIDX-11
func TestEffectiveMaxDocsClamping(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		requested int
		want      int
	}{
		{"negative uses default", -1, DefaultMaxDocs},
		{"zero uses default", 0, DefaultMaxDocs},
		{"tighter manifest limit preserved", 2500, 2500},
		{"equal to default preserved", DefaultMaxDocs, DefaultMaxDocs},
		{"above default clamped", DefaultMaxDocs + 50000, DefaultMaxDocs},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, EffectiveMaxDocs(tc.requested))
		})
	}
}

// Implements: PIDX-09
func TestManagerLifecycleClosePurgeAndIdleEviction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	base := t.TempDir()

	var clockMu sync.Mutex
	curTime := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}

	mgr := NewManager(Config{
		BaseDir: base,
		Pacer:   indexer.UnthrottledPacer(),
		IdleTTL: 2 * time.Minute,
		Now:     nowFn,
	})
	defer mgr.Close()

	_, err := mgr.UpsertDocs(ctx, "jira", []search.PushDoc{{
		Source: "issues",
		Ref:    "BLITZ-42",
		Title:  "Add plugin index",
		Text:   "Isolate plugin indexes outside workspaces.",
	}})
	require.NoError(t, err)
	assert.True(t, mgr.IsOpen("jira"))

	// Not idle yet at +1m.
	clockMu.Lock()
	curTime = curTime.Add(1 * time.Minute)
	clockMu.Unlock()
	assert.Equal(t, 0, mgr.EvictIdle())
	assert.True(t, mgr.IsOpen("jira"))

	// Idle past 2m TTL -> EvictIdle closes handle while preserving data on disk.
	clockMu.Lock()
	curTime = curTime.Add(2 * time.Minute)
	clockMu.Unlock()
	assert.Equal(t, 1, mgr.EvictIdle())
	assert.False(t, mgr.IsOpen("jira"))

	// Reading reopens lazily and finds persisted data.
	hits, err := mgr.Search(ctx, "jira", search.Query{Text: "workspaces"})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.True(t, mgr.IsOpen("jira"))

	// ClosePlugin releases handle without deleting files.
	require.NoError(t, mgr.ClosePlugin("jira"))
	assert.False(t, mgr.IsOpen("jira"))
	dir, err := mgr.PluginDir("jira")
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "index.db"))
	require.NoError(t, err)

	// Status reports counts cleanly.
	st, err := mgr.Status(ctx, "jira")
	require.NoError(t, err)
	assert.Equal(t, 1, st.Docs)
	assert.Equal(t, "urn:blitz:plugins:jira", st.Namespace)

	// PurgePlugin closes handles and removes <baseDir>/jira/index/.
	require.NoError(t, mgr.PurgePlugin("jira"))
	assert.False(t, mgr.IsOpen("jira"))
	_, err = os.Stat(dir)
	assert.True(t, os.IsNotExist(err))

	// After Close(), operations fail with ErrManagerClosed.
	require.NoError(t, mgr.Close())
	_, err = mgr.Search(ctx, "jira", search.Query{Text: "workspaces"})
	require.ErrorIs(t, err, ErrManagerClosed)
}

// Implements: PIDX-09
func TestManagerConcurrentAccessAndPurgeRace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	mgr := NewManager(Config{
		BaseDir:  t.TempDir(),
		Governor: indexer.NewGovernor(2),
		Pacer:    indexer.UnthrottledPacer(),
	})
	defer mgr.Close()

	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			plugin := fmt.Sprintf("plug-%d", worker%2)
			for i := range 8 {
				ref := fmt.Sprintf("w%d-doc-%d", worker, i)
				_, err := mgr.UpsertDocs(ctx, plugin, []search.PushDoc{{
					Source: "items",
					Ref:    ref,
					Text:   fmt.Sprintf("concurrent payload %d %d", worker, i),
				}})
				assert.NoError(t, err)

				err = mgr.UpsertSubgraph(ctx, plugin, []graph.EntityDoc{{
					Ref:   ref,
					Nodes: []graph.Node{{ID: ref, Label: ref, Kind: graph.KindRecord}},
				}})
				assert.NoError(t, err)

				_, err = mgr.Search(ctx, plugin, search.Query{Text: "payload"})
				assert.NoError(t, err)

				if i == 4 && worker == 0 {
					assert.NoError(t, mgr.ClosePlugin(plugin))
				}
			}
		}(w)
	}
	wg.Wait()

	// Concurrent purge and read/write on the same plugin serialize cleanly.
	var pwg sync.WaitGroup
	pwg.Add(2)
	go func() {
		defer pwg.Done()
		assert.NoError(t, mgr.PurgePlugin("plug-0"))
	}()
	go func() {
		defer pwg.Done()
		_, _ = mgr.Search(ctx, "plug-0", search.Query{Text: "payload"})
	}()
	pwg.Wait()
}
