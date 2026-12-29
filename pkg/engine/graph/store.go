// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package graph

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/ignore"
	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

const (
	// schemaVersion 3 introduces rowid-keyed nodes/nodes_fts and edges_src/edges_tgt
	// indexes (Implements: GRPH-10, PIDX-05).
	schemaVersion   = "3"
	defaultMaxNodes = 50000
	defaultMaxEdges = 200000
	maxNodesPerDoc  = 500
	maxEdgesPerDoc  = 2000
	syncBatchSize   = 50
	defaultIdleTTL  = 5 * time.Minute
)

const graphSchema = `
CREATE TABLE IF NOT EXISTS meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS graph_docs(
	source TEXT NOT NULL,
	ref TEXT NOT NULL,
	hash TEXT NOT NULL,
	updated INTEGER NOT NULL,
	PRIMARY KEY(source, ref)
);
CREATE TABLE IF NOT EXISTS nodes(
	rowid INTEGER PRIMARY KEY,
	id TEXT UNIQUE NOT NULL,
	label TEXT NOT NULL,
	kind TEXT NOT NULL,
	source TEXT NOT NULL,
	ref TEXT NOT NULL,
	line INTEGER NOT NULL DEFAULT 0,
	end_line INTEGER NOT NULL DEFAULT 0,
	community INTEGER NOT NULL DEFAULT -1,
	degree INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS nodes_doc ON nodes(source, ref);
CREATE TABLE IF NOT EXISTS edges(
	doc_source TEXT NOT NULL,
	doc_ref TEXT NOT NULL,
	src_id TEXT NOT NULL,
	tgt_id TEXT NOT NULL,
	relation TEXT NOT NULL,
	confidence TEXT NOT NULL,
	weight REAL NOT NULL
);
CREATE INDEX IF NOT EXISTS edges_doc ON edges(doc_source, doc_ref);
CREATE INDEX IF NOT EXISTS edges_src ON edges(src_id);
CREATE INDEX IF NOT EXISTS edges_tgt ON edges(tgt_id);
CREATE TABLE IF NOT EXISTS communities(
	id INTEGER PRIMARY KEY,
	label TEXT NOT NULL,
	cohesion REAL NOT NULL,
	size INTEGER NOT NULL
);
CREATE VIRTUAL TABLE IF NOT EXISTS nodes_fts USING fts5(
	id UNINDEXED,
	label,
	ref,
	kind,
	tokenize = 'porter unicode61'
);
`

// Option configures how Open initializes an Index.
type Option func(*Index)

// WithMaxNodes sets the maximum number of nodes allowed in the graph.
// Defaults to 50000.
func WithMaxNodes(n int) Option {
	return func(x *Index) {
		if n > 0 {
			x.maxNodes = n
		}
	}
}

// WithMaxEdges sets the maximum number of edges allowed in the graph.
// Defaults to 200000.
func WithMaxEdges(n int) Option {
	return func(x *Index) {
		if n > 0 {
			x.maxEdges = n
		}
	}
}

// WithIdleTTL sets how long an unused in-memory snapshot is retained before
// EvictIfIdle drops it. Defaults to 5 minutes.
func WithIdleTTL(d time.Duration) Option {
	return func(x *Index) {
		if d >= 0 {
			x.idleTTL = d
		}
	}
}

// WithPaused sets a predicate checked between Sync batches; when it returns
// true, Sync pauses cleanly without losing already-committed batches.
func WithPaused(fn func() bool) Option {
	return func(x *Index) {
		x.paused = fn
	}
}

// WithPacer configures cooperative CPU duty-cycle pacing for Sync, clustering,
// and Brandes betweenness calculations (Implements: PIDX-05, PIDX-06).
func WithPacer(p *indexer.Pacer) Option {
	return func(x *Index) {
		x.pacer = p
	}
}

// WithProgress sets an optional callback invoked with indexing and clustering
// phase progress updates (Implements: PIDX-05, PIDX-06).
func WithProgress(fn func(indexer.Progress)) Option {
	return func(x *Index) {
		x.progress = fn
	}
}

// WithWorkspaceDir binds the graph database to a canonical workspace directory.
// If an existing database belongs to a different workspace, Open rebuilds it.
func WithWorkspaceDir(dir string) Option {
	return func(x *Index) {
		x.workspaceDir = canonicalWorkspaceDir(dir)
	}
}

