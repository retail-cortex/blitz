// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package search

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Implements: PIDX-08
func TestPushNamespaceAndUpsertDocs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const ns = "urn:blitz:plugins:gmail"
	idx, err := Open(t.TempDir(), nil, nil, WithNamespace(ns), WithPacer(indexer.UnthrottledPacer()))
	require.NoError(t, err)
	defer idx.Close()

	assert.Equal(t, ns, idx.Namespace())

	docs := []PushDoc{
		{
			Source:   "messages",
			Ref:      "inbox/msg-1",
			Title:    "Q3 Launch Plan",
			Text:     "We are shipping the federated search router next Tuesday.",
			Modified: time.Unix(1700000000, 0),
			Meta:     map[string]string{"folder": "inbox"},
		},
		{
			Source: "messages",
			Ref:    "inbox/msg 2",
			Title:  "Budget Review",
			Text:   "Quarterly infrastructure budget approved.",
		},
	}

	stats, err := idx.UpsertDocs(ctx, docs)
	require.NoError(t, err)
	assert.Equal(t, 2, stats.Upserted)
	assert.Equal(t, 0, stats.Unchanged)
	assert.GreaterOrEqual(t, stats.Chunks, 2)

	// Re-upserting identical docs reports them unchanged.
	stats2, err := idx.UpsertDocs(ctx, docs)
	require.NoError(t, err)
	assert.Equal(t, 0, stats2.Upserted)
	assert.Equal(t, 2, stats2.Unchanged)

	// Search without explicit sources queries stored push sources and populates Namespace + URN.
	hits, err := idx.Search(ctx, Query{Text: "federated router"})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, ns, hits[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:gmail/messages/inbox/msg-1", hits[0].URN)
	assert.Equal(t, "messages", hits[0].Source)
	assert.Equal(t, "inbox/msg-1", hits[0].Ref)

	// Spaces in ref are path-escaped deterministically in URN.
	hits, err = idx.Search(ctx, Query{Text: "infrastructure budget"})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, ns, hits[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:gmail/messages/inbox/msg%202", hits[0].URN)

	// Updating an existing doc replaces its searchable text.
	stats3, err := idx.UpsertDocs(ctx, []PushDoc{{
		Source: "messages",
		Ref:    "inbox/msg-1",
		Title:  "Q3 Launch Plan",
		Text:   "Launch moved to Thursday with zero downtime.",
	}})
	require.NoError(t, err)
	assert.Equal(t, 1, stats3.Upserted)

	oldHits, err := idx.Search(ctx, Query{Text: "Tuesday"})
	require.NoError(t, err)
	assert.Empty(t, oldHits)

	newHits, err := idx.Search(ctx, Query{Text: "Thursday"})
	require.NoError(t, err)
	require.Len(t, newHits, 1)
	assert.Equal(t, "inbox/msg-1", newHits[0].Ref)
}

// Implements: PIDX-08
func TestPushValidationAndQuotas(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name    string
		docs    []PushDoc
		wantErr error
	}{
		{
			name:    "empty ref",
			docs:    []PushDoc{{Source: "messages", Ref: "", Text: "hello"}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "whitespace ref",
			docs:    []PushDoc{{Source: "messages", Ref: "   ", Text: "hello"}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "path traversal ref",
			docs:    []PushDoc{{Source: "messages", Ref: "../escape", Text: "hello"}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "control char ref",
			docs:    []PushDoc{{Source: "messages", Ref: "msg\x001", Text: "hello"}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "slash in source",
			docs:    []PushDoc{{Source: "a/b", Ref: "msg-1", Text: "hello"}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "exceeds max doc bytes",
			docs:    []PushDoc{{Source: "messages", Ref: "big", Text: strings.Repeat("x", 129)}},
			wantErr: ErrDocTooLarge,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idx, err := Open(t.TempDir(), nil, nil, WithMaxDocBytes(128))
			require.NoError(t, err)
			defer idx.Close()

			_, err = idx.UpsertDocs(ctx, tc.docs)
			require.ErrorIs(t, err, tc.wantErr)
		})
	}

	t.Run("max docs quota allows update but blocks new doc", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, nil, WithMaxDocs(2))
		require.NoError(t, err)
		defer idx.Close()

		_, err = idx.UpsertDocs(ctx, []PushDoc{
			{Source: "s", Ref: "d1", Text: "alpha"},
			{Source: "s", Ref: "d2", Text: "beta"},
		})
		require.NoError(t, err)

		// Updating an existing doc succeeds even when at quota.
		_, err = idx.UpsertDocs(ctx, []PushDoc{
			{Source: "s", Ref: "d1", Text: "alpha updated"},
		})
		require.NoError(t, err)

		// Inserting a 3rd distinct doc fails with ErrQuotaExceeded.
		_, err = idx.UpsertDocs(ctx, []PushDoc{
			{Source: "s", Ref: "d3", Text: "gamma"},
		})
		require.ErrorIs(t, err, ErrQuotaExceeded)
	})
}

// Implements: PIDX-08
func TestDeleteDocsAndPurgeNamespace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	emb := &pushStubEmbedder{model: "test-embed-v1"}
	idx, err := Open(t.TempDir(), nil, nil,
		WithNamespace("urn:blitz:plugins:notes"),
		WithEmbedder(emb),
	)
	require.NoError(t, err)
	defer idx.Close()

	// Insert > batchSize docs to exercise paced batch commits.
	const total = 45
	batchDocs := make([]PushDoc, total)
	for i := range batchDocs {
		batchDocs[i] = PushDoc{
			Source: "items",
			Ref:    fmt.Sprintf("item-%03d", i),
			Title:  fmt.Sprintf("Item %d", i),
			Text:   fmt.Sprintf("Unique keyword token_%03d inside document body.", i),
		}
	}
	stats, err := idx.UpsertDocs(ctx, batchDocs)
	require.NoError(t, err)
	assert.Equal(t, total, stats.Upserted)

	cnt, err := idx.DocCount()
	require.NoError(t, err)
	assert.Equal(t, total, cnt)
	assert.Equal(t, total, idx.Status().Embedded)

	// Delete a subset including a non-existent ref.
	require.NoError(t, idx.DeleteDocs(ctx, "items", []string{"item-000", "item-001", "does-not-exist"}))
	cnt, err = idx.DocCount()
	require.NoError(t, err)
	assert.Equal(t, total-2, cnt)

	hits, err := idx.Search(ctx, Query{Text: "token_000", Mode: ModeKeyword})
	require.NoError(t, err)
	assert.Empty(t, hits)

	hits, err = idx.Search(ctx, Query{Text: "token_002", Mode: ModeKeyword})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, "urn:blitz:plugins:notes/items/item-002", hits[0].URN)

	// Semantic search also works and excludes deleted docs.
	semHits, err := idx.Search(ctx, Query{Text: "token_002", Mode: ModeSemantic, Limit: 50})
	require.NoError(t, err)
	assert.NotEmpty(t, semHits)
	for _, h := range semHits {
		assert.NotEqual(t, "item-000", h.Ref)
		assert.NotEqual(t, "item-001", h.Ref)
	}

	// PurgeNamespace clears all docs, chunks, and vectors.
	require.NoError(t, idx.PurgeNamespace(ctx))
	cnt, err = idx.DocCount()
	require.NoError(t, err)
	assert.Equal(t, 0, cnt)
	assert.Equal(t, 0, idx.Status().Embedded)

	hits, err = idx.Search(ctx, Query{Text: "token_002"})
	require.NoError(t, err)
	assert.Empty(t, hits)

	// Can ingest again cleanly after purge.
	stats, err = idx.UpsertDocs(ctx, []PushDoc{{Ref: "fresh", Text: "reborn searchable content"}})
	require.NoError(t, err)
	assert.Equal(t, 1, stats.Upserted)

	hits, err = idx.Search(ctx, Query{Text: "reborn"})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	assert.Equal(t, "urn:blitz:plugins:notes/default/fresh", hits[0].URN)
}

