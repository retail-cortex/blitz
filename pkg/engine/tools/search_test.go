// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSearchWorkspaceTool verifies search_workspace forwards namespaces,
// defaults strictly to workspace when omitted, and returns canonical namespace
// and URN fields alongside passages (Implements: SRCH-41a, PIDX-14).
func TestSearchWorkspaceTool(t *testing.T) {
	t.Run("disabled without searcher", func(t *testing.T) {
		r := &Registry{}
		out := runTool(t, toolOf(t)(NewSearchWorkspaceTool(r)), map[string]any{"query": "hello"})
		assert.Equal(t, api.ErrSearchDisabled.Error(), out["error"])
	})

	t.Run("forwards namespaces and maps hit provenance", func(t *testing.T) {
		r := &Registry{}
		var gotQuery api.SearchQuery
		r.SetSearcher(func(_ context.Context, q api.SearchQuery) (api.SearchResult, error) {
			gotQuery = q
			return api.SearchResult{
				Sources: []string{"files", "messages"},
				Hits: []api.SearchHit{
					{
						Namespace: "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111",
						URN:       "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111/files/pkg/a.go",
						Source:    api.SearchFiles,
						Ref:       "pkg/a.go",
						Line:      40,
						Snippet:   "func Foo()",
						Summary:   "Defines Foo",
						Tags:      []string{"go"},
					},
					{
						Namespace: "urn:blitz:plugins:gmail",
						URN:       "urn:blitz:plugins:gmail/messages/msg-9",
						Source:    "messages",
						Ref:       "msg-9",
						Title:     "Budget review",
						Snippet:   "See attached budget",
					},
				},
			}, nil
		})

		out := runTool(t, toolOf(t)(NewSearchWorkspaceTool(r)), map[string]any{
			"query":      "budget",
			"sources":    []any{"files"},
			"limit":      10,
			"mode":       "keyword",
			"folder":     "pkg",
			"namespaces": []any{"workspace", "urn:blitz:plugins:gmail"},
		})
		assert.Empty(t, errOf(out))
		assert.Equal(t, api.SearchQuery{
			Text:       "budget",
			Sources:    []string{"files"},
			Limit:      10,
			Mode:       "keyword",
			Hidden:     true,
			Folder:     "pkg",
			Namespaces: []string{"workspace", "urn:blitz:plugins:gmail"},
		}, gotQuery)

		hits, ok := out["hits"].([]any)
		require.True(t, ok)
		require.Len(t, hits, 2)

		h0 := hits[0].(map[string]any)
		assert.Equal(t, "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111", h0["namespace"])
		assert.Equal(t, "urn:blitz:workspaces:11111111-1111-4111-8111-111111111111/files/pkg/a.go", h0["urn"])
		assert.Equal(t, "pkg/a.go:40", h0["where"])
		assert.Equal(t, "15-75", h0["lines"])

		h1 := hits[1].(map[string]any)
		assert.Equal(t, "urn:blitz:plugins:gmail", h1["namespace"])
		assert.Equal(t, "urn:blitz:plugins:gmail/messages/msg-9", h1["urn"])
		assert.Equal(t, "msg-9", h1["where"])
		assert.Nil(t, h1["lines"])
	})

	t.Run("omitted namespaces defaults to nil", func(t *testing.T) {
		r := &Registry{}
		var gotQuery api.SearchQuery
		r.SetSearcher(func(_ context.Context, q api.SearchQuery) (api.SearchResult, error) {
			gotQuery = q
			return api.SearchResult{}, nil
		})
		out := runTool(t, toolOf(t)(NewSearchWorkspaceTool(r)), map[string]any{"query": "hello"})
		assert.Empty(t, errOf(out))
		assert.Empty(t, gotQuery.Namespaces)
	})

	t.Run("searcher error returned in output", func(t *testing.T) {
		r := &Registry{}
		r.SetSearcher(func(context.Context, api.SearchQuery) (api.SearchResult, error) {
			return api.SearchResult{}, errors.New("search failed")
		})
		out := runTool(t, toolOf(t)(NewSearchWorkspaceTool(r)), map[string]any{"query": "hello"})
		assert.Equal(t, "search failed", out["error"])
	})
}
