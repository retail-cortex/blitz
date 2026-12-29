// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package pluginindex manages isolated, URN-namespaced search and knowledge
// graph indices for trusted Blitz plugins under ~/.blitz/plugins/<plugin>/index/
// (Implements: PIDX-09).
package pluginindex

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/retail-cortex/blitz/pkg/engine/search"
)

const (
	// DefaultMaxDocs is the default maximum number of indexed documents per
	// plugin (Implements: PIDX-09).
	DefaultMaxDocs = 100000
	// DefaultMaxNodes is the default maximum number of graph nodes per plugin
	// (Implements: PIDX-09).
	DefaultMaxNodes = 50000
	// DefaultMaxEdges is the default maximum number of graph edges per plugin
	// (Implements: PIDX-09).
	DefaultMaxEdges = 200000
	// DefaultMaxDocBytes is the default per-document text byte limit per plugin
	// (256 KiB; Implements: PIDX-09).
	DefaultMaxDocBytes = 256 << 10
	// DefaultIdleTTL is how long an idle plugin index handle or graph snapshot
	// stays open before EvictIdle releases it (Implements: PIDX-09).
	DefaultIdleTTL = 5 * time.Minute
)

// ErrManagerClosed reports an operation attempted on a closed Manager
// (Implements: PIDX-09).
var ErrManagerClosed = errors.New("plugin index manager is closed")

// Config configures a pluginindex.Manager (Implements: PIDX-09).
type Config struct {
	// BaseDir is the root directory where per-plugin indices live at
	// <BaseDir>/<plugin-name>/index/. Defaults to ~/.blitz/plugins.
	BaseDir string
	// Governor bounds concurrent heavy indexing writes across workspaces and
	// plugins. Defaults to indexer.NewGovernor(indexer.DefaultConcurrency).
	Governor *indexer.Governor
	// Pacer controls cooperative CPU duty-cycle yielding. Defaults to
	// indexer.DefaultPacer().
	Pacer *indexer.Pacer
	// Quotas configures default hard per-plugin limits. Zero fields use
	// DefaultQuotas().
	Quotas Quotas
	// IdleTTL is how long an idle plugin handle stays open before EvictIdle
	// closes it. Defaults to DefaultIdleTTL (5 minutes); set < 0 to disable.
	IdleTTL time.Duration
	// Embedder optionally enables semantic embeddings for plugin search indices.
	Embedder search.Embedder
	// Now optionally overrides the clock for deterministic TTL testing.
	Now func() time.Time
}

// Quotas defines hard per-plugin storage limits enforced on every write
// (Implements: PIDX-09).
type Quotas struct {
	MaxDocs     int `json:"max_docs"`
	MaxNodes    int `json:"max_nodes"`
	MaxEdges    int `json:"max_edges"`
	MaxDocBytes int `json:"max_doc_bytes"`
}

// DefaultQuotas returns the standard per-plugin storage limits (Implements: PIDX-09).
func DefaultQuotas() Quotas {
	return Quotas{
		MaxDocs:     DefaultMaxDocs,
		MaxNodes:    DefaultMaxNodes,
		MaxEdges:    DefaultMaxEdges,
		MaxDocBytes: DefaultMaxDocBytes,
	}
}

// EffectiveMaxDocs clamps a plugin manifest's requested max_docs to
// DefaultMaxDocs so a plugin can tighten its quota below the host default
// without raising it above DefaultMaxDocs (Implements: PIDX-09, PIDX-11).
func EffectiveMaxDocs(requested int) int {
	if requested <= 0 || requested > DefaultMaxDocs {
		return DefaultMaxDocs
	}
	return requested
}

func normalizeQuotas(q Quotas) Quotas {
	def := DefaultQuotas()
	if q.MaxDocs <= 0 {
		q.MaxDocs = def.MaxDocs
	}
	if q.MaxNodes <= 0 {
		q.MaxNodes = def.MaxNodes
	}
	if q.MaxEdges <= 0 {
		q.MaxEdges = def.MaxEdges
	}
	if q.MaxDocBytes <= 0 {
		q.MaxDocBytes = def.MaxDocBytes
	}
	return q
}