// Implements: PIDX-08
func TestPushConcurrentAccessRace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	idx, err := Open(t.TempDir(), nil, nil, WithNamespace("urn:blitz:plugins:concurrent"))
	require.NoError(t, err)
	defer idx.Close()

	var wg sync.WaitGroup
	for g := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 10 {
				ref := fmt.Sprintf("w%d/doc-%d", worker, i)
				_, err := idx.UpsertDocs(ctx, []PushDoc{{
					Source: "events",
					Ref:    ref,
					Text:   fmt.Sprintf("worker %d event payload %d", worker, i),
				}})
				assert.NoError(t, err)
				_, err = idx.Search(ctx, Query{Text: "payload"})
				assert.NoError(t, err)
			}
		}(g)
	}
	wg.Wait()

	cnt, err := idx.DocCount()
	require.NoError(t, err)
	assert.Equal(t, 40, cnt)
}

type pushStubEmbedder struct {
	model string
}

func (e *pushStubEmbedder) Model() string { return e.model }

func (e *pushStubEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, s := range texts {
		v := float32(len(s)%7 + 1)
		out[i] = []float32{v, 1, 0.5}
	}
	return out, nil
}

type failingPushEmbedder struct{}

func (failingPushEmbedder) Model() string { return "failing-embed" }
func (failingPushEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("embed backend failed")
}

