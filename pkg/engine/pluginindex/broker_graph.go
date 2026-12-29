// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/graph"
)

// GraphUpsertRequest is the JSON payload for POST /v1/graph/upsert
// (Implements: PIDX-12).
type GraphUpsertRequest struct {
	Namespace string            `json:"namespace,omitempty"`
	Records   []graph.EntityDoc `json:"records"`
}

// GraphDeleteRequest is the JSON payload for POST /v1/graph/delete
// (Implements: PIDX-12).
type GraphDeleteRequest struct {
	Namespace string   `json:"namespace,omitempty"`
	DocRefs   []string `json:"doc_refs"`
}

// GraphQueryRequest is the JSON payload for POST /v1/graph/query
// (Implements: PIDX-12).
type GraphQueryRequest struct {
	Namespace   string `json:"namespace,omitempty"`
	Operation   string `json:"operation,omitempty"`
	Query       string `json:"query,omitempty"`
	Target      string `json:"target,omitempty"`
	Relation    string `json:"relation,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Depth       int    `json:"depth,omitempty"`
	CommunityID int    `json:"community_id,omitempty"`
	TokenBudget int    `json:"token_budget,omitempty"`
}

// GraphQueryResponse is the JSON response for POST /v1/graph/query
// (Implements: PIDX-12).
type GraphQueryResponse struct {
	Operation   string            `json:"operation"`
	Namespace   string            `json:"namespace"`
	Summary     string            `json:"summary,omitempty"`
	Text        string            `json:"text,omitempty"`
	Nodes       []graph.Node      `json:"nodes,omitempty"`
	Edges       []graph.Edge      `json:"edges,omitempty"`
	Communities []graph.Community `json:"communities,omitempty"`
	Stats       *graph.Stats      `json:"stats,omitempty"`
	Truncated   bool              `json:"truncated,omitempty"`
}

func (b *Broker) handleGraphUpsert(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	var req GraphUpsertRequest
	if !b.decodeJSON(w, r, &req) {
		return
	}
	partition, err := validateLeaseNamespace(lease, req.Namespace)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	records := make([]graph.EntityDoc, len(req.Records))
	for i, rec := range req.Records {
		if err := validateGraphEntityDoc(lease, partition, rec); err != nil {
			writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
			return
		}
		if partition != "" {
			rec.Source = partition
		}
		records[i] = rec
	}
	if err := b.mgr.UpsertSubgraph(r.Context(), lease.plugin, records); err != nil {
		writeIndexError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"upserted": len(records)})
}

func validateGraphEntityDoc(lease *activeLease, partition string, rec graph.EntityDoc) error {
	if err := validatePartitionRef(lease, partition, rec.Ref); err != nil {
		return err
	}
	if err := validatePartitionSource(partition, "record", rec.Source); err != nil {
		return err
	}
	for _, n := range rec.Nodes {
		if err := validateGraphNode(lease, partition, n); err != nil {
			return err
		}
	}
	for _, e := range rec.Edges {
		if err := validateGraphEdge(lease, partition, e); err != nil {
			return err
		}
	}
	return nil
}

func validatePartitionSource(partition, kind, raw string) error {
	if partition == "" {
		return nil
	}
	if src := strings.TrimSpace(raw); src != "" && src != partition {
		return fmt.Errorf("%w: %s source %q conflicts with namespace partition %q", errNamespaceForbidden, kind, raw, partition)
	}
	return nil
}

func validateGraphNode(lease *activeLease, partition string, n graph.Node) error {
	if err := validatePartitionNamespace(lease, partition, n.Namespace); err != nil {
		return err
	}
	if err := validatePartitionNamespace(lease, partition, n.URN); err != nil {
		return err
	}
	if err := validatePartitionRef(lease, partition, n.Ref); err != nil {
		return err
	}
	if err := validatePartitionRef(lease, partition, n.ID); err != nil {
		return err
	}
	return validatePartitionSource(partition, "node", n.Source)
}

func validateGraphEdge(lease *activeLease, partition string, e graph.Edge) error {
	if err := validatePartitionRef(lease, partition, e.SourceID); err != nil {
		return err
	}
	if err := validatePartitionRef(lease, partition, e.TargetID); err != nil {
		return err
	}
	return validatePartitionRef(lease, partition, e.DocRef)
}

func (b *Broker) handleGraphDelete(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	var req GraphDeleteRequest
	if !b.decodeJSON(w, r, &req) {
		return
	}
	partition, err := validateLeaseNamespace(lease, req.Namespace)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	for _, ref := range req.DocRefs {
		if err := validatePartitionRef(lease, partition, ref); err != nil {
			writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
			return
		}
	}
	if err := b.mgr.DeleteSubgraphDocsForSource(r.Context(), lease.plugin, partition, req.DocRefs); err != nil {
		writeIndexError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": len(req.DocRefs)})
}

func (b *Broker) handleGraphQuery(w http.ResponseWriter, r *http.Request, lease *activeLease) {
	var req GraphQueryRequest
	if !b.decodeJSON(w, r, &req) {
		return
	}
	partition, err := validateLeaseNamespace(lease, req.Namespace)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, "namespace_forbidden", err.Error())
		return
	}
	var resp GraphQueryResponse
	err = b.mgr.WithGraph(r.Context(), lease.plugin, func(g *graph.Index) error {
		var qerr error
		resp, qerr = executeBrokerGraphQuery(r.Context(), g.ForSource(partition), lease.urnPrefix, req)
		return qerr
	})
	if err != nil {
		writeIndexError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func executeBrokerGraphQuery(ctx context.Context, g *graph.Index, ns string, req GraphQueryRequest) (GraphQueryResponse, error) {
	op := resolveGraphOp(req)
	switch op {
	case "overview":
		return brokerGraphOverview(g, ns), nil
	case "query":
		return brokerGraphQuery(ctx, g, ns, req), nil
	case "neighbors":
		return brokerGraphNeighbors(ctx, g, ns, req), nil
	case "path":
		return brokerGraphPath(g, ns, req)
	case "community":
		return brokerGraphCommunity(g, ns, req.CommunityID), nil
	default:
		return GraphQueryResponse{}, fmt.Errorf("%w: unknown graph operation %q", errBadRequest, req.Operation)
	}
}

func resolveGraphOp(req GraphQueryRequest) string {
	op := strings.ToLower(strings.TrimSpace(req.Operation))
	if op != "" {
		return op
	}
	if strings.TrimSpace(req.Query) != "" {
		return "query"
	}
	return "overview"
}

func brokerGraphOverview(g *graph.Index, ns string) GraphQueryResponse {
	stats := g.Stats()
	return GraphQueryResponse{
		Operation:   "overview",
		Namespace:   ns,
		Summary:     fmt.Sprintf("%d docs, %d nodes, %d edges, %d communities", stats.Docs, stats.Nodes, stats.Edges, stats.Communities),
		Communities: g.Communities(12),
		Stats:       &stats,
	}
}

func brokerGraphQuery(ctx context.Context, g *graph.Index, ns string, req GraphQueryRequest) GraphQueryResponse {
	seeds := g.ResolveSeeds(ctx, req.Query, nil, 5)
	if len(seeds) == 0 {
		return GraphQueryResponse{Operation: "query", Namespace: ns, Summary: "no matching nodes found"}
	}
	sub := g.Neighborhood(seeds, req.Mode, req.Depth, req.TokenBudget)
	return GraphQueryResponse{
		Operation: "query",
		Namespace: ns,
		Summary:   fmt.Sprintf("%d nodes, %d edges from %d seeds", len(sub.Nodes), len(sub.Edges), len(seeds)),
		Text:      sub.Text,
		Nodes:     sub.Nodes,
		Edges:     sub.Edges,
		Truncated: sub.Truncated,
	}
}

func brokerGraphNeighbors(ctx context.Context, g *graph.Index, ns string, req GraphQueryRequest) GraphQueryResponse {
	seedQuery := cmp.Or(strings.TrimSpace(req.Query), strings.TrimSpace(req.Target))
	seeds := g.ResolveSeeds(ctx, seedQuery, nil, 3)
	if len(seeds) == 0 {
		return GraphQueryResponse{Operation: "neighbors", Namespace: ns, Summary: "no matching seed node found"}
	}
	sub := g.Neighborhood(seeds, req.Mode, 1, req.TokenBudget)
	nodes, edges := filterEdgesByRelation(seeds, sub.Nodes, sub.Edges, req.Relation)
	return GraphQueryResponse{
		Operation: "neighbors",
		Namespace: ns,
		Summary:   fmt.Sprintf("%d nodes, %d edges", len(nodes), len(edges)),
		Text:      sub.Text,
		Nodes:     nodes,
		Edges:     edges,
		Truncated: sub.Truncated,
	}
}

func brokerGraphPath(g *graph.Index, ns string, req GraphQueryRequest) (GraphQueryResponse, error) {
	maxHops := req.Depth
	if maxHops <= 0 {
		maxHops = 6
	}
	pr, err := g.ShortestPath(req.Query, req.Target, maxHops)
	if errors.Is(err, graph.ErrNoPath) {
		return GraphQueryResponse{Operation: "path", Namespace: ns, Summary: "no path found"}, nil
	}
	if err != nil {
		return GraphQueryResponse{}, err
	}
	return GraphQueryResponse{
		Operation: "path",
		Namespace: ns,
		Summary:   fmt.Sprintf("%d hops", pr.Hops),
		Nodes:     pr.Nodes,
		Edges:     pr.Edges,
	}, nil
}

func brokerGraphCommunity(g *graph.Index, ns string, cid int) GraphQueryResponse {
	c, nodes, ok := g.Community(cid)
	if !ok {
		return GraphQueryResponse{Operation: "community", Namespace: ns, Summary: "community not found"}
	}
	return GraphQueryResponse{
		Operation:   "community",
		Namespace:   ns,
		Summary:     fmt.Sprintf("#%d %s (%d nodes)", c.ID, c.Label, c.Size),
		Nodes:       nodes,
		Communities: []graph.Community{c},
	}
}

func filterEdgesByRelation(seeds []string, nodes []graph.Node, edges []graph.Edge, relation string) ([]graph.Node, []graph.Edge) {
	rel := strings.TrimSpace(relation)
	if rel == "" {
		return nodes, edges
	}
	keep := make(map[string]bool, len(seeds))
	for _, s := range seeds {
		keep[s] = true
	}
	var filteredEdges []graph.Edge
	for _, e := range edges {
		if strings.EqualFold(string(e.Relation), rel) {
			filteredEdges = append(filteredEdges, e)
			keep[e.SourceID] = true
			keep[e.TargetID] = true
		}
	}
	var filteredNodes []graph.Node
	for _, n := range nodes {
		if keep[n.ID] {
			filteredNodes = append(filteredNodes, n)
		}
	}
	return filteredNodes, filteredEdges
}
