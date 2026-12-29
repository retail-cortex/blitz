// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/retail-cortex/blitz/pkg/urn"
)

const (
	defaultSubgraphSource = "plugin"
	maxGraphRefBytes      = 1024
)

// tagNode attaches canonical Namespace and URN metadata to n when the index
// has a namespace configured (Implements: PIDX-08).
func (x *Index) tagNode(n *Node) {
	if x.namespace == "" {
		return
	}
	n.Namespace = x.namespace
	n.URN = x.nodeURN(*n)
}

func (x *Index) withinNamespace(id string) bool {
	if u, err := urn.Parse(id); err == nil {
		nsURN, nerr := urn.Parse(x.namespace)
		return nerr == nil && u.HasPrefix(nsURN)
	}
	return strings.HasPrefix(id, x.namespace+"/") || strings.HasPrefix(id, x.namespace+":")
}

func (x *Index) nodeURN(n Node) string {
	if x.namespace == "" {
		return ""
	}
	if x.withinNamespace(n.ID) {
		return n.ID
	}
	return qualifyWithNamespace(x.namespace, n.ID)
}

// qualifyNodeID qualifies id under the index's URN namespace unless id is
// already a valid Blitz URN confined to x.namespace (Implements: PIDX-08).
func (x *Index) qualifyNodeID(id string) string {
	if x.namespace == "" || id == "" {
		return id
	}
	if x.withinNamespace(id) {
		return id
	}
	return qualifyWithNamespace(x.namespace, id)
}

