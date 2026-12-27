// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/graph"
	pkgignore "github.com/retail-cortex/blitz/pkg/engine/ignore"
	"github.com/retail-cortex/blitz/pkg/engine/search"
)

// syncGraph synchronizes the workspace knowledge graph with tracked files,
// documents (PDFs and notebooks), and notes. It reuses the single-pass
// discovery cache from PhaseDiscovering and bulk-fetches enriched concepts
// in one SQL query (Implements: PIDX-07).
// maxGraphFileBytes caps how much of any single file the knowledge graph reads.
const maxGraphFileBytes int64 = 256 << 10

func (w *Workspace) externalRootFor(ref string) string {
	return matchingSlashRoot(filepath.ToSlash(ref), w.externalRootSlashes())
}

func (w *Workspace) syncGraph(ctx context.Context, st *searchState) {
	if st == nil || st.graph == nil || ctx.Err() != nil {
		return
	}
	discovered, err := st.discoveredFiles(ctx, w)
	if err != nil {
		if ctx.Err() == nil {
			slog.Warn("knowledge graph file listing failed", "error", err)
		}
		return
	}

	var allConcepts map[string]search.DocConcepts
	if st.settings.Enrich && st.index != nil {
		if m, err := st.index.AllConcepts(ctx); err == nil {
			allConcepts = m
		}
	}

	maxFileSize := w.maxFileSizeBytes()
	graphCap := maxGraphFileBytes
	if maxFileSize > 0 && maxFileSize < graphCap {
		graphCap = maxFileSize
	}
	docs := make([]graph.DocInput, 0, len(discovered))

	for _, f := range discovered {
		if ctx.Err() != nil {
			return
		}
		if f.ignored {
			continue
		}
		p := f.ref
		source := api.SearchFiles
		if isDocument(p) {
			source = api.SearchDocuments
		}
		relPath := w.searchRelPath(p)
		if pkgignore.SkipForGraph(relPath, "") || !w.searchAllowed(source, p) {
			continue
		}
		if f.size > graphCap && (source != api.SearchDocuments || (maxFileSize > 0 && f.size > maxFileSize)) {
			continue
		}
		docs = append(docs, w.buildGraphDoc(ctx, st, source, p, f.size, f.modified.UnixNano(), graphCap, allConcepts))
	}

	noteItems, err := (noteSource{w: w, root: st.root}).List(ctx)
	if err == nil {
		for _, it := range noteItems {
			if ctx.Err() != nil {
				return
			}
			if pkgignore.SkipForGraph(it.Ref, "") || !w.searchAllowed(api.SearchNotes, it.Ref) {
				continue
			}
			if it.Size > graphCap {
				continue
			}
			docs = append(docs, w.buildGraphDoc(ctx, st, api.SearchNotes, it.Ref, it.Size, it.Modified.UnixNano(), graphCap, allConcepts))
		}
	}

	if err := st.graph.Sync(ctx, docs); err != nil && ctx.Err() == nil {
		slog.Warn("knowledge graph sync failed", "error", err)
	}
}

func (w *Workspace) buildGraphDoc(ctx context.Context, st *searchState, source, ref string, size, mtime int64, maxFileSize int64, allConcepts map[string]search.DocConcepts) graph.DocInput {
	rootDir := w.externalRootFor(ref)
	relPath := w.searchRelPath(ref)
	var entities []search.EntityNote
	var relations []search.RelationNote
	if len(allConcepts) > 0 {
		if c, ok := allConcepts[search.ConceptKey(source, ref)]; ok {
			entities, relations = c.Entities, c.Relations
		}
	}
	cEntities, cRelations, conceptDigest := convertConceptsScoped(rootDir, source, ref, entities, relations)
	hash := fmt.Sprintf("%d:%d:%s", size, mtime, conceptDigest)

	src, docRef := source, ref
	readFn := func() (string, error) {
		switch src {
		case api.SearchDocuments:
			doc, err := (documentSource{w: w, root: st.root}).Read(ctx, docRef)
			if err != nil {
				return "", err
			}
			if int64(len(doc.Text)) > maxGraphFileBytes {
				doc.Text = doc.Text[:maxGraphFileBytes]
			}
			return doc.Text, nil
		case api.SearchNotes:
			doc, err := (noteSource{w: w, root: st.root}).Read(ctx, docRef)
			return doc.Text, err
		default:
			data, err := w.readFileCapped(st.root, docRef, maxFileSize)
			if err != nil {
				return "", err
			}
			if isBinary(data) {
				return "", search.ErrSkip
			}
			return string(data), nil
		}
	}

	return graph.DocInput{
		Source:    src,
		Ref:       docRef,
		RootDir:   rootDir,
		RelPath:   relPath,
		Title:     docRef,
		Hash:      hash,
		Read:      readFn,
		Entities:  cEntities,
		Relations: cRelations,
	}
}

