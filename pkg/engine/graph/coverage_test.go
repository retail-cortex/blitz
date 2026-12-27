// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSubgraphHelpersAndEdgeCases exercises URN qualification edge cases,
// ref/node/edge validation, duplicate node folding, explicit hashes, empty
// inputs, cancellation, paced multi-batch writes/deletes, and closed-DB errors
// (Implements: PIDX-08, PIDX-15).
func TestSubgraphHelpersAndEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("URN qualification and helper boundaries", func(t *testing.T) {
		t.Parallel()
		plain, err := Open(t.TempDir(), nil)
		require.NoError(t, err)
		defer plain.Close()
		assert.Equal(t, "", plain.nodeURN(Node{ID: "a"}))
		assert.Equal(t, "a", plain.qualifyNodeID("a"))

		nsIdx, err := Open(t.TempDir(), nil, WithNamespace("urn:blitz:plugins:gmail"))
		require.NoError(t, err)
		defer nsIdx.Close()

		assert.Equal(t, "urn:blitz:plugins:gmail:extra", nsIdx.nodeURN(Node{ID: "urn:blitz:plugins:gmail:extra"}))
		assert.Equal(t, "urn:blitz:plugins:gmail:part/x", nsIdx.qualifyNodeID("urn:blitz:plugins:gmail:part/x"))
		assert.Equal(t, "urn:blitz:plugins:gmail/x", nsIdx.qualifyNodeID("urn:blitz:plugins:gmail/x"))
		assert.Equal(t, "urn:blitz:plugins:gmail", qualifyWithNamespace("urn:blitz:plugins:gmail", "///"))
		assert.Equal(t, "urn:blitz:plugins:gmail/a/b", qualifyWithNamespace("urn:blitz:plugins:gmail", "a//b"))
	})

	t.Run("validation errors table", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, WithNamespace("urn:blitz:plugins:v"))
		require.NoError(t, err)
		defer idx.Close()

		tooManyNodes := make([]Node, maxNodesPerDoc+1)
		for i := range tooManyNodes {
			tooManyNodes[i] = Node{ID: fmt.Sprintf("n-%d", i), Kind: KindEntity}
		}
		tooManyEdges := make([]Edge, maxEdgesPerDoc+1)
		for i := range tooManyEdges {
			tooManyEdges[i] = Edge{SourceID: "a", TargetID: "b", Relation: "links_to"}
		}

		cases := []struct {
			name    string
			rec     EntityDoc
			wantErr error
		}{
			{"control char in ref", EntityDoc{Ref: "bad\x00ref"}, ErrInvalidRef},
			{"too many nodes in doc", EntityDoc{Ref: "big-n", Nodes: tooManyNodes}, ErrQuotaExceeded},
			{"too many edges in doc", EntityDoc{Ref: "big-e", Nodes: []Node{{ID: "a", Kind: KindEntity}}, Edges: tooManyEdges}, ErrQuotaExceeded},
			{"empty edge endpoint", EntityDoc{Ref: "bad-e", Nodes: []Node{{ID: "a", Kind: KindEntity}}, Edges: []Edge{{SourceID: "", TargetID: "a", Relation: "links_to"}}}, ErrInvalidNode},
			{"invalid edge confidence", EntityDoc{Ref: "bad-c", Nodes: []Node{{ID: "a", Kind: KindEntity}}, Edges: []Edge{{SourceID: "a", TargetID: "a", Relation: "links_to", Confidence: "BOGUS"}}}, ErrInvalidRelation},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				require.ErrorIs(t, idx.UpsertSubgraph(ctx, []EntityDoc{tc.rec}), tc.wantErr)
			})
		}
	})

	t.Run("default node kind, duplicate node dedup, explicit hash, empty & canceled calls", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil,
			WithNamespace("urn:blitz:plugins:dedup"),
			WithPacer(indexer.NewPacer(0, 0)),
		)
		require.NoError(t, err)
		defer idx.Close()

		require.NoError(t, idx.UpsertSubgraph(ctx, nil))
		require.NoError(t, idx.DeleteSubgraphDocs(ctx, nil))

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		require.ErrorIs(t, idx.UpsertSubgraph(canceled, []EntityDoc{{Ref: "r"}}), context.Canceled)
		require.ErrorIs(t, idx.DeleteSubgraphDocs(canceled, []string{"r"}), context.Canceled)
		require.ErrorIs(t, idx.PurgeNamespace(canceled), context.Canceled)

		// Empty Kind defaults to KindEntity; duplicate ID overwrites cleanly; explicit Hash kept.
		require.NoError(t, idx.UpsertSubgraph(ctx, []EntityDoc{{
			Ref:  "d1",
			Hash: "explicit-hash-v1",
			Nodes: []Node{
				{ID: "x", Label: "First"},
				{ID: "x", Label: "Updated"},
			},
		}}))
		nodes, err := idx.SearchNodes(ctx, "Updated", 10)
		require.NoError(t, err)
		require.Len(t, nodes, 1)
		assert.Equal(t, KindEntity, nodes[0].Kind)

		// Multi-batch (> syncBatchSize) UpsertSubgraph and DeleteSubgraphDocs cover pacer yield.
		recs := make([]EntityDoc, syncBatchSize+3)
		refs := make([]string, syncBatchSize+3)
		for i := range recs {
			ref := fmt.Sprintf("batch-%03d", i)
			refs[i] = ref
			recs[i] = EntityDoc{
				Ref:   ref,
				Nodes: []Node{{ID: ref, Label: ref, Kind: KindRecord}},
			}
		}
		require.NoError(t, idx.UpsertSubgraph(ctx, recs))
		require.NoError(t, idx.DeleteSubgraphDocs(ctx, refs))
	})

	t.Run("canceled context mid-batch in runPacedBatchesLocked", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, WithPacer(indexer.NewPacer(0, 0)))
		require.NoError(t, err)
		defer idx.Close()

		cctx, cancel := context.WithCancel(ctx)
		idx.syncMu.Lock()
		err = idx.runPacedBatchesLocked(cctx, syncBatchSize*2, func(start, _ int) error {
			cancel()
			return nil
		})
		idx.syncMu.Unlock()
		require.ErrorIs(t, err, context.Canceled)
	})
}

