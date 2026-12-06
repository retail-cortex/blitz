// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package engine

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func waitGraph(t *testing.T, w *Workspace, check func(api.GraphResult) bool) api.GraphResult {
	t.Helper()
	var got api.GraphResult
	require.Eventually(t, func() bool {
		res, err := w.QueryGraph(context.Background(), api.GraphQuery{Operation: "overview"})
		if err != nil {
			return false
		}
		got = res
		return check(res)
	}, 20*time.Second, 20*time.Millisecond)
	return got
}

func TestWorkspaceQueryGraphEndToEnd(t *testing.T) {
	ctx := context.Background()
	w, _ := openTestWith(t, func(c *config.Config) {
		dir := c.Tools.WorkspaceDir
		c.Search.IncludeIgnored = true // graph must still exclude gitignored / clutter / logs / profiles / csv

		write(t, dir, ".gitignore", "ignored_dir/\n*.log\n")
		write(t, dir, ".env", "API_SECRET=top-secret-value\n")
		write(t, dir, "node_modules/pkg/index.js", "export function depIgnored() {}\n")
		write(t, dir, "bazel-bin/out.go", "package main\nfunc BazelOut() {}\n")
		write(t, dir, "app.log", "ERROR failed connection\n")
		write(t, dir, "cpu.pprof", "profile bytes\n")
		write(t, dir, "data.csv", "id,name\n1,alice\n")
		write(t, dir, "ignored_dir/secret.go", "package ignored\nfunc GitIgnoredFunc() {}\n")

		// Multi-language workspace: Go + Markdown + Python + TS + SQL.
		write(t, dir, "pkg/auth/token.go", `package auth
// Implements: AUTH-01
// Handles zeppelin oauth handshake validation.
type TokenValidator interface { Validate() error }
type Service struct { TokenValidator }
func NewService() *Service { return &Service{} }
func (s *Service) Login() error { return s.Validate() }
`)
		write(t, dir, "pkg/api/handler.go", `package api
import "pkg/auth"
func HandleLogin() { auth.NewService() }
`)
		write(t, dir, "docs/architecture.md", `# Auth Design
Uses `+"`NewService`"+` and `+"`TokenValidator`"+` for AUTH-01.
See [Handler](../pkg/api/handler.go).
`)
		write(t, dir, "scripts/worker.py", `from pkg.auth import Service
class SyncWorker:
    def run(self):
        return True
`)
		write(t, dir, "web/client.ts", `import { api } from './api';
export function loginClient(): void {}
`)
		write(t, dir, "db/schema.sql", `CREATE TABLE users (id INT PRIMARY KEY);
CREATE TABLE sessions (id INT PRIMARY KEY, user_id INT REFERENCES users(id));
`)
		if _, err := exec.LookPath("git"); err == nil {
			gitRepo(t, dir)
		}
	})

	ov := waitGraph(t, w, func(r api.GraphResult) bool {
		return r.Stats != nil && r.Stats.Docs >= 6 && r.Stats.Nodes > 10
	})
	assert.Equal(t, "overview", ov.Operation)
	assert.NotNil(t, ov.Stats)
	assert.Greater(t, ov.Stats.ExtractedEdges, 0)
	assert.Greater(t, ov.Stats.Communities, 0)
	assert.NotEmpty(t, ov.Hubs)
	assert.NotEmpty(t, ov.Communities)
	assert.Contains(t, ov.Text, "Graph:")

	// Verify blocked/ignored/clutter/log/pprof/csv files are never in the graph.
	for _, excluded := range []string{".env", "depIgnored", "BazelOut", "app.log", "cpu.pprof", "data.csv", "GitIgnoredFunc"} {
		res, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: excluded})
		require.NoError(t, err)
		for _, n := range res.Nodes {
			assert.NotContains(t, n.Ref, ".env")
			assert.NotContains(t, n.Ref, "node_modules")
			assert.NotContains(t, n.Ref, "bazel-bin")
			assert.NotContains(t, n.Ref, "app.log")
			assert.NotContains(t, n.Ref, "cpu.pprof")
			assert.NotContains(t, n.Ref, "data.csv")
			assert.NotContains(t, n.Ref, "ignored_dir")
		}
	}

	// Hybrid GraphRAG: "handshake" only appears in a comment inside pkg/auth/token.go,
	// so search.Index finds pkg/auth/token.go as a hintRef and ResolveSeeds expands it.
	waitScanned(t, w, time.Time{})
	hyb, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "query", Query: "handshake", Depth: 2, TokenBudget: 2000})
	require.NoError(t, err)
	assert.Equal(t, "query", hyb.Operation)
	require.NotEmpty(t, hyb.Nodes)
	var sawAuthFile, sawLines bool
	for _, n := range hyb.Nodes {
		if n.Ref == "pkg/auth/token.go" {
			sawAuthFile = true
			if n.Line > 0 {
				assert.NotEmpty(t, n.Lines, "SRCH-41a lines window attached")
				sawLines = true
			}
		}
	}
	assert.True(t, sawAuthFile, "hybrid search seeded pkg/auth/token.go into graph traversal")
	assert.True(t, sawLines)

	// Neighbors operation + Relation filter.
	nbr, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "neighbors", Query: "HandleLogin", Relation: "defines"})
	require.NoError(t, err)
	assert.Equal(t, "neighbors", nbr.Operation)
	for _, e := range nbr.Edges {
		assert.Equal(t, "defines", e.Relation)
	}

	// ShortestPath operation.
	pathRes, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "path", Query: "docs/architecture.md", Target: "HandleLogin", Depth: 6})
	require.NoError(t, err)
	assert.Equal(t, "path", pathRes.Operation)
	assert.NotEmpty(t, pathRes.Nodes)
	assert.NotEmpty(t, pathRes.Edges)

	// Community operation.
	commRes, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "community", CommunityID: 0})
	require.NoError(t, err)
	assert.Equal(t, "community", commRes.Operation)
	assert.NotEmpty(t, commRes.Nodes)
	assert.Len(t, commRes.Communities, 1)

	// ReloadSearch toggling search.graph off and back on.
	withGraph := func(enabled, graphOn bool) *config.Config {
		cfg := *w.cfg
		cfg.Search.Enabled = enabled
		cfg.Search.Graph = graphOn
		return &cfg
	}

	w.ReloadSearch(withGraph(true, false))
	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview"})
	assert.ErrorIs(t, err, api.ErrGraphDisabled)

	w.ReloadSearch(withGraph(true, true))
	reloaded := waitGraph(t, w, func(r api.GraphResult) bool {
		return r.Stats != nil && r.Stats.Docs >= 6
	})
	assert.Greater(t, reloaded.Stats.Nodes, 10)

	w.ReloadSearch(withGraph(false, true))
	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview"})
	assert.ErrorIs(t, err, api.ErrGraphDisabled)
}

