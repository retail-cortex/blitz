// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"cmp"
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/indexer"
)

const clusterPersistBatch = 500

type memGraph struct {
	nodes       map[string]Node
	out         map[string][]int32
	in          map[string][]int32
	edges       []Edge
	communities map[int]Community
	commNodes   map[int][]string
	docs        []docKey

	cacheMu   sync.Mutex
	hubs      []Hub
	hubsOK    bool
	bridges   []Bridge
	bridgesOK bool
	surprises []Surprise
	surpOK    bool
}

func newMemGraph() *memGraph {
	return &memGraph{
		nodes:       make(map[string]Node),
		out:         make(map[string][]int32),
		in:          make(map[string][]int32),
		communities: make(map[int]Community),
		commNodes:   make(map[int][]string),
	}
}

func (x *Index) ensureSnap() *memGraph {
	x.mu.RLock()
	if x.closed {
		x.mu.RUnlock()
		return newMemGraph()
	}
	if x.snap != nil {
		g := x.snap
		x.mu.RUnlock()
		x.lastUsed.Store(time.Now().UnixNano())
		return g
	}
	x.mu.RUnlock()

	// Lazily complete deferred clustering before serving analytics queries
	// when a previous Sync paused mid-way (Implements: PIDX-06).
	if x.isClustersDirty() && x.syncMu.TryLock() {
		if !x.isClosed() && x.isClustersDirty() {
			_ = x.reclusterWithPauseLocked(context.Background(), true, nil)
		}
		x.syncMu.Unlock()

		x.mu.RLock()
		if !x.closed && x.snap != nil {
			g := x.snap
			x.mu.RUnlock()
			x.lastUsed.Store(time.Now().UnixNano())
			return g
		}
		x.mu.RUnlock()
	}

	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed {
		return newMemGraph()
	}
	if x.snap != nil {
		x.lastUsed.Store(time.Now().UnixNano())
		return x.snap
	}
	g, err := x.loadSnapshot(context.Background())
	if err != nil {
		return newMemGraph()
	}
	x.snap = g
	x.lastUsed.Store(time.Now().UnixNano())
	return g
}

func (x *Index) isClosed() bool {
	x.mu.RLock()
	c := x.closed
	x.mu.RUnlock()
	return c
}

// ReleaseMemory drops the in-memory graph snapshot to free RAM. Subsequent
// queries will lazily reload it from SQLite.
func (x *Index) ReleaseMemory() {
	x.mu.Lock()
	x.snap = nil
	x.mu.Unlock()
}