// TestRootsAndMigrationEdgeCases exercises external root matching boundaries,
// canonicalWorkspaceDir(""), and schema migration namespace mismatch/backfill
// (Implements: PIDX-05, PIDX-08, PIDX-15).
func TestRootsAndMigrationEdgeCases(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("roots helper boundaries", func(t *testing.T) {
		t.Parallel()
		assert.Equal(t, "", canonicalWorkspaceDir(""))
		assert.False(t, matchExtPrefix("/a/b", ""))
		assert.True(t, matchExtPrefix("/ext/root", "/ext/root"))
		assert.False(t, hasExactExtRoot("", []string{"/ext"}))
		assert.True(t, hasExactExtRoot("/ext/root", []string{"", "/", "/ext/root"}))
		assert.Equal(t, "", extRootFromID("no-colon"))
		assert.Equal(t, "", extRootFromID("sym:ext:missing-sep"))
	})

	t.Run("migrate backfills missing workspace_dir and namespace, rebuilds on namespace change", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()

		// Open without workspace_dir or namespace first.
		g1, err := Open(dir, nil)
		require.NoError(t, err)
		require.NoError(t, g1.UpsertSubgraph(ctx, []EntityDoc{{
			Ref:   "r1",
			Nodes: []Node{{ID: "n1", Label: "One", Kind: KindEntity}},
		}}))
		require.NoError(t, g1.Close())

		// Reopen with workspace_dir and namespace -> backfills both meta rows without dropping data.
		wsDir := t.TempDir()
		g2, err := Open(dir, nil, WithWorkspaceDir(wsDir), WithNamespace("urn:blitz:plugins:alpha"))
		require.NoError(t, err)
		assert.Equal(t, 1, g2.Stats().Nodes)
		require.NoError(t, g2.Close())

		// Reopen with a different namespace -> triggers clean rebuild.
		g3, err := Open(dir, nil, WithWorkspaceDir(wsDir), WithNamespace("urn:blitz:plugins:beta"))
		require.NoError(t, err)
		defer g3.Close()
		assert.Equal(t, 0, g3.Stats().Nodes)
	})
}

