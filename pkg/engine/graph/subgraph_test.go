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

// TestSubgraphURNConfinement verifies that forged cross-namespace URNs are
// never emitted verbatim by qualifyNodeID or nodeURN (Implements: PIDX-08).
func TestSubgraphURNConfinement(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const ns = "urn:blitz:plugins:gmail"
	idx, err := Open(t.TempDir(), nil, WithNamespace(ns))
	require.NoError(t, err)
	defer idx.Close()

	cases := []struct {
		name      string
		rawID     string
		wantExact string
	}{
		{
			name:      "in-namespace plugin URN preserved",
			rawID:     "urn:blitz:plugins:gmail/person/alice",
			wantExact: "urn:blitz:plugins:gmail/person/alice",
		},
		{
			name:      "in-namespace partition URN preserved",
			rawID:     "urn:blitz:plugins:gmail:inbox/msg/1",
			wantExact: "urn:blitz:plugins:gmail:inbox/msg/1",
		},
		{
			name:      "forged other plugin URN confined under namespace",
			rawID:     "urn:blitz:plugins:other/person/bob",
			wantExact: "urn:blitz:plugins:gmail/urn:blitz:plugins:other/person/bob",
		},
		{
			name:      "forged workspace URN confined under namespace",
			rawID:     "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111",
			wantExact: "urn:blitz:plugins:gmail/urn:blitz:workspaces:11111111-1111-4111-8111-111111111111",
		},
		{
			name:      "uppercase forged URN confined under namespace",
			rawID:     "URN:BLITZ:PLUGINS:OTHER/secret",
			wantExact: "urn:blitz:plugins:gmail/URN:BLITZ:PLUGINS:OTHER/secret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := idx.qualifyNodeID(tc.rawID)
			assert.Equal(t, tc.wantExact, got)
			assert.Equal(t, tc.wantExact, idx.nodeURN(Node{ID: tc.rawID}))
			assert.True(t, strings.HasPrefix(got, ns), "qualified ID %q must stay under %s", got, ns)
		})
	}

	// Upsert a forged cross-namespace node ID directly and verify stored/returned URN is confined.
	require.NoError(t, idx.UpsertSubgraph(ctx, []EntityDoc{{
		Source: "inbox",
		Ref:    "forged-doc",
		Nodes: []Node{{
			ID:    "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111",
			Label: "Forged Workspace Target",
			Kind:  KindEntity,
		}},
	}}))
	found, err := idx.SearchNodes(ctx, "Forged Workspace", 5)
	require.NoError(t, err)
	require.Len(t, found, 1)
	assert.Equal(t, ns, found[0].Namespace)
	assert.Equal(t, "urn:blitz:plugins:gmail/urn:blitz:workspaces:11111111-1111-4111-8111-111111111111", found[0].ID)
	assert.Equal(t, found[0].ID, found[0].URN)
}

// TestSubgraphPartitionAndDocumentIsolation verifies pinned document ownership,
// source-scoped deletion, cross-partition overwrite rejection, and ForSource
// query confinement (Implements: PIDX-08, PIDX-09, PIDX-10).
func TestSubgraphPartitionAndDocumentIsolation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	const ns = "urn:blitz:plugins:gmail"
	idx, err := Open(t.TempDir(), nil, WithNamespace(ns), WithPacer(indexer.UnthrottledPacer()))
	require.NoError(t, err)
	defer idx.Close()

	// Nodes carrying mismatched Source/Ref are pinned to their owning EntityDoc.
	require.NoError(t, idx.UpsertSubgraph(ctx, []EntityDoc{
		{
			Source: "inbox",
			Ref:    "shared-ref",
			Nodes: []Node{
				{ID: "inbox:alice", Label: "Alice Inbox", Kind: KindPerson, Source: "sent", Ref: "other-doc"},
				{ID: "inbox:msg1", Label: "Quarterly Report", Kind: KindMessage},
			},
			Edges: []Edge{
				{SourceID: "inbox:alice", TargetID: "inbox:msg1", Relation: "authored"},
			},
		},
		{
			Source: "sent",
			Ref:    "shared-ref",
			Nodes: []Node{
				{ID: "sent:bob", Label: "Bob Sent", Kind: KindPerson},
				{ID: "sent:msg2", Label: "Quarterly Report", Kind: KindMessage},
			},
			Edges: []Edge{
				{SourceID: "sent:bob", TargetID: "sent:msg2", Relation: "authored"},
			},
		},
	}))

	// Both partitions retain their own "shared-ref" document (no upsert clobbering).
	assert.Equal(t, 2, idx.Stats().Docs)
	assert.Equal(t, 4, idx.Stats().Nodes)

	// Verify node Source and Ref were pinned to "inbox" / "shared-ref".
	aliceNodes, err := idx.SearchNodes(ctx, "Alice Inbox", 5)
	require.NoError(t, err)
	require.Len(t, aliceNodes, 1)
	assert.Equal(t, "inbox", aliceNodes[0].Source)
	assert.Equal(t, "shared-ref", aliceNodes[0].Ref)

	// Cross-partition node ID collision is rejected without overwriting inbox's node.
	err = idx.UpsertSubgraph(ctx, []EntityDoc{{
		Source: "sent",
		Ref:    "hijack-doc",
		Nodes:  []Node{{ID: "inbox:alice", Label: "Hijacked Alice", Kind: KindPerson}},
	}})
	require.ErrorIs(t, err, ErrInvalidNode)

	aliceAfter, err := idx.SearchNodes(ctx, "Alice Inbox", 5)
	require.NoError(t, err)
	require.Len(t, aliceAfter, 1)
	assert.Equal(t, "inbox", aliceAfter[0].Source)

	// ForSource confines all query operations strictly to one partition.
	assert.Same(t, idx, idx.ForSource(""))
	var nilIdx *Index
	assert.Nil(t, nilIdx.ForSource("inbox"))

	inboxView := idx.ForSource("inbox")
	assert.Equal(t, 1, inboxView.Stats().Docs)
	assert.Equal(t, 2, inboxView.Stats().Nodes)
	assert.Equal(t, 1, inboxView.Stats().Edges)

	inboxSearch, err := inboxView.SearchNodes(ctx, "Quarterly", 5)
	require.NoError(t, err)
	require.Len(t, inboxSearch, 1)
	assert.Equal(t, "inbox", inboxSearch[0].Source)

	// Substring fallback path with sourceScope active.
	inboxSub, err := inboxView.SearchNodes(ctx, "lice", 5)
	require.NoError(t, err)
	require.Len(t, inboxSub, 1)
	assert.Equal(t, "inbox", inboxSub[0].Source)

	// ShortestPath in inbox view cannot reach sent nodes.
	_, err = inboxView.ShortestPath("inbox:alice", "sent:bob", 6)
	require.ErrorIs(t, err, ErrNoPath)

	// DeleteSubgraphDocsForSource removes only "inbox"'s shared-ref, preserving "sent".
	require.NoError(t, idx.DeleteSubgraphDocsForSource(ctx, "inbox", []string{"shared-ref"}))
	assert.Equal(t, 1, idx.Stats().Docs)
	assert.Equal(t, 2, idx.Stats().Nodes)
	assert.Equal(t, 0, idx.ForSource("inbox").Stats().Nodes)
	assert.Equal(t, 2, idx.ForSource("sent").Stats().Nodes)
}
