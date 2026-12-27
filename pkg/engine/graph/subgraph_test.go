// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Implements: PIDX-08
func TestValidRelationAndKinds(t *testing.T) {
	t.Parallel()

	relCases := []struct {
		rel  Relation
		want bool
	}{
		{RelDefines, true},
		{RelImplementsSpec, true},
		{"sent_by", true},
		{"belongs_to_channel_2", true},
		{"a", true},
		{"", false},
		{"UpperCase", false},
		{"1starts_with_digit", false},
		{"has-hyphen", false},
		{"has space", false},
		{Relation("a" + strings.Repeat("b", 64)), false},
		{Relation("a" + strings.Repeat("b", 63)), true},
	}
	for _, tc := range relCases {
		assert.Equal(t, tc.want, ValidRelation(tc.rel), "relation=%q", tc.rel)
	}

	for _, k := range []Kind{KindEntity, KindPerson, KindThread, KindMessage, KindChannel, KindIssue, KindRecord} {
		assert.True(t, ValidKind(k), "kind=%q", k)
	}
	assert.False(t, ValidKind(Kind("bogus_kind")))
}

// Implements: PIDX-08
func TestUpsertSubgraphAndURNQualification(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const ns = "urn:blitz:plugins:gmail"
	idx, err := Open(t.TempDir(), nil, WithNamespace(ns), WithPacer(indexer.UnthrottledPacer()))
	require.NoError(t, err)
	defer idx.Close()

	assert.Equal(t, ns, idx.Namespace())

	// Note ref contains "node_modules/vendor/thread-1.lock" which SkipForGraph
	// would reject for workspace files; UpsertSubgraph bypasses code heuristics.
	records := []EntityDoc{
		{
			Source: "threads",
			Ref:    "node_modules/vendor/thread-1.lock",
			Title:  "Launch Coordination",
			Nodes: []Node{
				{ID: "person:alice", Label: "Alice Chen", Kind: KindPerson},
				{ID: "urn:blitz:plugins:gmail/person/bob", Label: "Bob Park", Kind: KindPerson},
				{ID: "thread:t-1", Label: "Launch Thread", Kind: KindThread},
				{ID: "msg:m-1", Label: "Ship on Tuesday", Kind: KindMessage},
			},
			Edges: []Edge{
				{SourceID: "person:alice", TargetID: "msg:m-1", Relation: "authored"},
				{SourceID: "msg:m-1", TargetID: "thread:t-1", Relation: "in_thread"},
				{SourceID: "urn:blitz:plugins:gmail/person/bob", TargetID: "thread:t-1", Relation: "participated_in"},
			},
		},
	}

	require.NoError(t, idx.UpsertSubgraph(ctx, records))
	// UpsertSubgraph marks clusters_dirty = '1' for deferred clustering.
	assert.True(t, idx.isClustersDirty())

	// Querying lazily resolves deferred clustering and returns URN-tagged nodes.
	stats := idx.Stats()
	assert.Equal(t, 1, stats.Docs)
	assert.Equal(t, 4, stats.Nodes)
	assert.Equal(t, 3, stats.Edges)
	assert.False(t, idx.isClustersDirty())

	// SearchNodes populates Namespace and URN.
	found, err := idx.SearchNodes(ctx, "Alice", 5)
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, "urn:blitz:plugins:gmail/person:alice", found[0].ID)
	assert.Equal(t, ns, found[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:gmail/person:alice", found[0].URN)
	assert.Equal(t, KindPerson, found[0].Kind)

	// Pre-qualified valid URN ID is preserved verbatim without double-prefixing.
	bobFound, err := idx.SearchNodes(ctx, "Bob", 5)
	require.NoError(t, err)
	require.Len(t, bobFound, 1)
	assert.Equal(t, "urn:blitz:plugins:gmail/person/bob", bobFound[0].ID)
	assert.Equal(t, "urn:blitz:plugins:gmail/person/bob", bobFound[0].URN)

	// ShortestPath resolves unqualified and qualified IDs cleanly.
	pr, err := idx.ShortestPath("person:alice", "urn:blitz:plugins:gmail/person/bob", 6)
	require.NoError(t, err)
	assert.Equal(t, 3, pr.Hops)
	for _, n := range pr.Nodes {
		assert.Equal(t, ns, n.Namespace)
		assert.NotEmpty(t, n.URN)
	}

	// DeleteSubgraphDocs removes the document, its nodes, and its edges.
	require.NoError(t, idx.DeleteSubgraphDocs(ctx, []string{"node_modules/vendor/thread-1.lock"}))
	assert.True(t, idx.isClustersDirty())

	stats = idx.Stats()
	assert.Equal(t, 0, stats.Docs)
	assert.Equal(t, 0, stats.Nodes)
	assert.Equal(t, 0, stats.Edges)
}

// Implements: PIDX-08
func TestUpsertSubgraphValidationAndQuotas(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name    string
		rec     EntityDoc
		wantErr error
	}{
		{
			name:    "empty ref",
			rec:     EntityDoc{Ref: "", Nodes: []Node{{ID: "a", Kind: KindEntity}}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "traversal ref",
			rec:     EntityDoc{Ref: "../bad", Nodes: []Node{{ID: "a", Kind: KindEntity}}},
			wantErr: ErrInvalidRef,
		},
		{
			name:    "empty node id",
			rec:     EntityDoc{Ref: "doc-1", Nodes: []Node{{ID: "", Kind: KindEntity}}},
			wantErr: ErrInvalidNode,
		},
		{
			name:    "invalid kind",
			rec:     EntityDoc{Ref: "doc-1", Nodes: []Node{{ID: "a", Kind: Kind("unknown")}}},
			wantErr: ErrInvalidNode,
		},
		{
			name: "invalid relation",
			rec: EntityDoc{
				Ref:   "doc-1",
				Nodes: []Node{{ID: "a", Kind: KindEntity}, {ID: "b", Kind: KindEntity}},
				Edges: []Edge{{SourceID: "a", TargetID: "b", Relation: "Bad-Relation!"}},
			},
			wantErr: ErrInvalidRelation,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			idx, err := Open(t.TempDir(), nil, WithNamespace("urn:blitz:plugins:test"))
			require.NoError(t, err)
			defer idx.Close()

			err = idx.UpsertSubgraph(ctx, []EntityDoc{tc.rec})
			require.ErrorIs(t, err, tc.wantErr)
		})
	}

	t.Run("enforces maxNodes and maxEdges quotas", func(t *testing.T) {
		t.Parallel()
		idx, err := Open(t.TempDir(), nil, WithMaxNodes(3), WithMaxEdges(2))
		require.NoError(t, err)
		defer idx.Close()

		require.NoError(t, idx.UpsertSubgraph(ctx, []EntityDoc{{
			Ref: "d1",
			Nodes: []Node{
				{ID: "n1", Kind: KindIssue},
				{ID: "n2", Kind: KindChannel},
			},
			Edges: []Edge{{SourceID: "n1", TargetID: "n2", Relation: "posted_in"}},
		}}))

		// Updating d1 in place stays within quota.
		require.NoError(t, idx.UpsertSubgraph(ctx, []EntityDoc{{
			Ref: "d1",
			Nodes: []Node{
				{ID: "n1", Kind: KindIssue, Label: "Updated"},
				{ID: "n2", Kind: KindChannel},
			},
			Edges: []Edge{{SourceID: "n1", TargetID: "n2", Relation: "posted_in"}},
		}}))

		// Adding 2 more nodes exceeds maxNodes=3.
		err = idx.UpsertSubgraph(ctx, []EntityDoc{{
			Ref: "d2",
			Nodes: []Node{
				{ID: "n3", Kind: KindRecord},
				{ID: "n4", Kind: KindRecord},
			},
		}})
		require.ErrorIs(t, err, ErrQuotaExceeded)

		// Adding 2 more edges exceeds maxEdges=2.
		err = idx.UpsertSubgraph(ctx, []EntityDoc{{
			Ref:   "d3",
			Nodes: []Node{{ID: "n3", Kind: KindRecord}},
			Edges: []Edge{
				{SourceID: "n3", TargetID: "n1", Relation: "links_to"},
				{SourceID: "n3", TargetID: "n2", Relation: "links_to"},
			},
		}})
		require.ErrorIs(t, err, ErrQuotaExceeded)
	})
}

// Implements: PIDX-08
func TestSubgraphConcurrentAndPurge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	idx, err := Open(t.TempDir(), nil, WithNamespace("urn:blitz:plugins:crm"))
	require.NoError(t, err)
	defer idx.Close()

	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := range 8 {
				ref := fmt.Sprintf("rec-%d-%d", worker, i)
				err := idx.UpsertSubgraph(ctx, []EntityDoc{{
					Ref: ref,
					Nodes: []Node{
						{ID: fmt.Sprintf("acct:%d:%d", worker, i), Label: "Account", Kind: KindRecord},
					},
				}})
				assert.NoError(t, err)
				_ = idx.Stats()
			}
		}(w)
	}
	wg.Wait()

	assert.Equal(t, 32, idx.Stats().Nodes)
	require.NoError(t, idx.PurgeNamespace(ctx))
	assert.Equal(t, 0, idx.Stats().Nodes)
	assert.Equal(t, 0, idx.Stats().Docs)
}
