// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"

	"github.com/retail-cortex/blitz/pkg/api"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Grapher queries the workspace knowledge graph; the engine supplies it.
type Grapher func(ctx context.Context, q api.GraphQuery) (api.GraphResult, error)

// SetGrapher supplies the graph_workspace tool's grapher; nil turns it off.
func (r *Registry) SetGrapher(g Grapher) {
	r.notesMu.Lock()
	defer r.notesMu.Unlock()
	r.workspaceGraph = g
}

func (r *Registry) getGrapher() Grapher {
	r.notesMu.Lock()
	defer r.notesMu.Unlock()
	return r.workspaceGraph
}

// GraphWorkspaceInput is what graph_workspace takes (Implements: PIDX-14).
type GraphWorkspaceInput struct {
	Operation   string `json:"operation,omitempty" jsonschema:"query, neighbors, path, overview, or community"`
	Query       string `json:"query,omitempty" jsonschema:"Search text, seed node, or path source query"`
	Target      string `json:"target,omitempty" jsonschema:"Destination node query for path, or fallback seed for neighbors"`
	Relation    string `json:"relation,omitempty" jsonschema:"Filter edges by relation name (for neighbors)"`
	Mode        string `json:"mode,omitempty" jsonschema:"bfs or dfs"`
	Depth       int    `json:"depth,omitempty" jsonschema:"Maximum traversal hops"`
	CommunityID int    `json:"community_id,omitempty" jsonschema:"Community ID for community operation"`
	TokenBudget int    `json:"token_budget,omitempty" jsonschema:"Maximum response token budget (default 1000)"`
	Namespace   string `json:"namespace,omitempty" jsonschema:"Optional URN namespace to query (for example urn:blitz:plugins:gmail); defaults strictly to the current workspace when omitted"`
}

// GraphWorkspaceOutput is graph_workspace's result.
type GraphWorkspaceOutput struct {
	Operation   string               `json:"operation,omitempty"`
	Summary     string               `json:"summary,omitempty"`
	Text        string               `json:"text,omitempty"`
	Nodes       []api.GraphNode      `json:"nodes,omitempty"`
	Edges       []api.GraphEdge      `json:"edges,omitempty"`
	Hubs        []api.GraphHub       `json:"hubs,omitempty"`
	Bridges     []api.GraphBridge    `json:"bridges,omitempty"`
	Surprises   []api.GraphSurprise  `json:"surprises,omitempty"`
	Communities []api.GraphCommunity `json:"communities,omitempty"`
	Stats       *api.GraphStats      `json:"stats,omitempty"`
	Truncated   bool                 `json:"truncated,omitempty"`
	Error       string               `json:"error,omitempty"`
}

// NewGraphWorkspaceTool is graph_workspace: structural and multi-hop queries
// over the workspace knowledge graph.
func NewGraphWorkspaceTool(r *Registry) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{
			Name:        "graph_workspace",
			Description: "Explore the workspace knowledge graph (architecture, call/import/spec relationships, impact radius, communities, and shortest paths between symbols or docs). Pass namespace (for example \"urn:blitz:plugins:gmail\") to query a trusted plugin's graph; omitted defaults strictly to the current workspace. Use for structural/multi-hop orientation; use search_workspace for passages and lsp for exact compiler definitions/references.",
		},
		func(ctx agent.Context, in GraphWorkspaceInput) (GraphWorkspaceOutput, error) {
			graph := r.getGrapher()
			if graph == nil {
				return GraphWorkspaceOutput{Error: api.ErrGraphDisabled.Error()}, nil
			}
			res, err := graph(ctx, api.GraphQuery{
				Operation:   in.Operation,
				Query:       in.Query,
				Target:      in.Target,
				Relation:    in.Relation,
				Mode:        in.Mode,
				Depth:       in.Depth,
				CommunityID: in.CommunityID,
				TokenBudget: in.TokenBudget,
				Namespace:   in.Namespace,
			})
			if err != nil {
				return GraphWorkspaceOutput{Error: err.Error()}, nil
			}
			return GraphWorkspaceOutput{
				Operation:   res.Operation,
				Summary:     res.Summary,
				Text:        res.Text,
				Nodes:       res.Nodes,
				Edges:       res.Edges,
				Hubs:        res.Hubs,
				Bridges:     res.Bridges,
				Surprises:   res.Surprises,
				Communities: res.Communities,
				Stats:       res.Stats,
				Truncated:   res.Truncated,
			}, nil
		},
	)
}