func TestWorkspaceGraphEnrichmentConcepts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MODENV_PREFIX", "")
	t.Chdir(t.TempDir())
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = t.TempDir()
	cfg.Session.StorageDir = t.TempDir()
	cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "a.json")
	cfg.Search.Enrich = true
	cfg.Search.EnrichModel = "describer"

	write(t, cfg.Tools.WorkspaceDir, "docs/overview.md", "# Overview\nDescribes the billing pipeline.\n")
	reply := `{"summary": "Billing overview.", "tags": ["billing"], "entities": [{"name": "BillingPipeline", "kind": "concept"}, {"name": "InvoiceLedger", "kind": "concept"}], "relations": [{"source": "BillingPipeline", "target": "InvoiceLedger", "relation": "related_to", "confidence": "INFERRED"}]}`
	describerLLM := runtime.NewMockLLM("describer", genai.NewContentFromText(reply, genai.RoleModel))

	w, err := Open(context.Background(), cfg, Options{
		Model: runtime.NewMockLLM("gemini-3.8-flash"),
		NewModel: func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
			if ref == "describer" {
				return describerLLM, nil
			}
			return runtime.NewMockLLM(ref), nil
		},
	})
	require.NoError(t, err)
	t.Cleanup(func() { w.Close() })

	// First scan populates enrichment; trigger a second scan so syncGraph sees the new conceptDigest.
	waitScanned(t, w, time.Time{})
	require.Equal(t, 1, w.SearchStatus().Enriched)
	require.NoError(t, w.Reindex())

	res := waitGraph(t, w, func(r api.GraphResult) bool {
		return r.Stats != nil && r.Stats.InferredEdges > 0
	})
	assert.Greater(t, res.Stats.InferredEdges, 0)

	q, err := w.QueryGraph(context.Background(), api.GraphQuery{Operation: "query", Query: "BillingPipeline"})
	require.NoError(t, err)
	var labels []string
	for _, n := range q.Nodes {
		labels = append(labels, n.Label)
	}
	assert.Contains(t, labels, "BillingPipeline")
	assert.Contains(t, labels, "InvoiceLedger")
}