// EvictIfIdle drops the in-memory graph snapshot if it has not been queried
// within the configured idle TTL. It returns true if a snapshot was evicted.
func (x *Index) EvictIfIdle() bool {
	if x.idleTTL <= 0 {
		return false
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.snap == nil {
		return false
	}
	last := time.Unix(0, x.lastUsed.Load())
	if time.Since(last) >= x.idleTTL {
		x.snap = nil
		return true
	}
	return false
}

func (x *Index) isSnapLoaded() bool {
	x.mu.RLock()
	loaded := x.snap != nil
	x.mu.RUnlock()
	return loaded
}

func (x *Index) reclusterLocked(ctx context.Context, keepInMemory bool) error {
	return x.reclusterWithPauseLocked(ctx, keepInMemory, x.paused)
}

// reclusterWithPauseLocked runs PhaseClustering cooperatively and persists
// community assignments in chunked transactions (Implements: PIDX-06).
func (x *Index) reclusterWithPauseLocked(ctx context.Context, keepInMemory bool, paused func() bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	x.reportProgress(indexer.Progress{Phase: indexer.PhaseClustering})

	g, err := x.loadSnapshot(ctx)
	if err != nil {
		return err
	}
	if err := clusterSnapshot(ctx, g, paused, x.pacer); err != nil {
		x.invalidateSnap()
		return err
	}
	if err := x.persistClusters(ctx, g, paused); err != nil {
		x.invalidateSnap()
		return err
	}
	x.mu.Lock()
	if !x.closed && keepInMemory {
		x.snap = g
		x.lastUsed.Store(time.Now().UnixNano())
	} else {
		x.snap = nil
	}
	x.mu.Unlock()
	x.reportProgress(indexer.Progress{
		Phase:     indexer.PhaseClustering,
		Processed: len(g.nodes),
		Total:     len(g.nodes),
	})
	return nil
}

func (x *Index) invalidateSnap() {
	x.mu.Lock()
	x.snap = nil
	x.mu.Unlock()
}

func (x *Index) loadSnapshot(ctx context.Context) (*memGraph, error) {
	g := newMemGraph()

	dRows, err := x.db.QueryContext(ctx, `SELECT source, ref FROM graph_docs`)
	if err != nil {
		return nil, err
	}
	for dRows.Next() {
		var dk docKey
		if err := dRows.Scan(&dk.source, &dk.ref); err != nil {
			dRows.Close()
			return nil, err
		}
		g.docs = append(g.docs, dk)
	}
	if err := dRows.Err(); err != nil {
		dRows.Close()
		return nil, err
	}
	dRows.Close()

	nRows, err := x.db.QueryContext(ctx, `SELECT id, label, kind, source, ref, line, end_line, community, degree FROM nodes`)
	if err != nil {
		return nil, err
	}
	for nRows.Next() {
		var n Node
		var kind string
		if err := nRows.Scan(&n.ID, &n.Label, &kind, &n.Source, &n.Ref, &n.Line, &n.EndLine, &n.Community, &n.Degree); err != nil {
			nRows.Close()
			return nil, err
		}
		n.Kind = Kind(kind)
		x.tagNode(&n)
		g.nodes[n.ID] = n
	}
	if err := nRows.Err(); err != nil {
		nRows.Close()
		return nil, err
	}
	nRows.Close()

	// Build symbolic resolution maps.
	// - Same-directory matches (<dir>.<label>) resolve deterministically.
	// - Bare global matches require exact case, workspace uniqueness, and length >= 4
	//   (preventing short/lowercase identifiers like "t", "ok", or "release" from
	//   creating false cross-package super-hubs).
	symByLabel := make(map[string]string, len(g.nodes))
	symCount := make(map[string]int, len(g.nodes))
	fileByRef := make(map[string]string, len(g.nodes))
	for id, n := range g.nodes {
		switch n.Kind {
		case KindFile:
			fileByRef[n.Ref] = id
		case KindFunc, KindMethod, KindType, KindInterface, KindService, KindRPC, KindMessage, KindTable:
			scope := cmp.Or(rootScopeOf(n.Ref, x.extRoots), extRootFromID(id))
			if len(n.Label) >= 4 {
				key := n.Label
				if scope != "" {
					key = scope + "\x00" + n.Label
				}
				symCount[key]++
				if symCount[key] == 1 {
					symByLabel[key] = id
				} else {
					delete(symByLabel, key)
				}
			}
			if dir := pathDir(n.Ref); dir != "" {
				symByLabel[dir+"."+n.Label] = id
			}
		}
	}

	eRows, err := x.db.QueryContext(ctx, `SELECT doc_ref, src_id, tgt_id, relation, confidence, weight FROM edges`)
	if err != nil {
		return nil, err
	}
	for eRows.Next() {
		var e Edge
		var rel, conf string
		if err := eRows.Scan(&e.DocRef, &e.SourceID, &e.TargetID, &rel, &conf, &e.Weight); err != nil {
			eRows.Close()
			return nil, err
		}
		e.Relation = Relation(rel)
		e.Confidence = Confidence(conf)
		e.TargetID = resolveTargetID(e.TargetID, e.DocRef, g.nodes, symByLabel, fileByRef)
		if _, ok := g.nodes[e.SourceID]; !ok {
			continue
		}
		if _, ok := g.nodes[e.TargetID]; !ok {
			continue
		}
		idx := int32(len(g.edges))
		g.edges = append(g.edges, e)
		g.out[e.SourceID] = append(g.out[e.SourceID], idx)
		g.in[e.TargetID] = append(g.in[e.TargetID], idx)
	}
	if err := eRows.Err(); err != nil {
		eRows.Close()
		return nil, err
	}
	eRows.Close()

	// Compute degree and strip degree-0 synthetic code stubs.
	for id, n := range g.nodes {
		deg := len(g.out[id]) + len(g.in[id])
		if deg == 0 && isCodeStubKind(n.Kind) {
			delete(g.nodes, id)
			continue
		}
		n.Degree = deg
		g.nodes[id] = n
	}

	cRows, err := x.db.QueryContext(ctx, `SELECT id, label, cohesion, size FROM communities`)
	if err != nil {
		return nil, err
	}
	for cRows.Next() {
		var c Community
		if err := cRows.Scan(&c.ID, &c.Label, &c.Cohesion, &c.Size); err != nil {
			cRows.Close()
			return nil, err
		}
		g.communities[c.ID] = c
	}
	if err := cRows.Err(); err != nil {
		cRows.Close()
		return nil, err
	}
	cRows.Close()
	for id, n := range g.nodes {
		if n.Community >= 0 {
			g.commNodes[n.Community] = append(g.commNodes[n.Community], id)
		}
	}

	return g, nil
}

func pathDir(ref string) string {
	i := strings.LastIndexByte(ref, '/')
	if i <= 0 {
		return ""
	}
	return ref[:i]
}

func resolveTargetID(tgt, docRef string, nodes map[string]Node, symByLabel, fileByRef map[string]string) string {
	if _, ok := nodes[tgt]; ok {
		return tgt
	}
	if rootScope, name, isSym := splitScopedSymTarget(tgt); isSym {
		if dir := pathDir(docRef); dir != "" {
			if id, ok := symByLabel[dir+"."+name]; ok {
				return id
			}
		}
		if _, sym, ok := strings.Cut(name, "."); ok {
			// Qualified pkg.Sym: only resolve within the same directory, never
			// globally across unrelated packages.
			if dir := pathDir(docRef); dir != "" {
				if id, ok := symByLabel[dir+"."+sym]; ok {
					return id
				}
			}
			return tgt
		}
		key := name
		if rootScope != "" {
			key = rootScope + "\x00" + name
		}
		if id, ok := symByLabel[key]; ok {
			return id
		}
	}
	if strings.HasPrefix(tgt, "path:") {
		rel := strings.TrimPrefix(tgt, "path:")
		for _, cand := range []string{rel, rel + ".ts", rel + ".tsx", rel + ".js", rel + ".jsx", rel + "/index.ts", rel + "/index.js"} {
			if id, ok := fileByRef[cand]; ok {
				return id
			}
		}
	}
	return tgt
}

func isCodeStubKind(k Kind) bool {
	return k == KindFunc || k == KindMethod || k == KindType || k == KindInterface
}

// persistClusters writes community assignments and metadata using prepared
// statements in chunked transactions with cooperative yielding, clearing
// meta('clusters_dirty') only once all chunks commit (Implements: PIDX-06).
func (x *Index) persistClusters(ctx context.Context, g *memGraph, paused func() bool) error {
	nodeIDs := make([]string, 0, len(g.nodes))
	for id := range g.nodes {
		nodeIDs = append(nodeIDs, id)
	}
	sort.Strings(nodeIDs)

	if len(nodeIDs) == 0 {
		tx, err := x.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, `DELETE FROM communities`); err != nil {
			return err
		}
		if err := setClustersDirtyTx(ctx, tx, false); err != nil {
			return err
		}
		return tx.Commit()
	}

	for i := 0; i < len(nodeIDs); i += clusterPersistBatch {
		if err := checkClusterYield(ctx, paused, nil); err != nil {
			return err
		}
		if i > 0 && x.pacer != nil {
			if err := x.pacer.Yield(ctx, nil); err != nil {
				return err
			}
		}
		end := min(i+clusterPersistBatch, len(nodeIDs))
		isLast := end == len(nodeIDs)

		if err := x.persistClusterChunk(ctx, g, nodeIDs[i:end], isLast); err != nil {
			return err
		}
	}
	return nil
}

func (x *Index) persistClusterChunk(ctx context.Context, g *memGraph, ids []string, isLast bool) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	updStmt, err := tx.PrepareContext(ctx, `UPDATE nodes SET community = ?, degree = ? WHERE id = ?`)
	if err != nil {
		return err
	}
	defer updStmt.Close()

	for _, id := range ids {
		n := g.nodes[id]
		if _, err := updStmt.ExecContext(ctx, n.Community, n.Degree, id); err != nil {
			return err
		}
	}

	if isLast {
		if _, err := tx.ExecContext(ctx, `DELETE FROM communities`); err != nil {
			return err
		}
		insComm, err := tx.PrepareContext(ctx, `INSERT INTO communities(id, label, cohesion, size) VALUES(?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer insComm.Close()
		for _, c := range g.communities {
			if _, err := insComm.ExecContext(ctx, c.ID, c.Label, c.Cohesion, c.Size); err != nil {
				return err
			}
		}
		if err := setClustersDirtyTx(ctx, tx, false); err != nil {
			return err
		}
	}
	return tx.Commit()
}