// TestPushEdgeCasesAndErrorPaths exercises long source rejection, default
// maxDocBytes fallback, allowed-callback filtering, pacer yield during
// multi-batch upserts/deletes, canceled contexts, embed error surfacing,
// vecDir cleanup without an embedder, and closed-DB errors (Implements: PIDX-08, PIDX-15).
func TestPushEdgeCasesAndErrorPaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("long source, empty slices, canceled ctx, and default maxDocBytes", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, nil, WithNamespace("urn:blitz:plugins:edge"))
		require.NoError(t, err)
		defer idx.Close()

		// Reset maxDocBytes to 0 to cover DefaultMaxDocBytes fallback in preparePushDocs.
		idx.maxDocBytes = 0
		stats, err := idx.UpsertDocs(ctx, nil)
		require.NoError(t, err)
		assert.Equal(t, UpsertStats{}, stats)

		require.NoError(t, idx.DeleteDocs(ctx, "items", nil))

		_, err = idx.UpsertDocs(ctx, []PushDoc{{Source: strings.Repeat("s", 129), Ref: "r1", Text: "x"}})
		require.ErrorIs(t, err, ErrInvalidRef)
		require.ErrorIs(t, idx.DeleteDocs(ctx, strings.Repeat("s", 129), []string{"r1"}), ErrInvalidRef)

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err = idx.UpsertDocs(canceled, []PushDoc{{Ref: "r1", Text: "x"}})
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, idx.DeleteDocs(canceled, "items", []string{"r1"}), context.Canceled)
		require.ErrorIs(t, idx.PurgeNamespace(canceled), context.Canceled)
	})

	t.Run("allowed filter, pacer yield across batches, and PurgeNamespace vecDir removal", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		allowed := func(_, ref string) bool { return ref != "blocked" }
		idx, err := Open(dir, nil, allowed,
			WithNamespace("urn:blitz:plugins:paced"),
			WithPacer(indexer.NewPacer(0, 0)),
		)
		require.NoError(t, err)
		defer idx.Close()

		// Create vecDir manually while vectors is nil so PurgeNamespace removes it.
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "vectors"), 0o700))

		docs := make([]PushDoc, 0, batchSize+3)
		docs = append(docs, PushDoc{Source: "items", Ref: "blocked", Text: "filtered out"})
		refs := make([]string, 0, batchSize+2)
		for i := range batchSize + 2 {
			ref := fmt.Sprintf("doc-%03d", i)
			refs = append(refs, ref)
			docs = append(docs, PushDoc{Source: "items", Ref: ref, Text: fmt.Sprintf("body %d", i)})
		}
		stats, err := idx.UpsertDocs(ctx, docs)
		require.NoError(t, err)
		assert.Equal(t, batchSize+2, stats.Upserted)

		// Delete > batchSize docs so deleteRefsLocked triggers paced commit.
		require.NoError(t, idx.DeleteDocs(ctx, "items", refs))
		cnt, err := idx.DocCount()
		require.NoError(t, err)
		assert.Equal(t, 0, cnt)

		require.NoError(t, idx.PurgeNamespace(ctx))
		_, statErr := os.Stat(filepath.Join(dir, "vectors"))
		assert.True(t, os.IsNotExist(statErr))
	})

	t.Run("embed error recorded in status and mid-batch ctx cancellation", func(t *testing.T) {
		t.Parallel()
		cancelCtx, cancel := context.WithCancel(ctx)
		seen := 0
		allowed := func(_, _ string) bool {
			seen++
			if seen == 2 {
				cancel()
			}
			return true
		}
		idx, err := Open(t.TempDir(), nil, allowed, WithEmbedder(failingPushEmbedder{}))
		require.NoError(t, err)
		defer idx.Close()

		// First upsert triggers embed error in refreshStatus.
		_, err = idx.UpsertDocs(ctx, []PushDoc{{Source: "s", Ref: "one", Text: "hello world"}})
		require.NoError(t, err)
		assert.Contains(t, idx.Status().EmbedErr, "embed backend failed")

		// Second upsert cancels mid-loop after allowed fires.
		_, err = idx.UpsertDocs(cancelCtx, []PushDoc{
			{Source: "s", Ref: "two", Text: "two"},
			{Source: "s", Ref: "three", Text: "three"},
		})
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("closed sqlite db returns errors on push, delete, purge, and storedSources", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, nil, WithMaxDocs(10))
		require.NoError(t, err)
		require.NoError(t, idx.Close())

		_, err = idx.UpsertDocs(ctx, []PushDoc{{Source: "s", Ref: "r1", Text: "body"}})
		require.Error(t, err)
		require.Error(t, idx.DeleteDocs(ctx, "s", []string{"r1"}))
		require.Error(t, idx.PurgeNamespace(ctx))
		_, err = idx.storedSources(ctx)
		require.Error(t, err)
	})

	t.Run("closed sqlite db during upsertPreparedLocked without maxDocs", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, nil)
		require.NoError(t, err)
		require.NoError(t, idx.Close())

		_, err = idx.UpsertDocs(ctx, []PushDoc{{Source: "s", Ref: "r1", Text: "body"}})
		require.Error(t, err)
	})
}