func TestWorkspaceQueryGraphOperationsAndSources(t *testing.T) {
	ctx := context.Background()
	nb, err := json.Marshal(map[string]any{
		"nbformat": 4, "nbformat_minor": 5, "metadata": map[string]any{},
		"cells": []any{
			map[string]any{"cell_type": "markdown", "metadata": map[string]any{}, "source": "# Notebook Title\nExplains `ComputeLoss`."},
		},
	})
	require.NoError(t, err)

	var noteRef string
	w, _ := openTestWith(t, func(c *config.Config) {
		dir := c.Tools.WorkspaceDir
		write(t, dir, "pkg/math/loss.go", "package math\nfunc ComputeLoss() int { return 1 }\n")
		write(t, dir, "pkg/isolated/solo.go", "package isolated\nfunc SoloFn() {}\n")
		write(t, dir, "docs/plan.md", "# Migration Plan\nUses `ComputeLoss`.\n")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "analysis.ipynb"), nb, 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "report.pdf"), searchPDF(t, "Architecture", "Uses ComputeLoss"), 0o644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "blob.dat2"), []byte{0, 1, 2, 3}, 0o644))
		n, err := memory.SaveNote(memory.NotesDir(dir), "fact", "Notes on ComputeLoss design.")
		require.NoError(t, err)
		noteRef = n.Name
	})

	ov := waitGraph(t, w, func(r api.GraphResult) bool {
		return r.Stats != nil && r.Stats.Docs >= 6
	})
	assert.Equal(t, "overview", ov.Operation)

	cases := []struct {
		name        string
		q           api.GraphQuery
		wantErr     bool
		wantOp      string
		wantSummary string
	}{
		{
			name:   "empty operation with query defaults to query",
			q:      api.GraphQuery{Query: "ComputeLoss"},
			wantOp: "query",
		},
		{
			name:   "empty operation without query defaults to overview",
			q:      api.GraphQuery{},
			wantOp: "overview",
		},
		{
			name:    "unknown operation returns error",
			q:       api.GraphQuery{Operation: "bogus"},
			wantErr: true,
		},
		{
			name:        "query with no matching nodes",
			q:           api.GraphQuery{Operation: "query", Query: "NonExistentSymbolXYZ"},
			wantOp:      "query",
			wantSummary: "no matching nodes found",
		},
		{
			name:        "neighbors with no matching seed",
			q:           api.GraphQuery{Operation: "neighbors", Query: "NonExistentSeedXYZ"},
			wantOp:      "neighbors",
			wantSummary: "no matching seed node found",
		},
		{
			name:   "neighbors falls back to target",
			q:      api.GraphQuery{Operation: "neighbors", Target: "ComputeLoss"},
			wantOp: "neighbors",
		},
		{
			name:        "path with no path returns summary without error",
			q:           api.GraphQuery{Operation: "path", Query: "ComputeLoss", Target: "SoloFn"},
			wantOp:      "path",
			wantSummary: "no path found",
		},
		{
			name:   "path found with default depth",
			q:      api.GraphQuery{Operation: "path", Query: "docs/plan.md", Target: "ComputeLoss"},
			wantOp: "path",
		},
		{
			name:        "community not found",
			q:           api.GraphQuery{Operation: "community", CommunityID: 9999},
			wantOp:      "community",
			wantSummary: "community 9999 not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := w.QueryGraph(ctx, tc.q)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantOp, res.Operation)
			if tc.wantSummary != "" {
				assert.Equal(t, tc.wantSummary, res.Summary)
			}
		})
	}

	// Verify document (PDF/notebook) and note sources were synced into the graph.
	for _, ref := range []string{"analysis.ipynb", "report.pdf", noteRef} {
		res, err := w.QueryGraph(ctx, api.GraphQuery{Operation: "neighbors", Query: ref})
		require.NoError(t, err)
		assert.NotEmpty(t, res.Nodes, "expected %s in graph", ref)
	}

	// Disabled graph returns ErrGraphDisabled.
	disabledCfg := *w.cfg
	disabledCfg.Search.Graph = false
	w.ReloadSearch(&disabledCfg)
	_, err = w.QueryGraph(ctx, api.GraphQuery{Operation: "overview"})
	assert.ErrorIs(t, err, api.ErrGraphDisabled)
}

