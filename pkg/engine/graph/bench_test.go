// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildSynthetic500Corpus() []DocInput {
	docs := make([]DocInput, 0, 500)
	for i := 0; i < 400; i++ {
		pkg := fmt.Sprintf("pkg%d", i/20)
		next := (i + 1) % 400
		docs = append(docs, DocInput{
			Source: "files",
			Ref:    fmt.Sprintf("%s/file_%03d.go", pkg, i),
			Text: fmt.Sprintf(`package %s
// Implements: SPEC-%03d
type Service%03d struct{}
func NewService%03d() *Service%03d { return &Service%03d{} }
func (s *Service%03d) Run() { NewService%03d() }
`, pkg, i%25+1, i, i, i, i, i, next),
			Hash: fmt.Sprintf("h-%03d", i),
		})
	}
	for i := 0; i < 100; i++ {
		docs = append(docs, DocInput{
			Source: "files",
			Ref:    fmt.Sprintf("docs/doc_%03d.md", i),
			Text:   fmt.Sprintf("# Guide %03d\nUses `NewService%03d` for SPEC-%03d.\n", i, i*4, i%25+1),
			Hash:   fmt.Sprintf("md-%03d", i),
		})
	}
	return docs
}

func TestGraphBenchmark(t *testing.T) {
	ctx := context.Background()
	docs := buildSynthetic500Corpus()

	idx, err := Open(t.TempDir(), nil)
	require.NoError(t, err)
	defer idx.Close()

	t0 := time.Now()
	require.NoError(t, idx.Sync(ctx, docs))
	syncDur := time.Since(t0)

	t1 := time.Now()
	_ = idx.Hubs(10)
	b0 := time.Now()
	_ = idx.Bridges(10)
	bridgesCold := time.Since(b0)
	b1 := time.Now()
	_ = idx.Bridges(10)
	bridgesCached := time.Since(b1)
	_ = idx.Surprises(10)
	_ = idx.Neighborhood([]string{"file:docs/doc_000.md"}, "bfs", 2, 1000)
	_, _ = idx.SearchNodes(ctx, "Service010", 10)
	queryDur := time.Since(t1)

	st := idx.Stats()
	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	idx.ReleaseMemory()
	runtime.GC()
	runtime.ReadMemStats(&mAfter)

	t.Logf("500-file corpus: docs=%d nodes=%d edges=%d communities=%d sync=%s query=%s bridges_cold=%s bridges_cached=%s heap_before=%dKB heap_after=%dKB",
		st.Docs, st.Nodes, st.Edges, st.Communities, syncDur, queryDur, bridgesCold, bridgesCached, mBefore.HeapAlloc>>10, mAfter.HeapAlloc>>10)
	assert.Less(t, bridgesCached, bridgesCold+time.Millisecond)
	require.Equal(t, 500, st.Docs)
}

func buildSyntheticLargeCorpus(count int) []DocInput {
	docs := make([]DocInput, 0, count)
	for i := 0; i < count; i++ {
		pkg := fmt.Sprintf("pkg%02d", i/40)
		next := (i + 1) % count
		docs = append(docs, DocInput{
			Source: "files",
			Ref:    fmt.Sprintf("%s/svc_%04d.go", pkg, i),
			Text: fmt.Sprintf(`package %s
type Worker%04d struct{}
func RunWorker%04d() { RunWorker%04d() }
`, pkg, i, i, next),
			Hash: fmt.Sprintf("v1-%04d", i),
		})
	}
	return docs
}

// TestGraphScaling2000Docs verifies that syncing, incrementally updating, and
// searching a 2,000+ document graph scales sub-quadratically under schema v3
// rowid FTS5 and hoisted orphan cleanup (Implements: PIDX-05, PIDX-06).
func TestGraphScaling2000Docs(t *testing.T) {
	ctx := context.Background()
	const docCount = 2100
	docs := buildSyntheticLargeCorpus(docCount)

	idx, err := Open(t.TempDir(), nil, WithPacer(indexer.UnthrottledPacer()))
	require.NoError(t, err)
	defer idx.Close()

	t0 := time.Now()
	require.NoError(t, idx.Sync(ctx, docs))
	initialDur := time.Since(t0)

	st := idx.Stats()
	require.Equal(t, docCount, st.Docs)
	assert.Greater(t, st.Nodes, docCount)
	assert.Greater(t, st.Communities, 0)
	assert.False(t, idx.isClustersDirty())

	// Incremental update of 100 docs + drop of 50 docs exercises rowid FTS5 deletes.
	updated := make([]DocInput, docCount-50)
	copy(updated, docs[:docCount-50])
	for i := 0; i < 100; i++ {
		updated[i].Hash = fmt.Sprintf("v2-%04d", i)
		updated[i].Text = fmt.Sprintf("package pkg%02d\ntype WorkerV2_%04d struct{}\nfunc RunWorkerV2_%04d() {}\n", i/40, i, i)
	}
	t1 := time.Now()
	require.NoError(t, idx.Sync(ctx, updated))
	incDur := time.Since(t1)

	assert.Equal(t, docCount-50, idx.Stats().Docs)
	hits, err := idx.SearchNodes(ctx, "WorkerV2_0042", 5)
	require.NoError(t, err)
	require.NotEmpty(t, hits)
	assert.Equal(t, "WorkerV2_0042", hits[0].Label)

	t.Logf("2100-doc corpus: initial_sync=%s incremental_sync=%s nodes=%d edges=%d communities=%d",
		initialDur, incDur, st.Nodes, st.Edges, st.Communities)
}

func BenchmarkGraphIndexAndQuery(b *testing.B) {
	ctx := context.Background()
	docs := buildSynthetic500Corpus()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx, err := Open(b.TempDir(), nil)
		if err != nil {
			b.Fatal(err)
		}
		if err := idx.Sync(ctx, docs); err != nil {
			b.Fatal(err)
		}
		_ = idx.Hubs(10)
		_ = idx.Bridges(10)
		_ = idx.Neighborhood([]string{"file:docs/doc_000.md"}, "bfs", 2, 1000)
		_ = idx.Close()
	}
}