// WithNamespace configures the graph's canonical URN namespace (for example
// "urn:blitz:workspaces:<uuid>" or "urn:blitz:plugins:gmail") used to qualify
// programmatic node IDs and tag every returned Node with Namespace and URN
// (Implements: PIDX-08).
func WithNamespace(ns string) Option {
	return func(x *Index) {
		x.namespace = strings.TrimRight(strings.TrimSpace(ns), "/")
	}
}

// WithExternalRoots configures the normalized slash paths of mounted external
// roots. When set, Open purges any persisted external docs, nodes, edges, and
// orphan file stubs whose root is no longer mounted.
func WithExternalRoots(roots []string) Option {
	return func(x *Index) {
		seen := make(map[string]bool, len(roots))
		cleaned := make([]string, 0, len(roots))
		for _, r := range roots {
			if cr := cleanExtRoot(r); cr != "" && !seen[cr] {
				seen[cr] = true
				cleaned = append(cleaned, cr)
			}
		}
		x.extRoots = cleaned
		x.extRootsSet = true
	}
}

func canonicalWorkspaceDir(dir string) string {
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Clean(dir)
}

// Index is a workspace knowledge graph persisted in SQLite with an in-memory
// adjacency snapshot for fast traversal and analytics.
type Index struct {
	db           *sql.DB
	allowed      AllowedFunc
	sourceScope  string
	namespace    string
	workspaceDir string
	extRoots     []string
	extRootsSet  bool
	maxNodes     int
	maxEdges     int
	idleTTL      time.Duration
	paused       func() bool
	pacer        *indexer.Pacer
	progress     func(indexer.Progress)

	syncMu   sync.Mutex
	mu       sync.RWMutex
	snap     *memGraph
	lastUsed atomic.Int64
	closed   bool
}

// Namespace returns the canonical URN namespace configured for this graph
// (empty when unset; Implements: PIDX-08).
func (x *Index) Namespace() string { return x.namespace }

// Open opens or creates the knowledge graph database in dir.
func Open(dir string, allowed AllowedFunc, opts ...Option) (*Index, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create graph dir: %w", err)
	}
	dbPath := filepath.Join(dir, "graph.db")
	dsn := "file:" + dbPath + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-4000)&_pragma=mmap_size(0)&_pragma=temp_store(FILE)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open graph db: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxIdleTime(2 * time.Minute)
	x := &Index{
		db:       db,
		allowed:  allowed,
		maxNodes: defaultMaxNodes,
		maxEdges: defaultMaxEdges,
		idleTTL:  defaultIdleTTL,
	}
	for _, opt := range opts {
		opt(x)
	}
	if err := x.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate graph db: %w", err)
	}
	if x.extRootsSet {
		if err := x.purgeRemovedExternalRoots(); err != nil {
			db.Close()
			return nil, fmt.Errorf("purge removed external graph roots: %w", err)
		}
	}
	return x, nil
}

// Close closes the underlying SQLite database and releases the in-memory snapshot.
func (x *Index) Close() error {
	x.syncMu.Lock()
	defer x.syncMu.Unlock()
	x.mu.Lock()
	x.closed = true
	x.snap = nil
	x.mu.Unlock()
	return x.db.Close()
}

