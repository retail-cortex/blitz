// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"fmt"

	"github.com/retail-cortex/blitz/pkg/api"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Searcher searches the workspace's index (spec_035_search); the engine
// supplies it.
type Searcher func(ctx context.Context, q api.SearchQuery) (api.SearchResult, error)

// SetSearcher supplies the search_workspace tool's searcher; nil turns it
// off.
func (r *Registry) SetSearcher(s Searcher) {
	r.notesMu.Lock()
	defer r.notesMu.Unlock()
	r.workspaceSearch = s
}

func (r *Registry) getSearcher() Searcher {
	r.notesMu.Lock()
	defer r.notesMu.Unlock()
	return r.workspaceSearch
}

// SearchWorkspaceInput is what search_workspace takes (Implements: SRCH-41a, PIDX-14).
type SearchWorkspaceInput struct {
	Query      string   `json:"query" jsonschema:"Words and \"quoted phrases\" to find; identifiers and parts of names match too"`
	Sources    []string `json:"sources,omitempty" jsonschema:"Where to look: files, documents (PDFs and notebooks), chats, notes; default files and documents"`
	Limit      int      `json:"limit,omitempty" jsonschema:"Most results (default 20)"`
	Mode       string   `json:"mode,omitempty" jsonschema:"keyword, semantic (by meaning, when an embedding model is set) or hybrid; default hybrid with an embedding model, else keyword"`
	Folder     string   `json:"folder,omitempty" jsonschema:"Only the files and documents under this folder (relative to the workspace); default the whole workspace"`
	Namespaces []string `json:"namespaces,omitempty" jsonschema:"Optional URN namespaces to search or federate (for example urn:blitz:plugins:gmail); defaults strictly to the current workspace when omitted"`
}

// SearchWorkspaceHit is one item found: canonical URN provenance (namespace,
// urn), where (path:line for files), what section of it (a PDF's page), a
// recommended read_file line window (Implements: SRCH-41a, PIDX-14), and the
// lines around the match.
type SearchWorkspaceHit struct {
	Namespace string   `json:"namespace,omitempty"`
	URN       string   `json:"urn,omitempty"`
	Source    string   `json:"source"`
	Where     string   `json:"where"`
	Lines     string   `json:"lines,omitempty"`
	Title     string   `json:"title,omitempty"`
	Section   string   `json:"section,omitempty"`
	Snippet   string   `json:"snippet"`
	Summary   string   `json:"summary,omitempty"`
	Tags      []string `json:"tags,omitempty"`
}

// SearchWorkspaceOutput is search_workspace's result, best first.
type SearchWorkspaceOutput struct {
	Hits  []SearchWorkspaceHit `json:"hits"`
	Error string               `json:"error,omitempty"`
}

// NewSearchWorkspaceTool is search_workspace: ranked full-text search of
// the workspace's index (and optionally trusted plugin URN namespaces), one
// passage per item (Implements: SRCH-41a, PIDX-14).
func NewSearchWorkspaceTool(r *Registry) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{Name: "search_workspace", Description: "Search the whole workspace by words or meaning, ranked by relevance: its files, the text of its PDFs and notebooks, its past chats and its notes. Pass namespaces (for example [\"urn:blitz:plugins:gmail\"]) to search or federate trusted plugin indices; omitted defaults strictly to the current workspace. Returns the best passage of each item with its namespace, urn, where (path:line) and a lines range (start-end) for targeted read_file calls. Use it first to locate where a concept, feature or symbol is handled before reading large files; use grep for every exact match of a pattern."},
		func(ctx agent.Context, in SearchWorkspaceInput) (SearchWorkspaceOutput, error) {
			search := r.getSearcher()
			if search == nil {
				return SearchWorkspaceOutput{Error: api.ErrSearchDisabled.Error()}, nil
			}
			res, err := search(ctx, api.SearchQuery{
				Text:       in.Query,
				Sources:    in.Sources,
				Limit:      in.Limit,
				Mode:       in.Mode,
				Hidden:     true,
				Folder:     in.Folder,
				Namespaces: in.Namespaces,
			})
			if err != nil {
				return SearchWorkspaceOutput{Error: err.Error()}, nil
			}
			out := SearchWorkspaceOutput{Hits: make([]SearchWorkspaceHit, 0, len(res.Hits))}
			for _, h := range res.Hits {
				where := h.Ref
				var lines string
				if h.Source != api.SearchChats && h.Line > 0 {
					where = fmt.Sprintf("%s:%d", h.Ref, h.Line)
					lines = fmt.Sprintf("%d-%d", max(h.Line-25, 1), h.Line+35)
				}
				out.Hits = append(out.Hits, SearchWorkspaceHit{
					Namespace: h.Namespace,
					URN:       h.URN,
					Source:    h.Source,
					Where:     where,
					Lines:     lines,
					Title:     h.Title,
					Section:   h.Section,
					Snippet:   h.Snippet,
					Summary:   h.Summary,
					Tags:      h.Tags,
				})
			}
			return out, nil
		})
}
