// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pluginindex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/urn"
)

// Manager isolates each plugin's search and graph indices strictly outside
// any workspace at <baseDir>/<plugin-name>/index/, lazily opening SQLite
// handles keyed by URN urn:blitz:plugins:<plugin-name> (Implements: PIDX-09).
type Manager struct {
	baseDir  string
	gov      *indexer.Governor
	pacer    *indexer.Pacer
	quotas   Quotas
	idleTTL  time.Duration
	embedder search.Embedder
	now      func() time.Time

	mu        sync.Mutex
	handles   map[string]*pluginHandle
	overrides map[string]Quotas
	purging   map[string]chan struct{}
	closed    bool
}

// NewManager creates a per-plugin isolated index Manager (Implements: PIDX-09).
func NewManager(cfg Config) *Manager {
	baseDir := strings.TrimSpace(cfg.BaseDir)
	if baseDir == "" {
		baseDir = config.ExpandHome("~/.blitz/plugins")
	}
	gov := cfg.Governor
	if gov == nil {
		gov = indexer.NewGovernor(indexer.DefaultConcurrency)
	}
	pacer := cfg.Pacer
	if pacer == nil {
		pacer = indexer.DefaultPacer()
	}
	idleTTL := cfg.IdleTTL
	if idleTTL == 0 {
		idleTTL = DefaultIdleTTL
	} else if idleTTL < 0 {
		idleTTL = 0
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Manager{
		baseDir:   baseDir,
		gov:       gov,
		pacer:     pacer,
		quotas:    normalizeQuotas(cfg.Quotas),
		idleTTL:   idleTTL,
		embedder:  cfg.Embedder,
		now:       nowFn,
		handles:   make(map[string]*pluginHandle),
		overrides: make(map[string]Quotas),
		purging:   make(map[string]chan struct{}),
	}
}

// BaseDir returns the base directory storing per-plugin indices.
func (m *Manager) BaseDir() string { return m.baseDir }

// PluginURN validates name and returns its canonical URN urn:blitz:plugins:<name>
// (Implements: PIDX-09).
func (m *Manager) PluginURN(name string) (urn.Name, error) {
	if strings.TrimSpace(name) == "" {
		return urn.Name{}, fmt.Errorf("%w: empty plugin name", urn.ErrName)
	}
	u, err := urn.ForPlugin(name, "", "")
	if err != nil {
		return urn.Name{}, err
	}
	if len(u.IDs) != 1 {
		return urn.Name{}, fmt.Errorf("%w: plugin name required", urn.ErrName)
	}
	return u, nil
}

// PluginDir returns the isolated index directory <baseDir>/<plugin-name>/index
// for a validated plugin name (Implements: PIDX-09).
func (m *Manager) PluginDir(name string) (string, error) {
	u, err := m.PluginURN(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(m.baseDir, u.IDs[0], "index"), nil
}

// SetQuotas overrides storage quotas for one plugin. If the effective quotas
// are unchanged, open handles are preserved without closing; otherwise open
// handles are closed so the next access reopens with the new limits
// (Implements: PIDX-09).
func (m *Manager) SetQuotas(name string, q Quotas) error {
	u, err := m.PluginURN(name)
	if err != nil {
		return err
	}
	ns := u.Namespace()
	norm := normalizeQuotas(q)

	m.mu.Lock()
	cur := m.quotas
	if existing, ok := m.overrides[ns]; ok {
		cur = existing
	}
	if cur == norm {
		m.overrides[ns] = norm
		m.mu.Unlock()
		return nil
	}
	m.overrides[ns] = norm
	m.mu.Unlock()
	return m.ClosePlugin(name)
}

// IsOpen reports whether SQLite handles for plugin name are currently cached.
func (m *Manager) IsOpen(name string) bool {
	u, err := m.PluginURN(name)
	if err != nil {
		return false
	}
	m.mu.Lock()
	_, ok := m.handles[u.Namespace()]
	m.mu.Unlock()
	return ok
}

func (m *Manager) acquireHandle(ctx context.Context, name string) (*pluginHandle, func(), error) {
	u, err := m.PluginURN(name)
	if err != nil {
		return nil, nil, err
	}
	pluginName := u.IDs[0]
	ns := u.Namespace()

	for {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return nil, nil, ErrManagerClosed
		}
		if waitCh := m.purging[ns]; waitCh != nil {
			m.mu.Unlock()
			select {
			case <-waitCh:
				continue
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		h, ok := m.handles[ns]
		if !ok || h.closing {
			q := m.quotas
			if ov, has := m.overrides[ns]; has {
				q = ov
			}
			h = &pluginHandle{
				pluginName: pluginName,
				namespace:  ns,
				dir:        filepath.Join(m.baseDir, pluginName, "index"),
				quotas:     q,
				idleTTL:    m.idleTTL,
				pacer:      m.pacer,
				embedder:   m.embedder,
				now:        m.now,
				lastUsed:   m.now(),
			}
			m.handles[ns] = h
		}
		h.inFlight.Add(1)
		m.mu.Unlock()
		return h, h.inFlight.Done, nil
	}
}

// UpsertDocs incrementally upserts documents into a plugin's isolated search
// index, governed by the shared *indexer.Governor (Implements: PIDX-09).
func (m *Manager) UpsertDocs(ctx context.Context, name string, docs []search.PushDoc) (search.UpsertStats, error) {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return search.UpsertStats{}, err
	}
	defer release()

	govRelease, err := m.gov.Acquire(ctx)
	if err != nil {
		return search.UpsertStats{}, err
	}
	defer govRelease()

	idx, err := h.ensureSearch()
	if err != nil {
		return search.UpsertStats{}, err
	}
	h.touch()
	return idx.UpsertDocs(ctx, docs)
}

// DeleteDocs removes documents from a plugin's isolated search index
// (Implements: PIDX-09).
func (m *Manager) DeleteDocs(ctx context.Context, name, source string, refs []string) error {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return err
	}
	defer release()

	govRelease, err := m.gov.Acquire(ctx)
	if err != nil {
		return err
	}
	defer govRelease()

	idx, err := h.ensureSearch()
	if err != nil {
		return err
	}
	h.touch()
	return idx.DeleteDocs(ctx, source, refs)
}

// Search queries a plugin's isolated search index (Implements: PIDX-09).
func (m *Manager) Search(ctx context.Context, name string, q search.Query) ([]search.Hit, error) {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return nil, err
	}
	defer release()

	idx, err := h.ensureSearch()
	if err != nil {
		return nil, err
	}
	h.touch()
	return idx.Search(ctx, q)
}