func convertConcepts(source, ref string, entities []search.EntityNote, relations []search.RelationNote) ([]graph.ConceptEntity, []graph.ConceptRelation, string) {
	return convertConceptsScoped("", source, ref, entities, relations)
}

func convertConceptsScoped(rootDir, source, ref string, entities []search.EntityNote, relations []search.RelationNote) ([]graph.ConceptEntity, []graph.ConceptRelation, string) {
	if len(entities) == 0 && len(relations) == 0 {
		return nil, nil, ""
	}
	raw, _ := json.Marshal(struct {
		E []search.EntityNote   `json:"e,omitempty"`
		R []search.RelationNote `json:"r,omitempty"`
	}{E: entities, R: relations})
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:8])

	fileID := "file:" + ref
	idByName := make(map[string]string, len(entities))
	outEnts := make([]graph.ConceptEntity, 0, len(entities))
	outRels := make([]graph.ConceptRelation, 0, len(entities)+len(relations))

	conceptPrefix := "concept:"
	if rootDir != "" {
		conceptPrefix = "concept:ext:" + rootDir + "::"
	}

	for _, e := range entities {
		slug := conceptSlug(e.Name)
		if slug == "" {
			continue
		}
		id := conceptPrefix + slug
		idByName[strings.ToLower(e.Name)] = id
		kind := graph.Kind(e.Kind)
		if kind == "" {
			kind = graph.KindConcept
		}
		outEnts = append(outEnts, graph.ConceptEntity{
			ID:    id,
			Label: e.Name,
			Kind:  kind,
		})
		if source != "" && ref != "" {
			outRels = append(outRels, graph.ConceptRelation{
				SourceID:   fileID,
				TargetID:   id,
				Relation:   graph.RelRelatedTo,
				Confidence: graph.ConfInferred,
				Weight:     0.6,
			})
		}
	}

	resolveEndpoint := func(name string) string {
		if id, ok := idByName[strings.ToLower(name)]; ok {
			return id
		}
		if strings.Contains(name, ":") {
			return name
		}
		if slug := conceptSlug(name); slug != "" {
			return conceptPrefix + slug
		}
		return ""
	}

	for _, r := range relations {
		srcID := resolveEndpoint(r.Source)
		tgtID := resolveEndpoint(r.Target)
		if srcID == "" || tgtID == "" {
			continue
		}
		rel := graph.Relation(r.Relation)
		if rel == "" {
			rel = graph.RelRelatedTo
		}
		conf := graph.Confidence(r.Confidence)
		if conf != graph.ConfInferred && conf != graph.ConfAmbiguous {
			conf = graph.ConfInferred
		}
		outRels = append(outRels, graph.ConceptRelation{
			SourceID:   srcID,
			TargetID:   tgtID,
			Relation:   rel,
			Confidence: conf,
			Weight:     0.6,
		})
	}

	return outEnts, outRels, digest
}