// TestPushBoundsAndSectionChunking verifies Title/Sections push bounds, total
// size accounting, section-aware content digests, and O(lines + sections)
// chunking with unsorted or duplicate section lines (Implements: PIDX-08).
func TestPushBoundsAndSectionChunking(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	tooManySections := make([]Section, maxSectionsPerDoc+1)
	for i := range tooManySections {
		tooManySections[i] = Section{Line: i + 1, Label: "s"}
	}

	boundCases := []struct {
		name     string
		maxBytes int
		doc      PushDoc
	}{
		{
			name:     "title exceeds maxTitleBytes",
			maxBytes: DefaultMaxDocBytes,
			doc:      PushDoc{Ref: "t1", Title: strings.Repeat("t", maxTitleBytes+1), Text: "ok"},
		},
		{
			name:     "section count exceeds maxSectionsPerDoc",
			maxBytes: DefaultMaxDocBytes,
			doc:      PushDoc{Ref: "s1", Text: "ok", Sections: tooManySections},
		},
		{
			name:     "section label exceeds maxSectionLabelBytes",
			maxBytes: DefaultMaxDocBytes,
			doc:      PushDoc{Ref: "l1", Text: "ok", Sections: []Section{{Line: 1, Label: strings.Repeat("l", maxSectionLabelBytes+1)}}},
		},
		{
			name:     "combined title text and sections exceeds maxBytes",
			maxBytes: 64,
			doc: PushDoc{
				Ref:      "c1",
				Title:    strings.Repeat("t", 30),
				Text:     strings.Repeat("b", 25),
				Sections: []Section{{Line: 1, Label: strings.Repeat("s", 10)}},
			},
		},
	}

	for _, tc := range boundCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idx, err := Open(t.TempDir(), nil, nil, WithMaxDocBytes(tc.maxBytes))
			require.NoError(t, err)
			defer idx.Close()

			_, err = idx.UpsertDocs(ctx, []PushDoc{tc.doc})
			require.ErrorIs(t, err, ErrDocTooLarge)
		})
	}

	t.Run("Item.Size accounts for title text and section labels", func(t *testing.T) {
		t.Parallel()
		pd, err := preparePushDoc(PushDoc{
			Ref:      "sz",
			Title:    "hello",
			Text:     "world!",
			Sections: []Section{{Line: 1, Label: "intro"}},
		}, 128)
		require.NoError(t, err)
		assert.Equal(t, int64(5+6+5), pd.item.Size)
	})

	t.Run("digest includes sections and triggers reindex on section change", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, nil)
		require.NoError(t, err)
		defer idx.Close()

		d1 := PushDoc{
			Source:   "docs",
			Ref:      "sec-doc",
			Title:    "Guide",
			Text:     "line one\nline two\n",
			Sections: []Section{{Line: 1, Label: "Alpha"}},
		}
		st1, err := idx.UpsertDocs(ctx, []PushDoc{d1})
		require.NoError(t, err)
		assert.Equal(t, 1, st1.Upserted)

		d2 := d1
		d2.Sections = []Section{{Line: 1, Label: "Beta"}}
		st2, err := idx.UpsertDocs(ctx, []PushDoc{d2})
		require.NoError(t, err)
		assert.Equal(t, 1, st2.Upserted)
		assert.Equal(t, 0, st2.Unchanged)
	})

	t.Run("chunk handles unsorted and duplicate sections linearly without mutating input", func(t *testing.T) {
		t.Parallel()
		orig := []Section{
			{Line: 3, Label: "Third"},
			{Line: 1, Label: "FirstOld"},
			{Line: 1, Label: "FirstWinner"},
			{Line: 2, Label: "Second"},
		}
		before := append([]Section(nil), orig...)
		pieces := chunk(Doc{
			Title:    "Order",
			Text:     "one\ntwo\nthree\nfour",
			Sections: orig,
		})
		assert.Equal(t, before, orig, "chunk must not mutate doc.Sections")
		require.Len(t, pieces, 3)
		assert.Equal(t, "FirstWinner", pieces[0].section)
		assert.Equal(t, 1, pieces[0].line)
		assert.Equal(t, "Second", pieces[1].section)
		assert.Equal(t, 2, pieces[1].line)
		assert.Equal(t, "Third", pieces[2].section)
		assert.Equal(t, 3, pieces[2].line)

		// Large section count (2048 sections across 2048 lines) completes fast.
		var lines []string
		manySecs := make([]Section, maxSectionsPerDoc)
		for i := range maxSectionsPerDoc {
			lines = append(lines, fmt.Sprintf("body line %d", i+1))
			manySecs[i] = Section{Line: maxSectionsPerDoc - i, Label: fmt.Sprintf("sec-%d", maxSectionsPerDoc-i)}
		}
		manyPieces := chunk(Doc{Title: "Many", Text: strings.Join(lines, "\n"), Sections: manySecs})
		require.Len(t, manyPieces, maxSectionsPerDoc)
		assert.Equal(t, "sec-1", manyPieces[0].section)
		assert.Equal(t, fmt.Sprintf("sec-%d", maxSectionsPerDoc), manyPieces[maxSectionsPerDoc-1].section)
	})
}