func TestConvertConceptsAndNodeLines(t *testing.T) {
	t.Run("convertConcepts", func(t *testing.T) {
		cases := []struct {
			name      string
			source    string
			ref       string
			entities  []search.EntityNote
			relations []search.RelationNote
			wantEnts  int
			wantRels  int
			wantEmpty bool
		}{
			{
				name:      "empty inputs",
				source:    "files",
				ref:       "a.md",
				wantEmpty: true,
			},
			{
				name:   "explicit kind, empty kind default, empty slug skipped, source:target, ambiguous and default confidence",
				source: "files",
				ref:    "docs/a.md",
				entities: []search.EntityNote{
					{Name: "AuthService", Kind: "service"},
					{Name: "ZeroTrust", Kind: ""},
					{Name: "---", Kind: "concept"},
				},
				relations: []search.RelationNote{
					{Source: "AuthService", Target: "sym:auth.Login", Relation: "calls", Confidence: "AMBIGUOUS"},
					{Source: "UnlistedConcept", Target: "ZeroTrust", Relation: "", Confidence: "BOGUS"},
					{Source: "---", Target: "ZeroTrust", Relation: "related_to", Confidence: "INFERRED"},
				},
				wantEnts: 2,
				wantRels: 4, // 2 file->concept edges + 2 valid relation edges
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ents, rels, digest := convertConcepts(tc.source, tc.ref, tc.entities, tc.relations)
				if tc.wantEmpty {
					assert.Empty(t, ents)
					assert.Empty(t, rels)
					assert.Empty(t, digest)
					return
				}
				assert.NotEmpty(t, digest)
				assert.Len(t, ents, tc.wantEnts)
				assert.Len(t, rels, tc.wantRels)
				assert.Equal(t, graph.Kind("service"), ents[0].Kind)
				assert.Equal(t, graph.KindConcept, ents[1].Kind)
				assert.Equal(t, graph.ConfAmbiguous, rels[2].Confidence)
				assert.Equal(t, "sym:auth.Login", rels[2].TargetID)
				assert.Equal(t, "concept:unlistedconcept", rels[3].SourceID)
				assert.Equal(t, graph.RelRelatedTo, rels[3].Relation)
				assert.Equal(t, graph.ConfInferred, rels[3].Confidence)
			})
		}
	})

	t.Run("nodeLines", func(t *testing.T) {
		cases := []struct {
			name string
			node graph.Node
			want string
		}{
			{"zero line", graph.Node{Source: api.SearchFiles, Ref: "a.go", Line: 0}, ""},
			{"empty ref", graph.Node{Source: api.SearchFiles, Ref: "", Line: 10}, ""},
			{"non-file memory note", graph.Node{Source: api.SearchNotes, Ref: "fact", Line: 5}, ""},
			{"saved plan note", graph.Node{Source: api.SearchNotes, Ref: plansDir + "/p.md", Line: 10}, "1-45"},
			{"file node", graph.Node{Source: api.SearchFiles, Ref: "a.go", Line: 30}, "5-65"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, nodeLines(tc.node))
			})
		}
	})
}