// WithSearch runs fn against a plugin's lazily-opened search index while
// pinning the handle against concurrent eviction or closure (Implements: PIDX-09).
func (m *Manager) WithSearch(ctx context.Context, name string, fn func(*search.Index) error) error {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return err
	}
	defer release()

	idx, err := h.ensureSearch()
	if err != nil {
		return err
	}
	h.touch()
	return fn(idx)
}

// UpsertSubgraph inserts or replaces structured plugin entities and edges in
// the plugin's isolated graph index, governed by *indexer.Governor
// (Implements: PIDX-09).
func (m *Manager) UpsertSubgraph(ctx context.Context, name string, records []graph.EntityDoc) error {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return err
	}
	defer release()

	govRelease, err := m.gov.Acquire(ctx)
	if err != nil {
		return err
	}
	defer govRelease()

	g, err := h.ensureGraph()
	if err != nil {
		return err
	}
	h.touch()
	return g.UpsertSubgraph(ctx, records)
}

// DeleteSubgraphDocs removes graph documents from a plugin's isolated graph
// index across any partition source (Implements: PIDX-09).
func (m *Manager) DeleteSubgraphDocs(ctx context.Context, name string, docRefs []string) error {
	return m.DeleteSubgraphDocsForSource(ctx, name, "", docRefs)
}

// DeleteSubgraphDocsForSource removes graph documents from a plugin's isolated
// graph index. When source is non-empty, deletions are strictly confined to
// rows matching source (Implements: PIDX-09, PIDX-12).
func (m *Manager) DeleteSubgraphDocsForSource(ctx context.Context, name, source string, docRefs []string) error {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return err
	}
	defer release()

	govRelease, err := m.gov.Acquire(ctx)
	if err != nil {
		return err
	}
	defer govRelease()

	g, err := h.ensureGraph()
	if err != nil {
		return err
	}
	h.touch()
	return g.DeleteSubgraphDocsForSource(ctx, source, docRefs)
}