func (x *Index) migrate() error {
	var v string
	err := x.db.QueryRow(`SELECT value FROM meta WHERE key = 'version'`).Scan(&v)
	if err == nil && v == schemaVersion {
		rebuild := false
		if x.workspaceDir != "" {
			var existingDir string
			dirErr := x.db.QueryRow(`SELECT value FROM meta WHERE key = 'workspace_dir'`).Scan(&existingDir)
			if dirErr == nil && existingDir != "" && existingDir != x.workspaceDir {
				rebuild = true
			} else if dirErr != nil || existingDir == "" {
				if _, err := x.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('workspace_dir', ?)`, x.workspaceDir); err != nil {
					return err
				}
			}
		}
		if !rebuild && x.namespace != "" {
			var existingNS string
			nsErr := x.db.QueryRow(`SELECT value FROM meta WHERE key = 'namespace'`).Scan(&existingNS)
			if nsErr == nil && existingNS != "" && existingNS != x.namespace {
				rebuild = true
			} else if nsErr != nil || existingNS == "" {
				if _, err := x.db.Exec(`INSERT OR REPLACE INTO meta(key, value) VALUES('namespace', ?)`, x.namespace); err != nil {
					return err
				}
			}
		}
		if !rebuild {
			return nil
		}
		// Different workspace_dir or namespace: fall through to clean schema rebuild.
	}
	for _, t := range []string{"meta", "graph_docs", "nodes", "edges", "communities", "nodes_fts"} {
		if _, err := x.db.Exec(`DROP TABLE IF EXISTS ` + t); err != nil {
			return err
		}
	}
	if _, err := x.db.Exec(graphSchema); err != nil {
		return err
	}
	if _, err := x.db.Exec(`INSERT INTO meta(key, value) VALUES('version', ?)`, schemaVersion); err != nil {
		return err
	}
	if x.workspaceDir != "" {
		if _, err := x.db.Exec(`INSERT INTO meta(key, value) VALUES('workspace_dir', ?)`, x.workspaceDir); err != nil {
			return err
		}
	}
	if x.namespace != "" {
		if _, err := x.db.Exec(`INSERT INTO meta(key, value) VALUES('namespace', ?)`, x.namespace); err != nil {
			return err
		}
	}
	return nil
}

func (x *Index) reportProgress(p indexer.Progress) {
	if x.progress != nil {
		x.progress(p)
	}
}

func setClustersDirtyTx(ctx context.Context, tx *sql.Tx, dirty bool) error {
	val := "0"
	if dirty {
		val = "1"
	}
	_, err := tx.ExecContext(ctx,
		`INSERT INTO meta(key, value) VALUES('clusters_dirty', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		val,
	)
	return err
}

func (x *Index) isClustersDirty() bool {
	var v string
	if err := x.db.QueryRow(`SELECT value FROM meta WHERE key = 'clusters_dirty'`).Scan(&v); err != nil {
		return false
	}
	return v == "1"
}

// Sync incrementally synchronizes the graph with docs, skipping unchanged
// hashes, dropping removed/ignored/disallowed docs, and running PhaseClustering
// once sync catches up without pausing (Implements: PIDX-05, PIDX-06).
func (x *Index) Sync(ctx context.Context, docs []DocInput) error {
	x.syncMu.Lock()
	defer x.syncMu.Unlock()

	existing := make(map[docKey]string)
	rows, err := x.db.QueryContext(ctx, `SELECT source, ref, hash FROM graph_docs`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var s, r, h string
		if err := rows.Scan(&s, &r, &h); err != nil {
			rows.Close()
			return err
		}
		existing[docKey{source: s, ref: r}] = h
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	seen := make(map[docKey]bool, len(docs))
	var toDrop []docKey
	var toPut []DocInput

	for _, d := range docs {
		if err := ctx.Err(); err != nil {
			return err
		}
		k := docKey{source: d.Source, ref: d.Ref}
		seen[k] = true

		head := d.Text
		if len(head) > 512 {
			head = head[:512]
		}
		if ignore.SkipForGraph(docRelPath(d, x.extRoots), head) || (x.allowed != nil && !x.allowed(d.Source, d.Ref)) {
			if _, ok := existing[k]; ok {
				toDrop = append(toDrop, k)
			}
			continue
		}
		if prevHash, ok := existing[k]; ok && prevHash == docStoredHash(d) {
			continue
		}
		toPut = append(toPut, d)
	}

	for k := range existing {
		if !seen[k] {
			toDrop = append(toDrop, k)
		}
	}

	wasLoaded := x.isSnapLoaded()
	if len(toDrop) == 0 && len(toPut) == 0 {
		if x.isClustersDirty() && ctx.Err() == nil && (x.paused == nil || !x.paused()) {
			if err := x.reclusterLocked(ctx, wasLoaded); err != nil && !errors.Is(err, errPaused) {
				return err
			}
		}
		return nil
	}

	if x.pacer != nil {
		x.pacer.Reset()
	}

	totalWork := len(toDrop) + len(toPut)
	processed := 0
	mutated := false
	pausedOut := false
	var syncErr error

	x.reportProgress(indexer.Progress{
		Phase:     indexer.PhaseIndexingGraph,
		Processed: 0,
		Total:     totalWork,
	})

	// Drop in batches of syncBatchSize (Implements: PIDX-05).
	for i := 0; i < len(toDrop); i += syncBatchSize {
		if err := ctx.Err(); err != nil {
			syncErr = err
			break
		}
		if x.paused != nil && x.paused() {
			pausedOut = true
			break
		}
		if i > 0 && x.pacer != nil {
			if err := x.pacer.Yield(ctx, nil); err != nil {
				syncErr = err
				break
			}
		}
		end := min(i+syncBatchSize, len(toDrop))
		tx, err := x.db.BeginTx(ctx, nil)
		if err != nil {
			syncErr = err
			break
		}
		for _, k := range toDrop[i:end] {
			if err := deleteDocTx(ctx, tx, k.source, k.ref); err != nil {
				tx.Rollback()
				syncErr = err
				break
			}
		}
		if syncErr == nil {
			if err := setClustersDirtyTx(ctx, tx, true); err != nil {
				tx.Rollback()
				syncErr = err
			}
		}
		if syncErr != nil {
			break
		}
		if err := tx.Commit(); err != nil {
			syncErr = err
			break
		}
		mutated = true
		processed += end - i
		x.reportProgress(indexer.Progress{
			Phase:     indexer.PhaseIndexingGraph,
			Processed: processed,
			Total:     totalWork,
		})
	}

	// Put in batches of syncBatchSize (Implements: PIDX-05).
	if syncErr == nil && !pausedOut {
		now := time.Now().Unix()
		capReached := false
		for i := 0; i < len(toPut) && !capReached; i += syncBatchSize {
			if err := ctx.Err(); err != nil {
				syncErr = err
				break
			}
			if x.paused != nil && x.paused() {
				pausedOut = true
				break
			}
			if (i > 0 || len(toDrop) > 0) && x.pacer != nil {
				if err := x.pacer.Yield(ctx, nil); err != nil {
					syncErr = err
					break
				}
			}
			end := min(i+syncBatchSize, len(toPut))
			tx, err := x.db.BeginTx(ctx, nil)
			if err != nil {
				syncErr = err
				break
			}
			stmts, err := prepareDocTxStmts(ctx, tx)
			if err != nil {
				tx.Rollback()
				syncErr = err
				break
			}
			var curNodes, curEdges int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM nodes`).Scan(&curNodes); err != nil {
				stmts.Close()
				tx.Rollback()
				syncErr = err
				break
			}
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM edges`).Scan(&curEdges); err != nil {
				stmts.Close()
				tx.Rollback()
				syncErr = err
				break
			}
			batchMutated := false
			for _, d := range toPut[i:end] {
				if err := ctx.Err(); err != nil {
					syncErr = err
					break
				}
				// Delete old nodes/edges for this doc before counting/inserting.
				if err := deleteDocTx(ctx, tx, d.Source, d.Ref); err != nil {
					syncErr = err
					break
				}
				batchMutated = true
				if d.Read != nil && d.Text == "" {
					text, err := d.Read()
					if err != nil {
						continue
					}
					d.Text = text
					head := d.Text
					if len(head) > 512 {
						head = head[:512]
					}
					if ignore.SkipForGraph(docRelPath(d, x.extRoots), head) {
						continue
					}
				}
				nodes, edges := ExtractDoc(d)
				if curNodes+len(nodes) > x.maxNodes || curEdges+len(edges) > x.maxEdges {
					capReached = true
					break
				}
				if err := insertDocTxWithStmts(ctx, stmts, d, nodes, edges, now, false); err != nil {
					syncErr = err
					break
				}
				curNodes += len(nodes)
				curEdges += len(edges)
			}
			stmts.Close()
			if syncErr == nil && batchMutated {
				if err := setClustersDirtyTx(ctx, tx, true); err != nil {
					syncErr = err
				}
			}
			if syncErr != nil {
				tx.Rollback()
				break
			}
			if err := tx.Commit(); err != nil {
				syncErr = err
				break
			}
			if batchMutated {
				mutated = true
			}
			processed += end - i
			x.reportProgress(indexer.Progress{
				Phase:     indexer.PhaseIndexingGraph,
				Processed: processed,
				Total:     totalWork,
			})
		}
	}

	// Hoisted orphan file-stub cleanup runs once at the end of Sync (Implements: PIDX-05).
	if mutated && ctx.Err() == nil {
		if err := x.cleanupOrphanFileStubs(ctx); err != nil && syncErr == nil {
			syncErr = err
		}
	}

	// Defer Louvain clustering when Sync paused or failed mid-way (Implements: PIDX-06).
	if pausedOut || syncErr != nil {
		if mutated {
			x.invalidateSnap()
		}
		x.reportProgress(indexer.Progress{
			Phase:     indexer.PhaseIndexingGraph,
			Processed: processed,
			Total:     totalWork,
			Paused:    pausedOut,
		})
		return syncErr
	}

	if mutated || x.isClustersDirty() {
		if err := x.reclusterLocked(ctx, wasLoaded); err != nil && !errors.Is(err, errPaused) {
			return err
		}
	}
	return nil
}

func (x *Index) cleanupOrphanFileStubs(ctx context.Context) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteOrphanFileStubsTx(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// PutDoc inserts or updates a single document in the graph.
func (x *Index) PutDoc(ctx context.Context, d DocInput) error {
	x.syncMu.Lock()
	defer x.syncMu.Unlock()

	if ignore.SkipForGraph(docRelPath(d, x.extRoots), "") || (x.allowed != nil && !x.allowed(d.Source, d.Ref)) {
		return x.dropDocLocked(ctx, d.Source, d.Ref)
	}
	if d.Read != nil && d.Text == "" {
		text, err := d.Read()
		if err != nil {
			return x.dropDocLocked(ctx, d.Source, d.Ref)
		}
		d.Text = text
	}
	head := d.Text
	if len(head) > 512 {
		head = head[:512]
	}
	if ignore.SkipForGraph(docRelPath(d, x.extRoots), head) {
		return x.dropDocLocked(ctx, d.Source, d.Ref)
	}

	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if err := deleteDocTx(ctx, tx, d.Source, d.Ref); err != nil {
		return err
	}
	nodes, edges := ExtractDoc(d)
	var curNodes, curEdges int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM nodes`).Scan(&curNodes); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM edges`).Scan(&curEdges); err != nil {
		return err
	}
	if curNodes+len(nodes) <= x.maxNodes && curEdges+len(edges) <= x.maxEdges {
		if err := insertDocTx(ctx, tx, d, nodes, edges, time.Now().Unix()); err != nil {
			return err
		}
	}
	if err := deleteOrphanFileStubsTx(ctx, tx); err != nil {
		return err
	}
	if err := setClustersDirtyTx(ctx, tx, true); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := x.reclusterLocked(ctx, x.isSnapLoaded()); err != nil && !errors.Is(err, errPaused) {
		return err
	}
	return nil
}

// DropDoc removes a document and its nodes/edges from the graph.
func (x *Index) DropDoc(ctx context.Context, source, ref string) error {
	x.syncMu.Lock()
	defer x.syncMu.Unlock()
	return x.dropDocLocked(ctx, source, ref)
}

func (x *Index) dropDocLocked(ctx context.Context, source, ref string) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteDocTx(ctx, tx, source, ref); err != nil {
		return err
	}
	if err := deleteOrphanFileStubsTx(ctx, tx); err != nil {
		return err
	}
	if err := setClustersDirtyTx(ctx, tx, true); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if err := x.reclusterLocked(ctx, x.isSnapLoaded()); err != nil && !errors.Is(err, errPaused) {
		return err
	}
	return nil
}

type docKey struct {
	source string
	ref    string
}

// deleteNodesByRowIDsTx deletes nodes and their rowid-keyed FTS5 entries
// without scanning nodes_fts (Implements: PIDX-05).
func deleteNodesByRowIDsTx(ctx context.Context, tx *sql.Tx, rowIDs []int64) error {
	if len(rowIDs) == 0 {
		return nil
	}
	delFTS, err := tx.PrepareContext(ctx, `DELETE FROM nodes_fts WHERE rowid = ?`)
	if err != nil {
		return err
	}
	defer delFTS.Close()
	delNode, err := tx.PrepareContext(ctx, `DELETE FROM nodes WHERE rowid = ?`)
	if err != nil {
		return err
	}
	defer delNode.Close()
	for _, rid := range rowIDs {
		if _, err := delFTS.ExecContext(ctx, rid); err != nil {
			return err
		}
		if _, err := delNode.ExecContext(ctx, rid); err != nil {
			return err
		}
	}
	return nil
}

func collectRowIDsTx(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var rid int64
		if err := rows.Scan(&rid); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, rid)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return ids, nil
}

func deleteDocTx(ctx context.Context, tx *sql.Tx, source, ref string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM edges WHERE doc_source = ? AND doc_ref = ?`, source, ref); err != nil {
		return err
	}
	rowIDs, err := collectRowIDsTx(ctx, tx, `SELECT rowid FROM nodes
		WHERE source = ? AND ref = ?
		  AND NOT (kind = 'file' AND EXISTS (SELECT 1 FROM edges WHERE tgt_id = nodes.id))`, source, ref)
	if err != nil {
		return err
	}
	if err := deleteNodesByRowIDsTx(ctx, tx, rowIDs); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM graph_docs WHERE source = ? AND ref = ?`, source, ref)
	return err
}