func qualifyWithNamespace(ns, id string) string {
	clean := strings.TrimLeft(strings.ReplaceAll(id, `\`, "/"), "/")
	if clean == "" {
		return ns
	}
	var b strings.Builder
	b.WriteString(ns)
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" {
			continue
		}
		b.WriteByte('/')
		b.WriteString(url.PathEscape(seg))
	}
	return b.String()
}

func validateSubgraphRef(ref string) error {
	if strings.TrimSpace(ref) == "" || len(ref) > maxGraphRefBytes {
		return fmt.Errorf("%w: %q", ErrInvalidRef, ref)
	}
	for _, r := range ref {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("%w: control character in %q", ErrInvalidRef, ref)
		}
	}
	for _, seg := range strings.Split(strings.ReplaceAll(ref, `\`, "/"), "/") {
		if seg == ".." {
			return fmt.Errorf("%w: path traversal in %q", ErrInvalidRef, ref)
		}
	}
	return nil
}

type preparedSubgraph struct {
	doc   DocInput
	nodes []Node
	edges []Edge
}

func (x *Index) prepareEntityDoc(rec EntityDoc) (preparedSubgraph, error) {
	if err := validateSubgraphRef(rec.Ref); err != nil {
		return preparedSubgraph{}, err
	}
	src := strings.TrimSpace(rec.Source)
	if src == "" {
		src = defaultSubgraphSource
	}
	if len(rec.Nodes) > maxNodesPerDoc {
		return preparedSubgraph{}, fmt.Errorf("%w: document %q has %d nodes (max %d)", ErrQuotaExceeded, rec.Ref, len(rec.Nodes), maxNodesPerDoc)
	}
	if len(rec.Edges) > maxEdgesPerDoc {
		return preparedSubgraph{}, fmt.Errorf("%w: document %q has %d edges (max %d)", ErrQuotaExceeded, rec.Ref, len(rec.Edges), maxEdgesPerDoc)
	}
	nodes, err := x.prepareSubgraphNodes(rec.Ref, src, rec.Nodes)
	if err != nil {
		return preparedSubgraph{}, err
	}
	edges, err := x.prepareSubgraphEdges(rec.Ref, rec.Edges)
	if err != nil {
		return preparedSubgraph{}, err
	}
	return preparedSubgraph{
		doc: DocInput{
			Source: src,
			Ref:    rec.Ref,
			Title:  rec.Title,
			Hash:   subgraphHash(rec.Hash, rec.Title, nodes, edges),
		},
		nodes: nodes,
		edges: edges,
	}, nil
}

func (x *Index) prepareSubgraphNodes(docRef, src string, rawNodes []Node) ([]Node, error) {
	nodes := make([]Node, 0, len(rawNodes))
	seenNodes := make(map[string]int, len(rawNodes))
	for _, n := range rawNodes {
		rawID := strings.TrimSpace(n.ID)
		if rawID == "" {
			return nil, fmt.Errorf("%w: empty node id in %q", ErrInvalidNode, docRef)
		}
		kind := n.Kind
		if kind == "" {
			kind = KindEntity
		}
		if !ValidKind(kind) {
			return nil, fmt.Errorf("%w: unknown kind %q", ErrInvalidNode, kind)
		}
		qid := x.qualifyNodeID(rawID)
		// Pin every node's Source and Ref to its owning EntityDoc so doc deletion
		// cannot leave orphaned nodes or remove another doc's nodes (Implements: PIDX-08, PIDX-09).
		norm := Node{
			ID:      qid,
			Label:   firstNonEmpty(n.Label, rawID),
			Kind:    kind,
			Source:  src,
			Ref:     docRef,
			Line:    n.Line,
			EndLine: n.EndLine,
		}
		if idx, dup := seenNodes[qid]; dup {
			nodes[idx] = norm
		} else {
			seenNodes[qid] = len(nodes)
			nodes = append(nodes, norm)
		}
	}
	return nodes, nil
}

func (x *Index) prepareSubgraphEdges(docRef string, rawEdges []Edge) ([]Edge, error) {
	edges := make([]Edge, 0, len(rawEdges))
	for _, e := range rawEdges {
		srcID := strings.TrimSpace(e.SourceID)
		tgtID := strings.TrimSpace(e.TargetID)
		if srcID == "" || tgtID == "" {
			return nil, fmt.Errorf("%w: empty edge endpoint in %q", ErrInvalidNode, docRef)
		}
		if !ValidRelation(e.Relation) {
			return nil, fmt.Errorf("%w: %q", ErrInvalidRelation, e.Relation)
		}
		conf := e.Confidence
		if conf == "" {
			conf = ConfExtracted
		}
		if conf != ConfExtracted && conf != ConfInferred && conf != ConfAmbiguous {
			return nil, fmt.Errorf("%w: invalid confidence %q", ErrInvalidRelation, conf)
		}
		w := e.Weight
		if w <= 0 {
			w = 1.0
		}
		edges = append(edges, Edge{
			SourceID:   x.qualifyNodeID(srcID),
			TargetID:   x.qualifyNodeID(tgtID),
			Relation:   e.Relation,
			Confidence: conf,
			Weight:     w,
			DocRef:     docRef,
		})
	}
	return edges, nil
}

func firstNonEmpty(val, fallback string) string {
	if s := strings.TrimSpace(val); s != "" {
		return s
	}
	return fallback
}

func subgraphHash(explicit, title string, nodes []Node, edges []Edge) string {
	if explicit != "" {
		return explicit
	}
	raw, _ := json.Marshal(struct {
		Title string `json:"t,omitempty"`
		Nodes []Node `json:"n"`
		Edges []Edge `json:"e,omitempty"`
	}{Title: title, Nodes: nodes, Edges: edges})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:16])
}

func (x *Index) runPacedBatchesLocked(ctx context.Context, total int, fn func(start, end int) error) error {
	if x.pacer != nil {
		x.pacer.Reset()
	}
	mutated := false
	defer func() {
		if mutated {
			x.invalidateSnap()
		}
	}()
	for i := 0; i < total; i += syncBatchSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		if i > 0 && x.pacer != nil {
			if err := x.pacer.Yield(ctx, x.paused); err != nil {
				return err
			}
		}
		if err := fn(i, min(i+syncBatchSize, total)); err != nil {
			return err
		}
		mutated = true
	}
	return nil
}

// UpsertSubgraph inserts or replaces plugin-supplied structured nodes and
// edges directly without running code-file SkipForGraph heuristics. Node IDs
// and edge endpoints are qualified under the index's URN namespace unless
// already valid URNs. Marks clusters_dirty = '1' for deferred PhaseClustering
// (Implements: PIDX-08).
func (x *Index) UpsertSubgraph(ctx context.Context, records []EntityDoc) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}

	prepared := make([]preparedSubgraph, 0, len(records))
	for _, rec := range records {
		ps, err := x.prepareEntityDoc(rec)
		if err != nil {
			return err
		}
		prepared = append(prepared, ps)
	}

	x.syncMu.Lock()
	defer x.syncMu.Unlock()

	now := time.Now().Unix()
	return x.runPacedBatchesLocked(ctx, len(prepared), func(start, end int) error {
		return x.upsertSubgraphBatchLocked(ctx, prepared[start:end], now)
	})
}

func (x *Index) upsertSubgraphBatchLocked(ctx context.Context, batch []preparedSubgraph, now int64) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmts, err := prepareDocTxStmts(ctx, tx)
	if err != nil {
		return err
	}
	defer stmts.Close()

	for _, ps := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := deleteDocByRefTx(ctx, tx, ps.doc.Source, ps.doc.Ref); err != nil {
			return err
		}
		if err := x.checkQuotaTx(ctx, tx, len(ps.nodes), len(ps.edges)); err != nil {
			return err
		}
		if err := insertDocTxWithStmts(ctx, stmts, ps.doc, ps.nodes, ps.edges, now, true); err != nil {
			return err
		}
	}
	if err := setClustersDirtyTx(ctx, tx, true); err != nil {
		return err
	}
	return tx.Commit()
}

func (x *Index) checkQuotaTx(ctx context.Context, tx *sql.Tx, addNodes, addEdges int) error {
	var curNodes, curEdges int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM nodes`).Scan(&curNodes); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM edges`).Scan(&curEdges); err != nil {
		return err
	}
	if curNodes+addNodes > x.maxNodes {
		return fmt.Errorf("%w: nodes %d + %d > %d", ErrQuotaExceeded, curNodes, addNodes, x.maxNodes)
	}
	if curEdges+addEdges > x.maxEdges {
		return fmt.Errorf("%w: edges %d + %d > %d", ErrQuotaExceeded, curEdges, addEdges, x.maxEdges)
	}
	return nil
}

// DeleteSubgraphDocs removes all nodes, edges, and document records owned by
// docRefs across any source in paced batches guarded by syncMu, marking
// clusters_dirty = '1' for deferred clustering (Implements: PIDX-08).
func (x *Index) DeleteSubgraphDocs(ctx context.Context, docRefs []string) error {
	return x.DeleteSubgraphDocsForSource(ctx, "", docRefs)
}

// DeleteSubgraphDocsForSource removes all nodes, edges, and document records
// owned by docRefs in paced batches guarded by syncMu, marking
// clusters_dirty = '1' for deferred clustering. When source is non-empty,
// deletions are strictly confined to rows matching source (Implements: PIDX-08, PIDX-09).
func (x *Index) DeleteSubgraphDocsForSource(ctx context.Context, source string, docRefs []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(docRefs) == 0 {
		return nil
	}
	src := strings.TrimSpace(source)

	x.syncMu.Lock()
	defer x.syncMu.Unlock()

	return x.runPacedBatchesLocked(ctx, len(docRefs), func(start, end int) error {
		return x.deleteSubgraphBatchLocked(ctx, src, docRefs[start:end])
	})
}

func (x *Index) deleteSubgraphBatchLocked(ctx context.Context, source string, refs []string) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, ref := range refs {
		if err := deleteDocByRefTx(ctx, tx, source, ref); err != nil {
			return err
		}
	}
	if err := setClustersDirtyTx(ctx, tx, true); err != nil {
		return err
	}
	return tx.Commit()
}

// ForSource returns a lightweight read-only view of x whose queries are
// strictly confined to documents and nodes with source == src. When src is
// empty, x itself is returned (Implements: PIDX-08, PIDX-10).
func (x *Index) ForSource(src string) *Index {
	src = strings.TrimSpace(src)
	if x == nil || src == "" {
		return x
	}
	snap := x.ensureSnap()
	parentAllowed := x.allowed
	v := &Index{
		db:          x.db,
		sourceScope: src,
		namespace:   x.namespace,
		pacer:       x.pacer,
		snap:        snap,
		allowed: func(s, ref string) bool {
			if s != src {
				return false
			}
			if parentAllowed != nil {
				return parentAllowed(s, ref)
			}
			return true
		},
	}
	v.lastUsed.Store(time.Now().UnixNano())
	return v
}

// PurgeNamespace clears all graph documents, nodes, edges, FTS5 entries, and
// communities while preserving schema metadata (Implements: PIDX-08).
func (x *Index) PurgeNamespace(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	x.syncMu.Lock()
	defer x.syncMu.Unlock()

	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, q := range []string{
		`DELETE FROM edges`,
		`DELETE FROM nodes_fts`,
		`DELETE FROM nodes`,
		`DELETE FROM communities`,
		`DELETE FROM graph_docs`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if err := setClustersDirtyTx(ctx, tx, false); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	x.invalidateSnap()
	return nil
}

func deleteDocByRefTx(ctx context.Context, tx *sql.Tx, source, ref string) error {
	if source != "" {
		if _, err := tx.ExecContext(ctx, `DELETE FROM edges WHERE doc_source = ? AND doc_ref = ?`, source, ref); err != nil {
			return err
		}
		rowIDs, err := collectRowIDsTx(ctx, tx, `SELECT rowid FROM nodes WHERE source = ? AND ref = ?`, source, ref)
		if err != nil {
			return err
		}
		if err := deleteNodesByRowIDsTx(ctx, tx, rowIDs); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM graph_docs WHERE source = ? AND ref = ?`, source, ref)
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM edges WHERE doc_ref = ?`, ref); err != nil {
		return err
	}
	rowIDs, err := collectRowIDsTx(ctx, tx, `SELECT rowid FROM nodes WHERE ref = ?`, ref)
	if err != nil {
		return err
	}
	if err := deleteNodesByRowIDsTx(ctx, tx, rowIDs); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM graph_docs WHERE ref = ?`, ref)
	return err
}
