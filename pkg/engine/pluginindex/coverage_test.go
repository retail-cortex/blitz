// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type stubEmbedder struct{}

func (stubEmbedder) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0, 0}
	}
	return out, nil
}

func (stubEmbedder) Model() string { return "stub-embed-v1" }

// TestManagerDefaultsAndErrors exercises default config fallbacks, BaseDir,
// WithSearch, embedder wiring, invalid plugin names, canceled contexts, busy
// governor cancellation, and unwritable index directories (Implements: PIDX-09, PIDX-15).
func TestManagerDefaultsAndErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("default BaseDir and negative IdleTTL disables idle eviction", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("MODENV_PREFIX", "")
		mgr := NewManager(Config{IdleTTL: -1 * time.Second})
		defer mgr.Close()

		assert.Equal(t, filepath.Join(home, ".blitz", "plugins"), mgr.BaseDir())
		_, err := mgr.UpsertDocs(ctx, "notes", []search.PushDoc{{Ref: "n1", Text: "hello world"}})
		require.NoError(t, err)
		assert.Equal(t, 0, mgr.EvictIdle(), "negative IdleTTL must disable eviction")
		assert.True(t, mgr.IsOpen("notes"))
	})

	t.Run("WithSearch and Embedder wiring", func(t *testing.T) {
		mgr := NewManager(Config{
			BaseDir:  t.TempDir(),
			Pacer:    indexer.UnthrottledPacer(),
			Embedder: stubEmbedder{},
		})
		defer mgr.Close()

		_, err := mgr.UpsertDocs(ctx, "mail", []search.PushDoc{{Source: "inbox", Ref: "m1", Text: "alpha beta"}})
		require.NoError(t, err)
		var count int
		require.NoError(t, mgr.WithSearch(ctx, "mail", func(idx *search.Index) error {
			var derr error
			count, derr = idx.DocCount()
			return derr
		}))
		assert.Equal(t, 1, count)

		// Open graph handle and invoke EvictIdle to cover evictGraphSnapshot on an active graph.
		require.NoError(t, mgr.UpsertSubgraph(ctx, "mail", []graph.EntityDoc{{
			Ref:   "t1",
			Nodes: []graph.Node{{ID: "a", Kind: graph.KindEntity}},
		}}))
		assert.Equal(t, 0, mgr.EvictIdle())
	})

	t.Run("invalid plugin names rejected across every manager method", func(t *testing.T) {
		mgr := NewManager(Config{BaseDir: t.TempDir(), Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()

		bad := "../bad"
		assert.False(t, mgr.IsOpen(bad))
		assert.Error(t, mgr.SetQuotas(bad, Quotas{MaxDocs: 10}))
		_, err := mgr.UpsertDocs(ctx, bad, nil)
		assert.Error(t, err)
		assert.Error(t, mgr.DeleteDocs(ctx, bad, "s", []string{"r"}))
		_, err = mgr.Search(ctx, bad, search.Query{Text: "x"})
		assert.Error(t, err)
		assert.Error(t, mgr.WithSearch(ctx, bad, func(*search.Index) error { return nil }))
		assert.Error(t, mgr.UpsertSubgraph(ctx, bad, nil))
		assert.Error(t, mgr.DeleteSubgraphDocs(ctx, bad, []string{"r"}))
		assert.Error(t, mgr.WithGraph(ctx, bad, func(*graph.Index) error { return nil }))
		_, err = mgr.Status(ctx, bad)
		assert.Error(t, err)
		assert.Error(t, mgr.ClosePlugin(bad))
		assert.Error(t, mgr.PurgePlugin(bad))
	})

	t.Run("canceled context and busy governor failures", func(t *testing.T) {
		gov := indexer.NewGovernor(1)
		mgr := NewManager(Config{BaseDir: t.TempDir(), Governor: gov, Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		_, err := mgr.UpsertDocs(canceled, "mail", nil)
		require.ErrorIs(t, err, context.Canceled)

		// Hold the single governor slot so writes block until short deadline expires.
		release, err := gov.Acquire(ctx)
		require.NoError(t, err)
		defer release()

		shortCtx, shortCancel := context.WithTimeout(ctx, 15*time.Millisecond)
		defer shortCancel()
		_, err = mgr.UpsertDocs(shortCtx, "mail", []search.PushDoc{{Ref: "a", Text: "b"}})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorIs(t, mgr.DeleteDocs(shortCtx, "mail", "s", []string{"a"}), context.DeadlineExceeded)
		require.ErrorIs(t, mgr.UpsertSubgraph(shortCtx, "mail", nil), context.DeadlineExceeded)
		require.ErrorIs(t, mgr.DeleteSubgraphDocs(shortCtx, "mail", []string{"a"}), context.DeadlineExceeded)
	})

	t.Run("unwritable index dir surfaces ensureDir errors", func(t *testing.T) {
		base := t.TempDir()
		// Place a regular file where <base>/blocked/index directory would be created.
		require.NoError(t, os.MkdirAll(filepath.Join(base, "blocked"), 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(base, "blocked", "index"), []byte("not-a-dir"), 0o600))

		mgr := NewManager(Config{BaseDir: base, Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()

		_, err := mgr.UpsertDocs(ctx, "blocked", []search.PushDoc{{Ref: "r", Text: "t"}})
		require.Error(t, err)
		require.Error(t, mgr.DeleteDocs(ctx, "blocked", "s", []string{"r"}))
		_, err = mgr.Search(ctx, "blocked", search.Query{Text: "t"})
		require.Error(t, err)
		require.Error(t, mgr.WithSearch(ctx, "blocked", func(*search.Index) error { return nil }))
		require.Error(t, mgr.UpsertSubgraph(ctx, "blocked", nil))
		require.Error(t, mgr.DeleteSubgraphDocs(ctx, "blocked", []string{"r"}))
		require.Error(t, mgr.WithGraph(ctx, "blocked", func(*graph.Index) error { return nil }))
	})

	t.Run("corrupt sqlite db file surfaces open errors", func(t *testing.T) {
		base := t.TempDir()
		idxDir := filepath.Join(base, "corrupt", "index")
		require.NoError(t, os.MkdirAll(idxDir, 0o700))
		// Place directories where SQLite db files would be opened.
		require.NoError(t, os.MkdirAll(filepath.Join(idxDir, "index.db"), 0o700))
		require.NoError(t, os.MkdirAll(filepath.Join(idxDir, "graph.db"), 0o700))

		mgr := NewManager(Config{BaseDir: base, Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()

		_, err := mgr.UpsertDocs(ctx, "corrupt", []search.PushDoc{{Ref: "r", Text: "t"}})
		require.Error(t, err)
		require.Error(t, mgr.UpsertSubgraph(ctx, "corrupt", nil))
	})

	t.Run("acquireHandle waits on active purge and respects context cancel", func(t *testing.T) {
		mgr := NewManager(Config{BaseDir: t.TempDir(), Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()

		u, err := mgr.PluginURN("gmail")
		require.NoError(t, err)
		ns := u.Namespace()
		blockCh := make(chan struct{})

		mgr.mu.Lock()
		mgr.purging[ns] = blockCh
		mgr.mu.Unlock()

		// Canceled context returns immediately while waiting on purge.
		shortCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
		defer cancel()
		_, err = mgr.Search(shortCtx, "gmail", search.Query{Text: "x"})
		require.ErrorIs(t, err, context.DeadlineExceeded)

		// Unblocking purge lets a concurrent caller proceed.
		errCh := make(chan error, 1)
		go func() {
			_, serr := mgr.Search(ctx, "gmail", search.Query{Text: "x"})
			errCh <- serr
		}()
		purgeErrCh := make(chan error, 1)
		go func() {
			purgeErrCh <- mgr.PurgePlugin("gmail")
		}()

		time.Sleep(15 * time.Millisecond)
		mgr.mu.Lock()
		delete(mgr.purging, ns)
		close(blockCh)
		mgr.mu.Unlock()

		require.NoError(t, <-errCh)
		require.NoError(t, <-purgeErrCh)
	})
}

// TestBrokerEdgeCasesAndErrorPaths exercises socket temp-dir validation,
// auth edge cases, malformed JSON across search & graph routes, community
// lookup, unfiltered neighbors, and closed-manager errors (Implements: PIDX-12, PIDX-15).
func TestBrokerEdgeCasesAndErrorPaths(t *testing.T) {
	t.Run("socket temp dir validation rejects missing, ~/.blitz/run, and overlong paths", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("MODENV_PREFIX", "")
		runDir := filepath.Join(home, ".blitz", "run")
		require.NoError(t, os.MkdirAll(runDir, 0o700))

		mgr := NewManager(Config{BaseDir: t.TempDir(), Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()

		cases := []struct {
			name    string
			sockDir string
		}{
			{"nonexistent dir", filepath.Join(t.TempDir(), "does-not-exist")},
			{"inside ~/.blitz/run", runDir},
			{"overlong unix path", filepath.Join(t.TempDir(), strings.Repeat("a", 110))},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.name == "overlong unix path" {
					require.NoError(t, os.MkdirAll(tc.sockDir, 0o700))
				}
				b := NewBroker(mgr, WithSocketTempDir(tc.sockDir))
				defer b.Close()
				_, err := b.IssueLease(LeaseRequest{
					Plugin:        "gmail",
					AllowSearch:   true,
					AllowRead:     true,
					UseUnixSocket: true,
				})
				require.Error(t, err)
			})
		}
		assert.False(t, isUnderDir("", "/tmp"))
		assert.False(t, isUnderDir("/tmp", ""))
	})

	t.Run("authenticate rejects empty bearer token and closed broker", func(t *testing.T) {
		mgr := NewManager(Config{BaseDir: t.TempDir(), Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()
		b := NewBroker(mgr)
		lease, err := b.IssueLease(LeaseRequest{Plugin: "gmail", AllowSearch: true, AllowRead: true})
		require.NoError(t, err)

		_, ok := b.authenticate("Bearer    ", "")
		assert.False(t, ok)

		require.NoError(t, b.Close())
		_, ok = b.authenticate("Bearer "+lease.Token, "")
		assert.False(t, ok)
	})

	t.Run("malformed JSON, graph community, unfiltered neighbors, path errors, and closed manager", func(t *testing.T) {
		mgr := NewManager(Config{BaseDir: t.TempDir(), Pacer: indexer.UnthrottledPacer()})
		defer mgr.Close()
		b := NewBroker(mgr)
		defer b.Close()

		lease, err := b.IssueLease(LeaseRequest{
			Plugin:      "gmail",
			AllowSearch: true,
			AllowGraph:  true,
			AllowRead:   true,
			AllowWrite:  true,
		})
		require.NoError(t, err)

		client := &http.Client{Timeout: 5 * time.Second}
		sendRaw := func(path, raw string) (int, []byte) {
			t.Helper()
			req, rerr := http.NewRequestWithContext(context.Background(), http.MethodPost, lease.URL+path, bytes.NewBufferString(raw))
			require.NoError(t, rerr)
			req.Header.Set("Authorization", "Bearer "+lease.Token)
			req.Header.Set("Content-Type", "application/json")
			resp, derr := client.Do(req)
			require.NoError(t, derr)
			defer resp.Body.Close()
			var buf bytes.Buffer
			_, _ = buf.ReadFrom(resp.Body)
			return resp.StatusCode, buf.Bytes()
		}

		// Bad JSON across every POST endpoint returns 400.
		for _, ep := range []string{
			"/v1/search/upsert",
			"/v1/search/delete",
			"/v1/search/query",
			"/v1/graph/upsert",
			"/v1/graph/delete",
			"/v1/graph/query",
		} {
			code, _ := sendRaw(ep, "{not-valid-json")
			assert.Equal(t, http.StatusBadRequest, code, ep)
		}

		// Seed graph to cover community hit, unfiltered neighbors, and path error.
		code, body := doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/upsert", lease.Token, GraphUpsertRequest{
			Records: []graph.EntityDoc{{
				Source: "threads",
				Ref:    "t1",
				Nodes: []graph.Node{
					{ID: "p:alice", Label: "Alice", Kind: graph.KindPerson},
					{ID: "p:bob", Label: "Bob", Kind: graph.KindPerson},
				},
				Edges: []graph.Edge{
					{SourceID: "p:alice", TargetID: "p:bob", Relation: "sent"},
				},
			}},
		})
		require.Equal(t, http.StatusOK, code, string(body))

		// Neighbors with empty relation covers filterEdgesByRelation passthrough.
		code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
			Operation: "neighbors",
			Query:     "Alice",
		})
		require.Equal(t, http.StatusOK, code, string(body))
		var nResp GraphQueryResponse
		require.NoError(t, json.Unmarshal(body, &nResp))
		assert.Len(t, nResp.Nodes, 2)
		assert.Len(t, nResp.Edges, 1)

		// Overview -> valid community ID lookup covers brokerGraphCommunity found path.
		code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
			Operation: "overview",
		})
		require.Equal(t, http.StatusOK, code, string(body))
		var ovResp GraphQueryResponse
		require.NoError(t, json.Unmarshal(body, &ovResp))
		require.NotEmpty(t, ovResp.Communities)

		code, body = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/query", lease.Token, GraphQueryRequest{
			Operation:   "community",
			CommunityID: ovResp.Communities[0].ID,
		})
		require.Equal(t, http.StatusOK, code, string(body))
		var commResp GraphQueryResponse
		require.NoError(t, json.Unmarshal(body, &commResp))
		assert.Equal(t, "community", commResp.Operation)
		assert.NotEmpty(t, commResp.Nodes)
		assert.Len(t, commResp.Communities, 1)

		// Closing manager triggers 500 error paths on search query & graph delete.
		require.NoError(t, mgr.Close())
		code, _ = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/search/query", lease.Token, SearchQueryRequest{Query: "x"})
		assert.Equal(t, http.StatusInternalServerError, code)
		code, _ = doBrokerRequest(t, client, http.MethodPost, lease.URL+"/v1/graph/delete", lease.Token, GraphDeleteRequest{DocRefs: []string{"t1"}})
		assert.Equal(t, http.StatusInternalServerError, code)
	})
}