// TestSyncPacingAndLargeClusterPersist exercises >512-byte docs in Sync/PutDoc,
// multi-batch drop pausing/cancellation/pacing, and chunked cluster persistence
// across > clusterPersistBatch nodes (Implements: PIDX-05, PIDX-06, PIDX-15).
func TestSyncPacingAndLargeClusterPersist(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("Sync and PutDoc with >512 byte text, multi-batch drop pause and pacer yield", func(t *testing.T) {
		t.Parallel()
		var paused atomic.Bool
		var dropCalls atomic.Int32
		idx, err := Open(t.TempDir(), nil,
			WithPacer(indexer.NewPacer(0, 0)),
			WithPaused(func() bool {
				if paused.Load() {
					return dropCalls.Add(1) >= 2
				}
				return false
			}),
		)
		require.NoError(t, err)
		defer idx.Close()

		longComment := "// " + strings.Repeat("alpha ", 120) + "\n"
		docs := make([]DocInput, syncBatchSize+5)
		for i := range docs {
			docs[i] = DocInput{
				Source: "files",
				Ref:    fmt.Sprintf("pkg/f%03d.go", i),
				Text:   fmt.Sprintf("%spackage p\nfunc Fn%d() {}\n", longComment, i),
				Hash:   fmt.Sprintf("h-%d", i),
			}
		}
		require.NoError(t, idx.Sync(ctx, docs))

		// PutDoc with >512 byte text.
		require.NoError(t, idx.PutDoc(ctx, DocInput{
			Source: "files",
			Ref:    "pkg/extra.go",
			Text:   longComment + "package p\nfunc Extra() {}\n",
			Hash:   "h-extra",
		}))

		// Pause mid-way through dropping > syncBatchSize docs.
		paused.Store(true)
		require.NoError(t, idx.Sync(ctx, nil))
		assert.True(t, idx.isClustersDirty())

		// Unpause and finish dropping all docs -> exercises empty-graph persistClusters!
		paused.Store(false)
		require.NoError(t, idx.Sync(ctx, nil))
		assert.Equal(t, 0, idx.Stats().Nodes)
		assert.False(t, idx.isClustersDirty())
	})

	t.Run("persistClusters chunks > clusterPersistBatch nodes with pacer and pause", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil,
			WithNamespace("urn:blitz:plugins:big"),
			WithPacer(indexer.NewPacer(0, 0)),
			WithMaxNodes(clusterPersistBatch+100),
		)
		require.NoError(t, err)
		defer idx.Close()

		const nNodes = clusterPersistBatch + 20
		nodes := make([]Node, nNodes)
		for i := range nodes {
			nodes[i] = Node{ID: fmt.Sprintf("n-%04d", i), Label: fmt.Sprintf("Node %d", i), Kind: KindRecord}
		}
		require.NoError(t, idx.UpsertSubgraph(ctx, []EntityDoc{
			{Ref: "chunk-a", Nodes: nodes[:260]},
			{Ref: "chunk-b", Nodes: nodes[260:]},
		}))

		// Force recluster across > clusterPersistBatch nodes.
		idx.syncMu.Lock()
		err = idx.reclusterWithPauseLocked(ctx, true, nil)
		idx.syncMu.Unlock()
		require.NoError(t, err)
		assert.Equal(t, nNodes, idx.Stats().Nodes)

		// Pause during persistClusters returns errPaused and leaves snap invalidated.
		idx.syncMu.Lock()
		g, lerr := idx.loadSnapshot(ctx)
		require.NoError(t, lerr)
		perr := idx.persistClusters(ctx, g, func() bool { return true })
		idx.syncMu.Unlock()
		require.ErrorIs(t, perr, errPaused)

		// Canceled context during paced persistClusters returns context.Canceled.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		idx.syncMu.Lock()
		perr = idx.persistClusters(cctx, g, nil)
		idx.syncMu.Unlock()
		require.ErrorIs(t, perr, context.Canceled)
	})
}