// WithGraph runs fn against a plugin's lazily-opened knowledge graph while
// pinning the handle against concurrent eviction or closure (Implements: PIDX-09).
func (m *Manager) WithGraph(ctx context.Context, name string, fn func(*graph.Index) error) error {
	h, release, err := m.acquireHandle(ctx, name)
	if err != nil {
		return err
	}
	defer release()

	g, err := h.ensureGraph()
	if err != nil {
		return err
	}
	h.touch()
	return fn(g)
}

// Status reports counts and metadata for one plugin's isolated index
// (Implements: PIDX-09).
func (m *Manager) Status(ctx context.Context, name string) (PluginStatus, error) {
	u, err := m.PluginURN(name)
	if err != nil {
		return PluginStatus{}, err
	}
	pluginName := u.IDs[0]
	ns := u.Namespace()
	dir := filepath.Join(m.baseDir, pluginName, "index")

	m.mu.Lock()
	q := m.quotas
	if ov, ok := m.overrides[ns]; ok {
		q = ov
	}
	_, open := m.handles[ns]
	m.mu.Unlock()

	st := PluginStatus{
		Plugin:    pluginName,
		Namespace: ns,
		Dir:       dir,
		Open:      open,
		Quotas:    q,
	}
	if !open {
		if _, err := os.Stat(dir); err != nil {
			return st, nil
		}
	}

	h, release, err := m.acquireHandle(ctx, pluginName)
	if err != nil {
		return st, err
	}
	defer release()

	st.Open = true
	h.fillCounts(&st)
	return st, nil
}

// EvictIdle evicts idle in-memory graph snapshots and closes SQLite handles
// whose last access exceeds IdleTTL. Returns the number of handles closed
// (Implements: PIDX-09).
func (m *Manager) EvictIdle() int {
	now := m.now()
	var toClose []*pluginHandle

	m.mu.Lock()
	for ns, h := range m.handles {
		h.evictGraphSnapshot()
		if h.isIdle(now) {
			h.closing = true
			delete(m.handles, ns)
			toClose = append(toClose, h)
		}
	}
	m.mu.Unlock()

	for _, h := range toClose {
		h.inFlight.Wait()
		_ = h.close()
	}
	return len(toClose)
}

// ClosePlugin waits for in-flight operations on plugin name and closes its
// SQLite search and graph handles without deleting disk data (Implements: PIDX-09).
func (m *Manager) ClosePlugin(name string) error {
	u, err := m.PluginURN(name)
	if err != nil {
		return err
	}
	ns := u.Namespace()

	m.mu.Lock()
	h := m.handles[ns]
	if h != nil {
		h.closing = true
		delete(m.handles, ns)
	}
	m.mu.Unlock()

	if h == nil {
		return nil
	}
	h.inFlight.Wait()
	return h.close()
}

// PurgePlugin closes any open handles for plugin name and deletes its
// isolated index directory <baseDir>/<plugin-name>/index/ (Implements: PIDX-09).
func (m *Manager) PurgePlugin(name string) error {
	u, err := m.PluginURN(name)
	if err != nil {
		return err
	}
	pluginName := u.IDs[0]
	ns := u.Namespace()
	dir := filepath.Join(m.baseDir, pluginName, "index")

	var doneCh chan struct{}
	var h *pluginHandle

	for {
		m.mu.Lock()
		if existing := m.purging[ns]; existing != nil {
			m.mu.Unlock()
			<-existing
			continue
		}
		doneCh = make(chan struct{})
		m.purging[ns] = doneCh
		h = m.handles[ns]
		if h != nil {
			h.closing = true
			delete(m.handles, ns)
		}
		m.mu.Unlock()
		break
	}

	defer func() {
		m.mu.Lock()
		delete(m.purging, ns)
		close(doneCh)
		m.mu.Unlock()
	}()

	var errs []error
	if h != nil {
		h.inFlight.Wait()
		if err := h.close(); err != nil {
			errs = append(errs, err)
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		errs = append(errs, fmt.Errorf("remove plugin index dir %s: %w", dir, err))
	}
	return errors.Join(errs...)
}

// Close closes every open plugin handle managed by m (Implements: PIDX-09).
func (m *Manager) Close() error {
	m.mu.Lock()
	m.closed = true
	all := make([]*pluginHandle, 0, len(m.handles))
	for ns, h := range m.handles {
		h.closing = true
		delete(m.handles, ns)
		all = append(all, h)
	}
	m.mu.Unlock()

	var errs []error
	for _, h := range all {
		h.inFlight.Wait()
		if err := h.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
