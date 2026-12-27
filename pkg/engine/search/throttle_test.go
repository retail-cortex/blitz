// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package search

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScanPausePreservesCommittedBatches verifies that scanSource commits
// completed batchSize=40 batches when paused mid-scan without dropping
// unvisited items, and finishes cleanly once unpaused (Implements: PIDX-07).
func TestScanPausePreservesCommittedBatches(t *testing.T) {
	ctx := context.Background()
	files := newSource("files")
	const totalDocs = 100 // > 2 batches of batchSize=40
	for i := 0; i < totalDocs; i++ {
		files.set(fmt.Sprintf("pkg/doc_%03d.go", i), fmt.Sprintf("package pkg\nfunc Fn%03d() {}\n", i), t0)
	}

	var paused atomic.Bool
	var pauseChecks atomic.Int32
	var postScanCalls atomic.Int32
	var mu sync.Mutex
	var events []indexer.Progress

	x, err := Open(t.TempDir(), []Source{files}, nil,
		WithPacer(indexer.UnthrottledPacer()),
		WithPaused(func() bool {
			// Allow first batchSize (40) items to process & commit, then pause.
			if pauseChecks.Add(1) > batchSize {
				return paused.Load()
			}
			return false
		}),
		WithProgress(func(p indexer.Progress) {
			mu.Lock()
			events = append(events, p)
			mu.Unlock()
		}),
		WithPostScan(func(context.Context) {
			postScanCalls.Add(1)
		}),
	)
	require.NoError(t, err)
	defer x.Close()

	assert.Equal(t, indexer.PhaseIdle.String(), x.Status().Phase)

	paused.Store(true)
	require.NoError(t, x.Scan(ctx))

	st := x.Status()
	assert.False(t, st.Scanning)
	assert.Equal(t, indexer.PhaseIdle.String(), st.Phase)
	assert.Equal(t, batchSize, st.Items["files"], "first committed batch preserved on pause")
	assert.Equal(t, int32(0), postScanCalls.Load(), "postScan skipped while paused")
	assert.True(t, st.LastScan.IsZero(), "last_scan not marked complete while paused")

	// Unpause and finish scanning.
	paused.Store(false)
	require.NoError(t, x.Scan(ctx))

	st = x.Status()
	assert.Equal(t, totalDocs, st.Items["files"])
	assert.Equal(t, int32(1), postScanCalls.Load())
	assert.False(t, st.LastScan.IsZero())

	// Second unchanged scan exercises unchanged-item pacing without dropping anything.
	require.NoError(t, x.Scan(ctx))
	assert.Equal(t, totalDocs, x.Status().Items["files"])

	mu.Lock()
	sawPaused := false
	sawSearch := false
	for _, ev := range events {
		if ev.Phase == indexer.PhaseIndexingSearch {
			sawSearch = true
		}
		if ev.Paused {
			sawPaused = true
		}
	}
	mu.Unlock()
	assert.True(t, sawSearch)
	assert.True(t, sawPaused)
}

// TestEmbedPendingRespectsPauseAndPacer verifies that embedPending pauses
// cleanly between batches and resumes on the next scan (Implements: PIDX-07).
func TestEmbedPendingRespectsPauseAndPacer(t *testing.T) {
	ctx := context.Background()
	files := newSource("files")
	// More than embedPassSize (64) docs so embedding requires >= 2 passes.
	const totalDocs = 80
	for i := 0; i < totalDocs; i++ {
		files.set(fmt.Sprintf("doc_%03d.md", i), fmt.Sprintf("car document %03d", i), t0)
	}

	var pauseEmbed atomic.Bool
	emb := &fakeEmbedder{model: "fake/throttled"}
	var embedPhases atomic.Int32

	x, err := Open(t.TempDir(), []Source{files}, nil,
		WithEmbedder(emb),
		WithPacer(indexer.UnthrottledPacer()),
		WithPaused(func() bool {
			// Only pause once at least one embedding batch has completed.
			return pauseEmbed.Load() && emb.embeddedTexts() >= embedPassSize
		}),
		WithProgress(func(p indexer.Progress) {
			if p.Phase == indexer.PhaseEmbedding {
				embedPhases.Add(1)
			}
		}),
	)
	require.NoError(t, err)
	defer x.Close()

	pauseEmbed.Store(true)
	require.NoError(t, x.Scan(ctx))
	assert.Equal(t, embedPassSize, x.Status().Embedded, "stopped cleanly after first embedding batch")
	assert.Greater(t, embedPhases.Load(), int32(0))

	pauseEmbed.Store(false)
	require.NoError(t, x.Scan(ctx))
	assert.Equal(t, totalDocs, x.Status().Embedded, "remaining chunks embedded once unpaused")
}

// TestAllConceptsBulkFetch verifies AllConcepts returns all enriched concept
// blobs in a single query, skipping invalid JSON and empty entries
// (Implements: PIDX-07).
func TestAllConceptsBulkFetch(t *testing.T) {
	ctx := context.Background()
	files := newSource("files")
	files.set("docs/a.md", "# Alpha\nAirship overview.\n", t0)
	files.set("docs/b.md", "# Beta\nHangar overview.\n", t0)
	files.set("code/c.go", "package code\nfunc C() {}\n", t0)
	files.set("docs/corrupt.md", "# Corrupt\nBroken blob.\n", t0)

	enr := &fakeEnricher{}
	x, err := Open(t.TempDir(), []Source{files}, nil,
		WithEnricher(enr, 10, nil),
		WithPacer(indexer.UnthrottledPacer()),
	)
	require.NoError(t, err)
	defer x.Close()

	require.NoError(t, x.Scan(ctx))
	_, err = x.db.Exec(`UPDATE docs SET concepts = '{bad-json' WHERE ref = 'docs/corrupt.md'`)
	require.NoError(t, err)

	got, err := x.AllConcepts(ctx)
	require.NoError(t, err)
	assert.Len(t, got, 2)

	a, ok := got[ConceptKey("files", "docs/a.md")]
	require.True(t, ok)
	assert.Equal(t, []EntityNote{{Name: "Airship", Kind: "concept"}}, a.Entities)
	assert.Equal(t, []RelationNote{{Source: "Airship", Target: "Hangar", Relation: "related_to", Confidence: "INFERRED"}}, a.Relations)

	_, ok = got[ConceptKey("files", "docs/b.md")]
	assert.True(t, ok)
	_, ok = got[ConceptKey("files", "code/c.go")]
	assert.False(t, ok, "code file without concepts omitted")
	_, ok = got[ConceptKey("files", "docs/corrupt.md")]
	assert.False(t, ok, "corrupt JSON skipped cleanly")

	// Cancelled ctx fails cleanly.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = x.AllConcepts(cctx)
	assert.Error(t, err)
}