// TestStoreAndSnapshotSQLErrorPaths verifies clean error propagation across
// store.go, subgraph.go, and snapshot.go when the SQLite database is closed or
// missing expected tables (Implements: PIDX-05, PIDX-06, PIDX-08, PIDX-15).
func TestStoreAndSnapshotSQLErrorPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("closed database returns errors across write, read, and snapshot methods", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil)
		require.NoError(t, err)
		require.NoError(t, idx.Close())

		assert.Error(t, idx.Sync(ctx, []DocInput{{Source: "files", Ref: "a.go", Text: "package a"}}))
		assert.Error(t, idx.PutDoc(ctx, DocInput{Source: "files", Ref: "a.go", Text: "package a"}))
		assert.Error(t, idx.DropDoc(ctx, "files", "a.go"))
		assert.Error(t, idx.UpsertSubgraph(ctx, []EntityDoc{{Ref: "r1", Nodes: []Node{{ID: "a", Kind: KindEntity}}}}))
		assert.Error(t, idx.DeleteSubgraphDocs(ctx, []string{"r1"}))
		assert.Error(t, idx.PurgeNamespace(ctx))
		assert.Error(t, idx.cleanupOrphanFileStubs(ctx))
		assert.Error(t, idx.purgeRemovedExternalRoots())
		_, err = idx.SearchNodes(ctx, "alpha", 5)
		assert.Error(t, err)
		_, err = idx.loadSnapshot(ctx)
		assert.Error(t, err)
		assert.Error(t, idx.persistClusters(ctx, newMemGraph(), nil))
		g := newMemGraph()
		g.nodes["a"] = Node{ID: "a"}
		assert.Error(t, idx.persistClusters(ctx, g, nil))
		assert.Error(t, idx.migrate())
	})

	t.Run("missing individual tables exercise SQL error guards cleanly", func(t *testing.T) {
		t.Parallel()
		tables := []string{"nodes", "edges", "nodes_fts", "communities", "graph_docs", "meta"}
		for _, dropTbl := range tables {
			t.Run("drop "+dropTbl, func(t *testing.T) {
				t.Parallel()
				idx, err := Open(t.TempDir(), nil, WithExternalRoots([]string{"/ext/one"}))
				require.NoError(t, err)
				defer idx.Close()

				// Seed one normal doc and one external doc so purge/delete/load exercise loops.
				require.NoError(t, idx.PutDoc(ctx, DocInput{
					Source: "files",
					Ref:    "pkg/a.go",
					Text:   "package a\nfunc AlphaFunc() {}\n",
					Hash:   "h1",
				}))
				require.NoError(t, idx.PutDoc(ctx, DocInput{
					Source:  "files",
					Ref:     "/ext/one/b.go",
					RootDir: "/ext/one",
					RelPath: "b.go",
					Text:    "package b\nfunc BetaFunc() {}\n",
					Hash:    "h2",
				}))
				idx.extRoots = nil // cause purgeRemovedExternalRoots to target /ext/one/b.go

				_, err = idx.db.Exec(`DROP TABLE ` + dropTbl)
				require.NoError(t, err)

				// Exercise read/write/snapshot/purge paths; every call must return an error or safe empty snapshot without panicking.
				idx.ReleaseMemory()
				_ = idx.ensureSnap()
				_, _ = idx.loadSnapshot(ctx)
				_ = idx.Sync(ctx, []DocInput{{Source: "files", Ref: "pkg/c.go", Text: "package c\nfunc GammaFunc() {}\n", Hash: "h3"}})
				_ = idx.PutDoc(ctx, DocInput{Source: "files", Ref: "pkg/c.go", Text: "package c\nfunc GammaFunc() {}\n", Hash: "h3"})
				_ = idx.DropDoc(ctx, "files", "pkg/a.go")
				_ = idx.UpsertSubgraph(ctx, []EntityDoc{{Ref: "s1", Nodes: []Node{{ID: "x", Kind: KindEntity}}}})
				_ = idx.DeleteSubgraphDocs(ctx, []string{"pkg/a.go"})
				_ = idx.PurgeNamespace(ctx)
				_ = idx.purgeRemovedExternalRoots()
				_ = idx.cleanupOrphanFileStubs(ctx)
				_, _ = idx.SearchNodes(ctx, "AlphaFunc", 5)

				g := newMemGraph()
				g.nodes["x"] = Node{ID: "x", Community: 0, Degree: 1}
				g.communities[0] = Community{ID: 0, Label: "c0", Size: 1}
				_ = idx.persistClusters(ctx, newMemGraph(), nil)
				_ = idx.persistClusters(ctx, g, nil)
			})
		}
	})

	t.Run("SQLite triggers exercise individual Exec error branches", func(t *testing.T) {
		t.Parallel()

		newSeeded := func(t *testing.T) *Index {
			t.Helper()
			idx, err := Open(t.TempDir(), nil, WithExternalRoots([]string{"/ext/one"}))
			require.NoError(t, err)
			t.Cleanup(func() { _ = idx.Close() })
			require.NoError(t, idx.PutDoc(ctx, DocInput{
				Source: "files",
				Ref:    "pkg/a.go",
				Text:   "package a\nfunc Alpha() {}\n",
				Hash:   "h1",
			}))
			require.NoError(t, idx.PutDoc(ctx, DocInput{
				Source:  "files",
				Ref:     "/ext/one/b.go",
				RootDir: "/ext/one",
				RelPath: "b.go",
				Text:    "package b\nfunc Beta() {}\n",
				Hash:    "h2",
			}))
			return idx
		}

		// Trigger on INSERT INTO nodes covers insertDocTxWithStmts, Sync, and UpsertSubgraph errors.
		g1 := newSeeded(t)
		_, err := g1.db.Exec(`CREATE TRIGGER t_ins_nodes BEFORE INSERT ON nodes BEGIN SELECT RAISE(ABORT, 'ins_nodes'); END`)
		require.NoError(t, err)
		assert.Error(t, g1.Sync(ctx, []DocInput{{Source: "files", Ref: "pkg/c.go", Text: "package c\nfunc C() {}\n", Hash: "h3"}}))
		assert.Error(t, g1.UpsertSubgraph(ctx, []EntityDoc{{Ref: "s1", Nodes: []Node{{ID: "x", Kind: KindEntity}}}}))

		// Trigger on UPDATE nodes covers insertDocTxWithStmts update + persistClusterChunk errors.
		g2 := newSeeded(t)
		_, err = g2.db.Exec(`CREATE TRIGGER t_upd_nodes BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT, 'upd_nodes'); END`)
		require.NoError(t, err)
		assert.Error(t, g2.PutDoc(ctx, DocInput{Source: "files", Ref: "pkg/c.go", Text: "package c\nfunc C() {}\n", Hash: "h3"}))
		// Duplicate node insert across two docs triggers selNodeRowID hit -> updNode error.
		_, err = g2.db.Exec(`DROP TRIGGER t_upd_nodes`)
		require.NoError(t, err)
		require.NoError(t, g2.UpsertSubgraph(ctx, []EntityDoc{{Ref: "d1", Nodes: []Node{{ID: "shared", Kind: KindEntity}}}}))
		_, err = g2.db.Exec(`CREATE TRIGGER t_upd_nodes BEFORE UPDATE ON nodes BEGIN SELECT RAISE(ABORT, 'upd_nodes'); END`)
		require.NoError(t, err)
		assert.Error(t, g2.UpsertSubgraph(ctx, []EntityDoc{{Ref: "d2", Nodes: []Node{{ID: "shared", Label: "Updated", Kind: KindEntity}}}}))

		// Trigger on INSERT INTO edges covers insertDocTxWithStmts edge error.
		g3 := newSeeded(t)
		_, err = g3.db.Exec(`CREATE TRIGGER t_ins_edges BEFORE INSERT ON edges BEGIN SELECT RAISE(ABORT, 'ins_edges'); END`)
		require.NoError(t, err)
		assert.Error(t, g3.UpsertSubgraph(ctx, []EntityDoc{{
			Ref:   "e1",
			Nodes: []Node{{ID: "a", Kind: KindEntity}, {ID: "b", Kind: KindEntity}},
			Edges: []Edge{{SourceID: "a", TargetID: "b", Relation: "links_to"}},
		}}))

		// Trigger on INSERT INTO graph_docs covers insertDocTxWithStmts putDoc error.
		g4 := newSeeded(t)
		_, err = g4.db.Exec(`CREATE TRIGGER t_ins_docs BEFORE INSERT ON graph_docs BEGIN SELECT RAISE(ABORT, 'ins_docs'); END`)
		require.NoError(t, err)
		assert.Error(t, g4.UpsertSubgraph(ctx, []EntityDoc{{Ref: "d1", Nodes: []Node{{ID: "a", Kind: KindEntity}}}}))

		// Trigger on DELETE FROM nodes covers deleteNodesByRowIDsTx delNode error.
		g5 := newSeeded(t)
		_, err = g5.db.Exec(`CREATE TRIGGER t_del_nodes BEFORE DELETE ON nodes BEGIN SELECT RAISE(ABORT, 'del_nodes'); END`)
		require.NoError(t, err)
		assert.Error(t, g5.DropDoc(ctx, "files", "pkg/a.go"))

		// Trigger on INSERT INTO communities covers persistClusterChunk insComm error.
		g6 := newSeeded(t)
		_, err = g6.db.Exec(`CREATE TRIGGER t_ins_comm BEFORE INSERT ON communities BEGIN SELECT RAISE(ABORT, 'ins_comm'); END`)
		require.NoError(t, err)
		assert.Error(t, g6.PutDoc(ctx, DocInput{Source: "files", Ref: "pkg/c.go", Text: "package c\nfunc C() {}\n", Hash: "h3"}))

		// Trigger on UPDATE meta covers setClustersDirtyTx errors in Sync/PutDoc/DropDoc/migrate.
		g7 := newSeeded(t)
		_, err = g7.db.Exec(`CREATE TRIGGER t_upd_meta BEFORE UPDATE ON meta BEGIN SELECT RAISE(ABORT, 'upd_meta'); END`)
		require.NoError(t, err)
		assert.Error(t, g7.Sync(ctx, []DocInput{{Source: "files", Ref: "pkg/c.go", Text: "package c\nfunc C() {}\n", Hash: "h3"}}))
		assert.Error(t, g7.UpsertSubgraph(ctx, []EntityDoc{{Ref: "d1", Nodes: []Node{{ID: "a", Kind: KindEntity}}}}))

		// Trigger on DELETE FROM graph_docs and edges covers purgeRemovedExternalRoots errors.
		g8 := newSeeded(t)
		g8.extRoots = nil
		_, err = g8.db.Exec(`CREATE TRIGGER t_del_docs BEFORE DELETE ON graph_docs BEGIN SELECT RAISE(ABORT, 'del_docs'); END`)
		require.NoError(t, err)
		assert.Error(t, g8.purgeRemovedExternalRoots())

		g9 := newSeeded(t)
		g9.extRoots = nil
		_, err = g9.db.Exec(`CREATE TRIGGER t_del_edges BEFORE DELETE ON edges BEGIN SELECT RAISE(ABORT, 'del_edges'); END`)
		require.NoError(t, err)
		assert.Error(t, g9.purgeRemovedExternalRoots())
	})

	t.Run("Open migrate failure, lazy Read >512 bytes, non-URN namespace, pacer cancel, and filtered communities", func(t *testing.T) {
		t.Parallel()

		// Open fails migrate when graph.db is a directory.
		badDir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(badDir, "graph.db"), 0o700))
		_, err := Open(badDir, nil)
		require.Error(t, err)

		// Non-URN namespace covers strings.HasPrefix(id, ns+"/") paths in nodeURN & qualifyNodeID.
		rawNS, err := Open(t.TempDir(), nil, WithNamespace("plain-ns"))
		require.NoError(t, err)
		defer rawNS.Close()
		assert.Equal(t, "plain-ns/item", rawNS.nodeURN(Node{ID: "plain-ns/item"}))
		assert.Equal(t, "plain-ns/item", rawNS.qualifyNodeID("plain-ns/item"))

		// Lazy Read returning >512 bytes in Sync.
		gRead, err := Open(t.TempDir(), nil)
		require.NoError(t, err)
		defer gRead.Close()
		require.NoError(t, gRead.Sync(ctx, []DocInput{{
			Source: "files",
			Ref:    "pkg/lazy.go",
			Hash:   "h-lazy",
			Read: func() (string, error) {
				return "// " + strings.Repeat("lazy ", 120) + "\npackage lazy\nfunc LazyFn() {}\n", nil
			},
		}}))
		assert.Greater(t, gRead.Stats().Nodes, 0)

		// Sync with canceled context during drop, put, and pacer yield.
		gCancel, err := Open(t.TempDir(), nil, WithPacer(indexer.NewPacer(0, 50*time.Millisecond)))
		require.NoError(t, err)
		defer gCancel.Close()
		many := make([]DocInput, syncBatchSize+5)
		for i := range many {
			many[i] = DocInput{Source: "files", Ref: fmt.Sprintf("p/f%03d.go", i), Text: fmt.Sprintf("package p\nfunc F%d() {}\n", i), Hash: fmt.Sprintf("h%d", i)}
		}
		// Short deadline cancels during pacer cooldown between batches on Put.
		shortPutCtx, cancelPut := context.WithTimeout(ctx, 5*time.Millisecond)
		defer cancelPut()
		_ = gCancel.Sync(shortPutCtx, many)

		// Seed full list cleanly, then cancel during Drop pacer cooldown.
		gCancel2, err := Open(t.TempDir(), nil, WithPacer(indexer.UnthrottledPacer()))
		require.NoError(t, err)
		defer gCancel2.Close()
		require.NoError(t, gCancel2.Sync(ctx, many))
		gCancel2.pacer = indexer.NewPacer(0, 50*time.Millisecond)
		shortDropCtx, cancelDrop := context.WithTimeout(ctx, 5*time.Millisecond)
		defer cancelDrop()
		_ = gCancel2.Sync(shortDropCtx, nil)

		// Canceled context before Sync doc loop.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		require.ErrorIs(t, gCancel2.Sync(cctx, many), context.Canceled)

		// Sync with clusters_dirty=1 and no doc diffs hits reclusterLocked error path when DB lacks nodes table.
		gDirty, err := Open(t.TempDir(), nil)
		require.NoError(t, err)
		defer gDirty.Close()
		_, err = gDirty.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('clusters_dirty', '1')`)
		require.NoError(t, err)
		_, err = gDirty.db.Exec(`DROP TABLE nodes`)
		require.NoError(t, err)
		assert.Error(t, gDirty.Sync(ctx, nil))

		// Partial community filtering (>5 allowed nodes + hidden node) and namespaced ResolveSeeds with limit=1.
		hideSecret := func(_, ref string) bool { return ref != "hidden" }
		gComm, err := Open(t.TempDir(), hideSecret, WithNamespace("urn:blitz:plugins:comm"))
		require.NoError(t, err)
		defer gComm.Close()

		nodes := []Node{{ID: "secret", Label: "Secret", Kind: KindEntity, Ref: "hidden"}}
		var edges []Edge
		for i := range 7 {
			id := fmt.Sprintf("pub-%d", i)
			nodes = append(nodes, Node{ID: id, Label: fmt.Sprintf("Public %d", i), Kind: KindEntity, Ref: "public"})
			edges = append(edges, Edge{SourceID: "secret", TargetID: id, Relation: "links_to"})
			if i > 0 {
				edges = append(edges, Edge{SourceID: fmt.Sprintf("pub-%d", i-1), TargetID: id, Relation: "links_to"})
			}
		}
		require.NoError(t, gComm.UpsertSubgraph(ctx, []EntityDoc{{Ref: "public", Nodes: nodes, Edges: edges}}))
		comms := gComm.Communities(10)
		require.NotEmpty(t, comms)
		assert.LessOrEqual(t, len(comms[0].TopNodes), 5)

		seeds := gComm.ResolveSeeds(ctx, "pub-0", nil, 1)
		require.Len(t, seeds, 1)
		assert.Equal(t, "urn:blitz:plugins:comm/pub-0", seeds[0])

		// reclusterWithPauseLocked when clusterSnapshot returns errPaused.
		gPause, err := Open(t.TempDir(), nil)
		require.NoError(t, err)
		defer gPause.Close()
		require.NoError(t, gPause.UpsertSubgraph(ctx, []EntityDoc{{
			Ref:   "p",
			Nodes: []Node{{ID: "a", Kind: KindEntity}, {ID: "b", Kind: KindEntity}},
			Edges: []Edge{{SourceID: "a", TargetID: "b", Relation: "links_to"}},
		}}))
		gPause.syncMu.Lock()
		perr := gPause.reclusterWithPauseLocked(ctx, true, func() bool { return true })
		gPause.syncMu.Unlock()
		require.ErrorIs(t, perr, errPaused)
	})

	t.Run("scan errors, Open ext-root purge failure, migrate backfill errors, and persist pacer cancel", func(t *testing.T) {
		t.Parallel()

		// 1. Open fails when purgeRemovedExternalRoots fails on an existing v3 DB.
		dir := t.TempDir()
		gInit, err := Open(dir, nil, WithExternalRoots([]string{"/ext/one"}))
		require.NoError(t, err)
		require.NoError(t, gInit.PutDoc(ctx, DocInput{
			Source:  "files",
			Ref:     "/ext/one/a.go",
			RootDir: "/ext/one",
			RelPath: "a.go",
			Text:    "package a\nfunc ExtFn() {}\n",
			Hash:    "h1",
		}))
		_, err = gInit.db.Exec(`CREATE TRIGGER t_block_purge BEFORE DELETE ON edges BEGIN SELECT RAISE(ABORT, 'block_purge'); END`)
		require.NoError(t, err)
		require.NoError(t, gInit.Close())
		_, err = Open(dir, nil, WithExternalRoots(nil))
		require.Error(t, err)

		// 2. Migrate backfill errors for workspace_dir and namespace via BEFORE INSERT ON meta trigger.
		for _, opt := range []Option{WithWorkspaceDir(t.TempDir()), WithNamespace("urn:blitz:plugins:metaerr")} {
			d := t.TempDir()
			g0, oerr := Open(d, nil)
			require.NoError(t, oerr)
			_, oerr = g0.db.Exec(`CREATE TRIGGER t_block_meta BEFORE INSERT ON meta BEGIN SELECT RAISE(ABORT, 'block_meta'); END`)
			require.NoError(t, oerr)
			require.NoError(t, g0.Close())
			_, oerr = Open(d, nil, opt)
			require.Error(t, oerr)
		}

		// 3. loadSnapshot & Sync rows.Scan errors via NULL values in nullable recreated tables.
		nullCases := []struct {
			name   string
			setup  string
			action func(*Index) error
		}{
			{
				name:  "graph_docs NULL scan in loadSnapshot and Sync",
				setup: `DROP TABLE graph_docs; CREATE TABLE graph_docs (source TEXT, ref TEXT, hash TEXT, updated INTEGER); INSERT INTO graph_docs VALUES (NULL, NULL, NULL, 0);`,
				action: func(g *Index) error {
					_, err1 := g.loadSnapshot(ctx)
					err2 := g.Sync(ctx, nil)
					if err1 == nil || err2 == nil {
						return fmt.Errorf("expected scan errors, got %v / %v", err1, err2)
					}
					return nil
				},
			},
			{
				name:  "nodes NULL scan in loadSnapshot",
				setup: `DROP TABLE nodes; CREATE TABLE nodes (id TEXT, label TEXT, kind TEXT, source TEXT, ref TEXT, line INT, end_line INT, community INT, degree INT); INSERT INTO nodes VALUES (NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL);`,
				action: func(g *Index) error {
					_, err := g.loadSnapshot(ctx)
					if err == nil {
						return fmt.Errorf("expected node scan error")
					}
					return nil
				},
			},
			{
				name:  "edges NULL scan in loadSnapshot",
				setup: `DROP TABLE edges; CREATE TABLE edges (doc_source TEXT, doc_ref TEXT, src_id TEXT, tgt_id TEXT, relation TEXT, confidence TEXT, weight REAL); INSERT INTO edges VALUES (NULL, NULL, NULL, NULL, NULL, NULL, NULL);`,
				action: func(g *Index) error {
					_, err := g.loadSnapshot(ctx)
					if err == nil {
						return fmt.Errorf("expected edge scan error")
					}
					return nil
				},
			},
			{
				name:  "communities NULL scan in loadSnapshot",
				setup: `DROP TABLE communities; CREATE TABLE communities (id INT, label TEXT, cohesion REAL, size INT); INSERT INTO communities VALUES (NULL, NULL, NULL, NULL);`,
				action: func(g *Index) error {
					_, err := g.loadSnapshot(ctx)
					if err == nil {
						return fmt.Errorf("expected community scan error")
					}
					return nil
				},
			},
		}
		for _, tc := range nullCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				g, oerr := Open(t.TempDir(), nil)
				require.NoError(t, oerr)
				defer g.Close()
				_, oerr = g.db.Exec(tc.setup)
				require.NoError(t, oerr)
				require.NoError(t, tc.action(g))
			})
		}

		// 4. purgeRemovedExternalRoots hitting removedIDs delete error.
		gExt, err := Open(t.TempDir(), nil, WithExternalRoots([]string{"/ext/one"}))
		require.NoError(t, err)
		defer gExt.Close()
		_, err = gExt.db.Exec(`INSERT INTO nodes(id, label, kind, source, ref, line, end_line, community, degree) VALUES('sym:ext:/ext/one::Foo', 'Foo', 'func', 'files', 'rel.go', 1, 1, -1, 0)`)
		require.NoError(t, err)
		gExt.extRoots = nil
		_, err = gExt.db.Exec(`CREATE TRIGGER t_block_ext_del BEFORE DELETE ON nodes BEGIN SELECT RAISE(ABORT, 'block_ext_del'); END`)
		require.NoError(t, err)
		assert.Error(t, gExt.purgeRemovedExternalRoots())

		// 5. persistClusters pacer yield cancellation across > clusterPersistBatch nodes.
		pacer := indexer.NewPacer(time.Nanosecond, 50*time.Millisecond)
		require.NoError(t, pacer.Yield(ctx, nil)) // prime sliceStart so next Yield sleeps
		gBig, err := Open(t.TempDir(), nil, WithPacer(pacer), WithMaxNodes(clusterPersistBatch+50))
		require.NoError(t, err)
		defer gBig.Close()
		mem := newMemGraph()
		for i := range clusterPersistBatch + 5 {
			id := fmt.Sprintf("node-%04d", i)
			mem.nodes[id] = Node{ID: id, Community: 0, Degree: 1}
		}
		shortCtx, cancelShort := context.WithTimeout(ctx, 10*time.Millisecond)
		defer cancelShort()
		assert.Error(t, gBig.persistClusters(shortCtx, mem, nil))
	})
}