func deleteOrphanFileStubsTx(ctx context.Context, tx *sql.Tx) error {
	rowIDs, err := collectRowIDsTx(ctx, tx, `SELECT rowid FROM nodes
		WHERE kind = 'file'
		  AND NOT EXISTS (SELECT 1 FROM graph_docs gd WHERE gd.source = nodes.source AND gd.ref = nodes.ref)
		  AND NOT EXISTS (SELECT 1 FROM edges WHERE src_id = nodes.id)
		  AND NOT EXISTS (SELECT 1 FROM edges WHERE tgt_id = nodes.id)`)
	if err != nil {
		return err
	}
	return deleteNodesByRowIDsTx(ctx, tx, rowIDs)
}

func (x *Index) purgeRemovedExternalRoots() error {
	ctx := context.Background()
	rows, err := x.db.QueryContext(ctx, `SELECT DISTINCT ref FROM graph_docs UNION SELECT DISTINCT ref FROM nodes WHERE ref != '' UNION SELECT DISTINCT doc_ref FROM edges WHERE doc_ref != ''`)
	if err != nil {
		return err
	}
	var removedRefs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			rows.Close()
			return err
		}
		if isAbsExternalRef(ref) && !inAnyExtRoot(ref, x.extRoots) {
			removedRefs = append(removedRefs, ref)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	idRows, err := x.db.QueryContext(ctx, `SELECT DISTINCT id FROM nodes WHERE id LIKE '%:ext:%'`)
	if err != nil {
		return err
	}
	var removedIDs []string
	for idRows.Next() {
		var id string
		if err := idRows.Scan(&id); err != nil {
			idRows.Close()
			return err
		}
		if r := extRootFromID(id); r != "" && !hasExactExtRoot(r, x.extRoots) {
			removedIDs = append(removedIDs, id)
		}
	}
	if err := idRows.Err(); err != nil {
		idRows.Close()
		return err
	}
	idRows.Close()

	if len(removedRefs) == 0 && len(removedIDs) == 0 {
		return nil
	}

	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, ref := range removedRefs {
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
		if _, err := tx.ExecContext(ctx, `DELETE FROM graph_docs WHERE ref = ?`, ref); err != nil {
			return err
		}
	}
	for _, id := range removedIDs {
		if _, err := tx.ExecContext(ctx, `DELETE FROM edges WHERE src_id = ? OR tgt_id = ?`, id, id); err != nil {
			return err
		}
		rowIDs, err := collectRowIDsTx(ctx, tx, `SELECT rowid FROM nodes WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if err := deleteNodesByRowIDsTx(ctx, tx, rowIDs); err != nil {
			return err
		}
	}
	if err := deleteOrphanFileStubsTx(ctx, tx); err != nil {
		return err
	}
	if err := setClustersDirtyTx(ctx, tx, true); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return x.reclusterWithPauseLocked(ctx, false, nil)
}

type docTxStmts struct {
	putDoc       *sql.Stmt
	selNodeRowID *sql.Stmt
	insNode      *sql.Stmt
	updNode      *sql.Stmt
	delFTSRowID  *sql.Stmt
	insFTSRowID  *sql.Stmt
	insEdge      *sql.Stmt
}

func prepareDocTxStmts(ctx context.Context, tx *sql.Tx) (*docTxStmts, error) {
	s := &docTxStmts{}
	var err error
	if s.putDoc, err = tx.PrepareContext(ctx, `INSERT OR REPLACE INTO graph_docs(source, ref, hash, updated) VALUES(?, ?, ?, ?)`); err != nil {
		s.Close()
		return nil, err
	}
	if s.selNodeRowID, err = tx.PrepareContext(ctx, `SELECT rowid, source, ref FROM nodes WHERE id = ?`); err != nil {
		s.Close()
		return nil, err
	}
	if s.insNode, err = tx.PrepareContext(ctx, `INSERT INTO nodes(id, label, kind, source, ref, line, end_line, community, degree) VALUES(?, ?, ?, ?, ?, ?, ?, -1, 0)`); err != nil {
		s.Close()
		return nil, err
	}
	if s.updNode, err = tx.PrepareContext(ctx, `UPDATE nodes SET label = ?, kind = ?, source = ?, ref = ?, line = ?, end_line = ?, community = -1, degree = 0 WHERE rowid = ?`); err != nil {
		s.Close()
		return nil, err
	}
	if s.delFTSRowID, err = tx.PrepareContext(ctx, `DELETE FROM nodes_fts WHERE rowid = ?`); err != nil {
		s.Close()
		return nil, err
	}
	if s.insFTSRowID, err = tx.PrepareContext(ctx, `INSERT INTO nodes_fts(rowid, id, label, ref, kind) VALUES(?, ?, ?, ?, ?)`); err != nil {
		s.Close()
		return nil, err
	}
	if s.insEdge, err = tx.PrepareContext(ctx, `INSERT INTO edges(doc_source, doc_ref, src_id, tgt_id, relation, confidence, weight) VALUES(?, ?, ?, ?, ?, ?, ?)`); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *docTxStmts) Close() {
	for _, st := range []*sql.Stmt{s.putDoc, s.selNodeRowID, s.insNode, s.updNode, s.delFTSRowID, s.insFTSRowID, s.insEdge} {
		if st != nil {
			_ = st.Close()
		}
	}
}

func insertDocTx(ctx context.Context, tx *sql.Tx, d DocInput, nodes []Node, edges []Edge, now int64) error {
	stmts, err := prepareDocTxStmts(ctx, tx)
	if err != nil {
		return err
	}
	defer stmts.Close()
	return insertDocTxWithStmts(ctx, stmts, d, nodes, edges, now, false)
}

func insertDocTxWithStmts(ctx context.Context, stmts *docTxStmts, d DocInput, nodes []Node, edges []Edge, now int64, strictSource bool) error {
	if _, err := stmts.putDoc.ExecContext(ctx, d.Source, d.Ref, docStoredHash(d), now); err != nil {
		return err
	}
	for _, n := range nodes {
		var rowID int64
		var existingSource, existingRef string
		err := stmts.selNodeRowID.QueryRowContext(ctx, n.ID).Scan(&rowID, &existingSource, &existingRef)
		switch {
		case err == nil:
			// Prevent cross-partition node hijacking in plugin subgraphs
			// (Implements: PIDX-08, PIDX-09).
			if strictSource && existingSource != n.Source {
				return fmt.Errorf("%w: node %q is owned by source %q (ref %q), cannot overwrite from source %q",
					ErrInvalidNode, n.ID, existingSource, existingRef, n.Source)
			}
			if _, err := stmts.delFTSRowID.ExecContext(ctx, rowID); err != nil {
				return err
			}
			if _, err := stmts.updNode.ExecContext(ctx, n.Label, string(n.Kind), n.Source, n.Ref, n.Line, n.EndLine, rowID); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			res, err := stmts.insNode.ExecContext(ctx, n.ID, n.Label, string(n.Kind), n.Source, n.Ref, n.Line, n.EndLine)
			if err != nil {
				return err
			}
			rowID, err = res.LastInsertId()
			if err != nil {
				return err
			}
		default:
			return err
		}
		if _, err := stmts.insFTSRowID.ExecContext(ctx, rowID, n.ID, n.Label, n.Ref, string(n.Kind)); err != nil {
			return err
		}
	}
	for _, e := range edges {
		if _, err := stmts.insEdge.ExecContext(ctx, d.Source, d.Ref, e.SourceID, e.TargetID, string(e.Relation), string(e.Confidence), e.Weight); err != nil {
			return err
		}
	}
	return nil
}

// SearchNodes searches nodes by FTS5 match on label/ref/kind with a substring
// fallback for code identifiers, filtered by allowed.
func (x *Index) SearchNodes(ctx context.Context, query string, limit int) ([]Node, error) {
	if limit <= 0 {
		limit = 20
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}

	seen := make(map[string]bool)
	var out []Node

	// 1. FTS5 search joined by integer rowid (Implements: PIDX-05, PIDX-08).
	ftsQuery := buildFTSQuery(q)
	if ftsQuery != "" {
		var rows *sql.Rows
		var err error
		if x.sourceScope != "" {
			rows, err = x.db.QueryContext(ctx,
				`SELECT n.id, n.label, n.kind, n.source, n.ref, n.line, n.end_line, n.community, n.degree
				 FROM nodes_fts f
				 JOIN nodes n ON n.rowid = f.rowid
				 WHERE nodes_fts MATCH ? AND n.source = ?
				 ORDER BY bm25(nodes_fts)
				 LIMIT ?`, ftsQuery, x.sourceScope, limit*2)
		} else {
			rows, err = x.db.QueryContext(ctx,
				`SELECT n.id, n.label, n.kind, n.source, n.ref, n.line, n.end_line, n.community, n.degree
				 FROM nodes_fts f
				 JOIN nodes n ON n.rowid = f.rowid
				 WHERE nodes_fts MATCH ?
				 ORDER BY bm25(nodes_fts)
				 LIMIT ?`, ftsQuery, limit*2)
		}
		if err == nil {
			for rows.Next() {
				var n Node
				var kind string
				if err := rows.Scan(&n.ID, &n.Label, &kind, &n.Source, &n.Ref, &n.Line, &n.EndLine, &n.Community, &n.Degree); err == nil {
					n.Kind = Kind(kind)
					x.tagNode(&n)
					if x.isAllowed(n.Source, n.Ref) && !seen[n.ID] {
						seen[n.ID] = true
						out = append(out, n)
					}
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return nil, err
			}
			rows.Close()
		}
	}

	// 2. Substring fallback for code identifiers.
	if len(out) < limit {
		like := "%" + strings.ToLower(q) + "%"
		var rows *sql.Rows
		var err error
		if x.sourceScope != "" {
			rows, err = x.db.QueryContext(ctx,
				`SELECT id, label, kind, source, ref, line, end_line, community, degree
				 FROM nodes
				 WHERE source = ? AND (lower(label) LIKE ? OR lower(ref) LIKE ?)
				 ORDER BY degree DESC, label ASC
				 LIMIT ?`, x.sourceScope, like, like, limit*2)
		} else {
			rows, err = x.db.QueryContext(ctx,
				`SELECT id, label, kind, source, ref, line, end_line, community, degree
				 FROM nodes
				 WHERE lower(label) LIKE ? OR lower(ref) LIKE ?
				 ORDER BY degree DESC, label ASC
				 LIMIT ?`, like, like, limit*2)
		}
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var n Node
			var kind string
			if err := rows.Scan(&n.ID, &n.Label, &kind, &n.Source, &n.Ref, &n.Line, &n.EndLine, &n.Community, &n.Degree); err == nil {
				n.Kind = Kind(kind)
				x.tagNode(&n)
				if x.isAllowed(n.Source, n.Ref) && !seen[n.ID] {
					seen[n.ID] = true
					out = append(out, n)
					if len(out) >= limit {
						break
					}
				}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}

	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (x *Index) isAllowed(source, ref string) bool {
	if x.allowed == nil {
		return true
	}
	return x.allowed(source, ref)
}

func buildFTSQuery(q string) string {
	fields := strings.Fields(q)
	var terms []string
	for _, f := range fields {
		f = strings.Trim(f, `"'():*`)
		if f != "" {
			terms = append(terms, `"`+strings.ReplaceAll(f, `"`, `""`)+`"`)
		}
	}
	sort.Strings(terms)
	return strings.Join(terms, " OR ")
}