// PluginStatus summarizes one plugin's isolated index storage (Implements: PIDX-09).
type PluginStatus struct {
	Plugin      string `json:"plugin"`
	Namespace   string `json:"namespace"`
	Dir         string `json:"dir,omitempty"`
	Open        bool   `json:"open"`
	Docs        int    `json:"docs"`
	Nodes       int    `json:"nodes"`
	Edges       int    `json:"edges"`
	Communities int    `json:"communities"`
	Quotas      Quotas `json:"quotas"`
}

// pluginHandle manages lazily-opened SQLite search and graph handles for one
// plugin URN namespace (Implements: PIDX-09).
type pluginHandle struct {
	pluginName string
	namespace  string
	dir        string
	quotas     Quotas
	idleTTL    time.Duration
	pacer      *indexer.Pacer
	embedder   search.Embedder
	now        func() time.Time

	inFlight sync.WaitGroup
	closing  bool // guarded by Manager.mu

	mu        sync.Mutex
	searchIdx *search.Index
	graphIdx  *graph.Index
	lastUsed  time.Time
}

func (h *pluginHandle) touch() {
	h.mu.Lock()
	h.lastUsed = h.now()
	h.mu.Unlock()
}

func (h *pluginHandle) ensureDir() error {
	if err := os.MkdirAll(h.dir, 0o700); err != nil {
		return fmt.Errorf("create plugin index dir %s: %w", h.dir, err)
	}
	return nil
}

func (h *pluginHandle) ensureSearch() (*search.Index, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.searchIdx != nil {
		h.lastUsed = h.now()
		return h.searchIdx, nil
	}
	if err := h.ensureDir(); err != nil {
		return nil, err
	}
	opts := []search.Option{
		search.WithNamespace(h.namespace),
		search.WithPacer(h.pacer),
		search.WithMaxDocs(h.quotas.MaxDocs),
		search.WithMaxDocBytes(h.quotas.MaxDocBytes),
	}
	if h.embedder != nil {
		opts = append(opts, search.WithEmbedder(h.embedder))
	}
	idx, err := search.Open(h.dir, nil, nil, opts...)
	if err != nil {
		return nil, err
	}
	h.searchIdx = idx
	h.lastUsed = h.now()
	return idx, nil
}

func (h *pluginHandle) ensureGraph() (*graph.Index, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.graphIdx != nil {
		h.lastUsed = h.now()
		return h.graphIdx, nil
	}
	if err := h.ensureDir(); err != nil {
		return nil, err
	}
	g, err := graph.Open(
		h.dir,
		nil,
		graph.WithNamespace(h.namespace),
		graph.WithPacer(h.pacer),
		graph.WithMaxNodes(h.quotas.MaxNodes),
		graph.WithMaxEdges(h.quotas.MaxEdges),
		graph.WithIdleTTL(h.idleTTL),
	)
	if err != nil {
		return nil, err
	}
	h.graphIdx = g
	h.lastUsed = h.now()
	return g, nil
}

func (h *pluginHandle) evictGraphSnapshot() bool {
	h.mu.Lock()
	g := h.graphIdx
	h.mu.Unlock()
	if g == nil {
		return false
	}
	return g.EvictIfIdle()
}

func (h *pluginHandle) isIdle(now time.Time) bool {
	if h.idleTTL <= 0 {
		return false
	}
	h.mu.Lock()
	last := h.lastUsed
	h.mu.Unlock()
	return !last.IsZero() && now.Sub(last) >= h.idleTTL
}

func (h *pluginHandle) fillCounts(st *PluginStatus) {
	if idx, err := h.ensureSearch(); err == nil {
		if n, derr := idx.DocCount(); derr == nil {
			st.Docs = n
		}
	}
	if g, err := h.ensureGraph(); err == nil {
		gs := g.Stats()
		st.Nodes = gs.Nodes
		st.Edges = gs.Edges
		st.Communities = gs.Communities
	}
}

func (h *pluginHandle) close() error {
	h.mu.Lock()
	sIdx := h.searchIdx
	gIdx := h.graphIdx
	h.searchIdx = nil
	h.graphIdx = nil
	h.mu.Unlock()

	var errs []error
	if sIdx != nil {
		if err := sIdx.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if gIdx != nil {
		if err := gIdx.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