func conceptSlug(s string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// QueryGraph queries the workspace or a trusted plugin's knowledge graph
// (query, neighbors, path, overview, or community), fusing hybrid search
// with graph traversal for "query" (Implements: PIDX-10). Empty Namespace
// defaults strictly to the current workspace URN.
func (w *Workspace) QueryGraph(ctx context.Context, q api.GraphQuery) (api.GraphResult, error) {
	target, err := w.resolveNamespaceTarget(q.Namespace)
	if err != nil {
		return api.GraphResult{}, err
	}
	if !target.isWorkspace {
		return w.queryPluginGraph(ctx, target, q)
	}
	st, release := w.acquireSearch()
	if st == nil || st.graph == nil {
		if release != nil {
			release()
		}
		return api.GraphResult{}, api.ErrGraphDisabled
	}
	defer release()

	return w.dispatchGraphQuery(ctx, st.graph, func() []string {
		return workspaceGraphHints(ctx, st.index, q.Query)
	}, q)
}

func (w *Workspace) dispatchGraphQuery(ctx context.Context, g *graph.Index, hintFn func() []string, q api.GraphQuery) (api.GraphResult, error) {
	op := strings.ToLower(strings.TrimSpace(q.Operation))
	if op == "" {
		if strings.TrimSpace(q.Query) != "" {
			op = "query"
		} else {
			op = "overview"
		}
	}

	switch op {
	case "query":
		var hintRefs []string
		if hintFn != nil {
			hintRefs = hintFn()
		}
		return queryGraphHybridOn(ctx, g, hintRefs, q), nil
	case "neighbors":
		return queryGraphNeighborsOn(ctx, g, q), nil
	case "path":
		return queryGraphPathOn(g, q)
	case "overview":
		return queryGraphOverviewOn(ctx, g), nil
	case "community":
		return queryGraphCommunityOn(g, q), nil
	default:
		return api.GraphResult{}, fmt.Errorf("unknown graph operation %q (query, neighbors, path, overview or community)", q.Operation)
	}
}

func workspaceGraphHints(ctx context.Context, idx *search.Index, query string) []string {
	if idx == nil || strings.TrimSpace(query) == "" {
		return nil
	}
	hits, err := idx.Search(ctx, search.Query{
		Text:    query,
		Sources: []string{api.SearchFiles, api.SearchDocuments, api.SearchNotes},
		Limit:   10,
		Hidden:  true,
	})
	if err != nil {
		return nil
	}
	return uniqueHitRefs(hits)
}

func uniqueHitRefs(hits []search.Hit) []string {
	seen := make(map[string]bool, len(hits))
	var refs []string
	for _, h := range hits {
		if h.Ref != "" && !seen[h.Ref] {
			seen[h.Ref] = true
			refs = append(refs, h.Ref)
		}
	}
	return refs
}

func queryGraphHybridOn(ctx context.Context, g *graph.Index, hintRefs []string, q api.GraphQuery) api.GraphResult {
	seeds := g.ResolveSeeds(ctx, q.Query, hintRefs, 5)
	if len(seeds) == 0 {
		return api.GraphResult{
			Operation: "query",
			Summary:   "no matching nodes found",
			Text:      fmt.Sprintf("No matching graph nodes found for %q.", q.Query),
		}
	}
	sub := g.Neighborhood(seeds, q.Mode, q.Depth, q.TokenBudget)
	return api.GraphResult{
		Operation: "query",
		Summary:   fmt.Sprintf("%d nodes, %d edges from %d seeds", len(sub.Nodes), len(sub.Edges), len(seeds)),
		Text:      sub.Text,
		Nodes:     toAPIGraphNodes(sub.Nodes),
		Edges:     toAPIGraphEdges(sub.Edges),
		Truncated: sub.Truncated,
	}
}

func queryGraphNeighborsOn(ctx context.Context, g *graph.Index, q api.GraphQuery) api.GraphResult {
	seedQuery := cmp.Or(strings.TrimSpace(q.Query), strings.TrimSpace(q.Target))
	seeds := g.ResolveSeeds(ctx, seedQuery, nil, 3)
	if len(seeds) == 0 {
		return api.GraphResult{
			Operation: "neighbors",
			Summary:   "no matching seed node found",
			Text:      fmt.Sprintf("No matching seed node found for %q.", seedQuery),
		}
	}
	sub := g.Neighborhood(seeds, q.Mode, 1, q.TokenBudget)
	nodes := sub.Nodes
	edges := sub.Edges
	text := sub.Text

	if rel := strings.TrimSpace(q.Relation); rel != "" {
		var filteredEdges []graph.Edge
		keepNodes := make(map[string]bool, len(seeds))
		for _, s := range seeds {
			keepNodes[s] = true
		}
		for _, e := range edges {
			if strings.EqualFold(string(e.Relation), rel) {
				filteredEdges = append(filteredEdges, e)
				keepNodes[e.SourceID] = true
				keepNodes[e.TargetID] = true
			}
		}
		var filteredNodes []graph.Node
		for _, n := range nodes {
			if keepNodes[n.ID] {
				filteredNodes = append(filteredNodes, n)
			}
		}
		nodes = filteredNodes
		edges = filteredEdges
		text = renderSubgraphText(nodes, edges)
	}

	return api.GraphResult{
		Operation: "neighbors",
		Summary:   fmt.Sprintf("%d nodes, %d edges", len(nodes), len(edges)),
		Text:      text,
		Nodes:     toAPIGraphNodes(nodes),
		Edges:     toAPIGraphEdges(edges),
		Truncated: sub.Truncated,
	}
}

func queryGraphPathOn(g *graph.Index, q api.GraphQuery) (api.GraphResult, error) {
	maxHops := q.Depth
	if maxHops <= 0 {
		maxHops = 6
	}
	pr, err := g.ShortestPath(q.Query, q.Target, maxHops)
	if errors.Is(err, graph.ErrNoPath) {
		return api.GraphResult{
			Operation: "path",
			Summary:   "no path found",
			Text:      fmt.Sprintf("No path found between %q and %q within %d hops.", q.Query, q.Target, maxHops),
		}, nil
	}
	if err != nil {
		return api.GraphResult{}, err
	}
	return api.GraphResult{
		Operation: "path",
		Summary:   fmt.Sprintf("%d hops", pr.Hops),
		Text:      renderSubgraphText(pr.Nodes, pr.Edges),
		Nodes:     toAPIGraphNodes(pr.Nodes),
		Edges:     toAPIGraphEdges(pr.Edges),
	}, nil
}

func queryGraphOverviewOn(ctx context.Context, g *graph.Index) api.GraphResult {
	gs := g.Stats()
	hubs := g.Hubs(10)
	bridges := g.BridgesCtx(ctx, 5)
	surprises := g.Surprises(8)

	comms := g.Communities(12)

	apiStats := &api.GraphStats{
		Nodes:          gs.Nodes,
		Edges:          gs.Edges,
		Communities:    gs.Communities,
		Docs:           gs.Docs,
		ExtractedEdges: gs.ExtractedEdges,
		InferredEdges:  gs.InferredEdges,
		AmbiguousEdges: gs.AmbiguousEdges,
	}
	apiHubs := toAPIGraphHubs(hubs)
	apiBridges := toAPIGraphBridges(bridges)
	apiSurprises := toAPIGraphSurprises(surprises)
	apiComms := toAPIGraphCommunities(comms)

	var sb strings.Builder
	fmt.Fprintf(&sb, "Graph: %d docs, %d nodes, %d edges (%d extracted, %d inferred, %d ambiguous), %d communities\n",
		gs.Docs, gs.Nodes, gs.Edges, gs.ExtractedEdges, gs.InferredEdges, gs.AmbiguousEdges, gs.Communities)
	if len(apiComms) > 0 {
		sb.WriteString("Top communities:\n")
		for _, c := range apiComms {
			fmt.Fprintf(&sb, "- #%d %s (size=%d, cohesion=%.2f)\n", c.ID, c.Label, c.Size, c.Cohesion)
		}
	}
	if len(apiHubs) > 0 {
		sb.WriteString("Top hubs:\n")
		for _, h := range apiHubs {
			fmt.Fprintf(&sb, "- %s [%s] (%s:%d, degree=%d)\n", h.Label, h.Kind, h.Ref, h.Line, h.Degree)
		}
	}
	if len(apiBridges) > 0 {
		sb.WriteString("Top bridges:\n")
		for _, b := range apiBridges {
			fmt.Fprintf(&sb, "- %s [%s] (%s:%d, score=%.2f)\n", b.Label, b.Kind, b.Ref, b.Line, b.Score)
		}
	}
	if len(apiSurprises) > 0 {
		sb.WriteString("Surprises:\n")
		for _, s := range apiSurprises {
			fmt.Fprintf(&sb, "- %s -[%s/%s]-> %s (%s)\n", s.Source, s.Relation, s.Confidence, s.Target, s.Why)
		}
	}

	return api.GraphResult{
		Operation:   "overview",
		Summary:     fmt.Sprintf("%d docs, %d nodes, %d edges, %d communities", gs.Docs, gs.Nodes, gs.Edges, gs.Communities),
		Text:        sb.String(),
		Hubs:        apiHubs,
		Bridges:     apiBridges,
		Surprises:   apiSurprises,
		Communities: apiComms,
		Stats:       apiStats,
	}
}

func queryGraphCommunityOn(g *graph.Index, q api.GraphQuery) api.GraphResult {
	c, nodes, ok := g.Community(q.CommunityID)
	if !ok {
		return api.GraphResult{
			Operation: "community",
			Summary:   fmt.Sprintf("community %d not found", q.CommunityID),
			Text:      fmt.Sprintf("Community %d not found.", q.CommunityID),
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "Community #%d %s (size=%d, cohesion=%.2f)\n", c.ID, c.Label, c.Size, c.Cohesion)
	for _, n := range nodes {
		fmt.Fprintf(&sb, "- %s [%s] (%s:%d)\n", n.Label, n.Kind, n.Ref, n.Line)
	}
	return api.GraphResult{
		Operation:   "community",
		Summary:     fmt.Sprintf("community #%d %s (%d nodes)", c.ID, c.Label, len(nodes)),
		Text:        sb.String(),
		Nodes:       toAPIGraphNodes(nodes),
		Communities: toAPIGraphCommunities([]graph.Community{c}),
	}
}

func renderSubgraphText(nodes []graph.Node, edges []graph.Edge) string {
	var sb strings.Builder
	sb.WriteString("Nodes:\n")
	for _, n := range nodes {
		fmt.Fprintf(&sb, "- %s [%s] (%s:%d)\n", n.Label, n.Kind, n.Ref, n.Line)
	}
	if len(edges) > 0 {
		sb.WriteString("Edges:\n")
		for _, e := range edges {
			fmt.Fprintf(&sb, "- %s -[%s/%s]-> %s\n", e.SourceID, e.Relation, e.Confidence, e.TargetID)
		}
	}
	return sb.String()
}

// nodeLines returns a recommended read_file line window matching SRCH-41a for
// file-backed nodes with Line > 0.
func nodeLines(n graph.Node) string {
	if n.Line <= 0 || n.Ref == "" {
		return ""
	}
	if n.Source != api.SearchFiles && !strings.HasPrefix(n.Ref, plansDir+"/") {
		return ""
	}
	return fmt.Sprintf("%d-%d", max(n.Line-25, 1), n.Line+35)
}

func toAPIGraphNodes(nodes []graph.Node) []api.GraphNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]api.GraphNode, len(nodes))
	for i, n := range nodes {
		out[i] = api.GraphNode{
			ID:        n.ID,
			Namespace: n.Namespace,
			URN:       n.URN,
			Label:     n.Label,
			Kind:      string(n.Kind),
			Source:    n.Source,
			Ref:       n.Ref,
			Line:      n.Line,
			EndLine:   n.EndLine,
			Lines:     nodeLines(n),
			Community: n.Community,
			Degree:    n.Degree,
		}
	}
	return out
}

func toAPIGraphEdges(edges []graph.Edge) []api.GraphEdge {
	if len(edges) == 0 {
		return nil
	}
	out := make([]api.GraphEdge, len(edges))
	for i, e := range edges {
		out[i] = api.GraphEdge{
			Source:     e.SourceID,
			Target:     e.TargetID,
			Relation:   string(e.Relation),
			Confidence: string(e.Confidence),
			Weight:     e.Weight,
		}
	}
	return out
}

func toAPIGraphHubs(hubs []graph.Hub) []api.GraphHub {
	if len(hubs) == 0 {
		return nil
	}
	out := make([]api.GraphHub, len(hubs))
	for i, h := range hubs {
		out[i] = api.GraphHub{
			ID:        h.Node.ID,
			Label:     h.Node.Label,
			Kind:      string(h.Node.Kind),
			Ref:       h.Node.Ref,
			Line:      h.Node.Line,
			Lines:     nodeLines(h.Node),
			Degree:    h.Degree,
			Community: h.Node.Community,
		}
	}
	return out
}

func toAPIGraphBridges(bridges []graph.Bridge) []api.GraphBridge {
	if len(bridges) == 0 {
		return nil
	}
	out := make([]api.GraphBridge, len(bridges))
	for i, b := range bridges {
		out[i] = api.GraphBridge{
			ID:        b.Node.ID,
			Label:     b.Node.Label,
			Kind:      string(b.Node.Kind),
			Ref:       b.Node.Ref,
			Line:      b.Node.Line,
			Lines:     nodeLines(b.Node),
			Score:     b.Betweenness,
			Community: b.Node.Community,
		}
	}
	return out
}

func toAPIGraphSurprises(surprises []graph.Surprise) []api.GraphSurprise {
	if len(surprises) == 0 {
		return nil
	}
	out := make([]api.GraphSurprise, len(surprises))
	for i, s := range surprises {
		out[i] = api.GraphSurprise{
			Source:     s.Edge.SourceID,
			Target:     s.Edge.TargetID,
			Relation:   string(s.Edge.Relation),
			Confidence: string(s.Edge.Confidence),
			Why:        s.Reason,
			Score:      s.Score,
		}
	}
	return out
}

func toAPIGraphCommunities(comms []graph.Community) []api.GraphCommunity {
	if len(comms) == 0 {
		return nil
	}
	out := make([]api.GraphCommunity, len(comms))
	for i, c := range comms {
		out[i] = api.GraphCommunity{
			ID:       c.ID,
			Label:    c.Label,
			Cohesion: c.Cohesion,
			Size:     c.Size,
			TopNodes: append([]string(nil), c.TopNodes...),
		}
	}
	return out
}
