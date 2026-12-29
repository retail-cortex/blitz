// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/graph"
	"github.com/retail-cortex/blitz/pkg/engine/indexer"
	"github.com/retail-cortex/blitz/pkg/engine/pluginindex"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/retail-cortex/blitz/pkg/urn"
)

// federatedRRFK is the Reciprocal Rank Fusion damping constant used when
// merging search results across multiple URN namespaces (Implements: PIDX-10).
const federatedRRFK = 60

// URN returns the canonical local workspace URN for this workspace
// (urn:blitz:workspaces:<uuidv5>; Implements: PIDX-02, PIDX-10).
func (w *Workspace) URN() urn.Name {
	dir := ""
	if w.tools != nil {
		dir = w.Dir()
	}
	return urn.ForWorkspace(dir)
}

// PluginIndexManager returns the workspace's isolated per-plugin index manager,
// lazily creating one rooted at the configured plugin store directory when no
// daemon-wide manager was injected via Options.PluginIndex
// (Implements: PIDX-09, PIDX-10).
func (w *Workspace) PluginIndexManager() *pluginindex.Manager {
	w.pluginIdxMu.Lock()
	defer w.pluginIdxMu.Unlock()
	if w.pluginIdx != nil {
		return w.pluginIdx
	}
	cfg := w.settings()
	pacer := indexer.NewPacerForBudget(cfg.Search.EffectiveIndexCPUBudgetPct())
	w.pluginIdx = pluginindex.NewManager(pluginindex.Config{
		BaseDir:  w.pluginStoreOrDefault().Dir,
		Governor: indexGovernor,
		Pacer:    pacer,
	})
	w.pluginIdxOwned = true
	return w.pluginIdx
}

// PluginIndexBroker returns the workspace's scoped plugin index broker,
// lazily creating one backed by PluginIndexManager() when no daemon-wide
// broker was injected via Options.PluginIndexBroker (Implements: PIDX-12, PIDX-13).
func (w *Workspace) PluginIndexBroker() *pluginindex.Broker {
	w.pluginIdxMu.Lock()
	if w.pluginIdxBroker != nil {
		b := w.pluginIdxBroker
		w.pluginIdxMu.Unlock()
		return b
	}
	w.pluginIdxMu.Unlock()

	mgr := w.PluginIndexManager()
	w.pluginIdxMu.Lock()
	defer w.pluginIdxMu.Unlock()
	if w.pluginIdxBroker == nil {
		w.pluginIdxBroker = pluginindex.NewBroker(mgr)
		w.pluginIdxBrokerOwned = true
	}
	return w.pluginIdxBroker
}

// ClosePluginIndex closes any open SQLite handles for plugin name without
// deleting its on-disk index data (Implements: PIDX-09).
func (w *Workspace) ClosePluginIndex(name string) error {
	w.pluginIdxMu.Lock()
	mgr := w.pluginIdx
	w.pluginIdxMu.Unlock()
	if mgr == nil {
		return nil
	}
	return mgr.ClosePlugin(name)
}

// revokePluginLeases immediately invalidates active PluginIndexBroker and OAuth
// TokenBroker leases owned by plugin name (Implements: PLG-52, OAUTH-11, PIDX-12).
func (w *Workspace) revokePluginLeases(name string) {
	if w == nil || name == "" {
		return
	}
	w.pluginIdxMu.Lock()
	broker := w.pluginIdxBroker
	w.pluginIdxMu.Unlock()
	if broker != nil {
		broker.RevokePlugin(name)
	}
	if w.oauthBroker != nil {
		w.oauthBroker.RevokePlugin(name)
	}
}

// applyPluginIndexQuota applies a plugin manifest's [index] max_docs quota
// (clamped to pluginindex.DefaultMaxDocs) on the workspace's plugin index
// manager when max_docs > 0 (Implements: PIDX-09, PIDX-11).
func (w *Workspace) applyPluginIndexQuota(name string, cap *plugins.IndexCapability) {
	if w == nil || name == "" || cap == nil || cap.MaxDocs <= 0 {
		return
	}
	effective := pluginindex.EffectiveMaxDocs(cap.MaxDocs)
	_ = w.PluginIndexManager().SetQuotas(name, pluginindex.Quotas{MaxDocs: effective})
}

// applyLoadedPluginIndexQuotas applies manifest [index] max_docs quotas for
// every trusted loaded plugin declaring max_docs > 0 (Implements: PIDX-09, PIDX-11).
func (w *Workspace) applyLoadedPluginIndexQuotas(loaded []plugins.Loaded) {
	for _, l := range loaded {
		if l.Index == nil || l.Index.MaxDocs <= 0 {
			continue
		}
		if w.pluginTrusted(l.Name) {
			w.applyPluginIndexQuota(l.Name, l.Index)
		}
	}
}

// PurgePluginIndex closes any open handles for plugin name and deletes its
// isolated index directory under <pluginsDir>/<name>/index/ (Implements: PIDX-09).
func (w *Workspace) PurgePluginIndex(name string) error {
	w.pluginIdxMu.Lock()
	mgr := w.pluginIdx
	w.pluginIdxMu.Unlock()
	if mgr != nil {
		return mgr.PurgePlugin(name)
	}
	u, err := urn.ForPlugin(name, "", "")
	if err != nil || len(u.IDs) != 1 {
		return err
	}
	return os.RemoveAll(filepath.Join(w.pluginStoreOrDefault().Dir, u.IDs[0], "index"))
}

func (w *Workspace) closeOwnedPluginIndex() {
	w.pluginIdxMu.Lock()
	broker := w.pluginIdxBroker
	brokerOwned := w.pluginIdxBrokerOwned
	if brokerOwned {
		w.pluginIdxBroker = nil
		w.pluginIdxBrokerOwned = false
	}
	mgr := w.pluginIdx
	owned := w.pluginIdxOwned
	if owned {
		w.pluginIdx = nil
		w.pluginIdxOwned = false
	}
	w.pluginIdxMu.Unlock()
	if brokerOwned && broker != nil {
		_ = broker.Close()
	}
	if owned && mgr != nil {
		_ = mgr.Close()
	}
}

// pluginIndexAllowed verifies that plugin name is permitted to serve indexed
// queries in this workspace: org policy allows personal plugins, the plugin is
// loaded and enabled, declares [index] (with search or graph), passes live
// integrity checks (no symlinks, matching content hash), and is globally
// hash-pinned trusted (Implements: PIDX-10, PIDX-11).
func (w *Workspace) pluginIndexAllowed(name string) error {
	_, err := w.pluginIndexCapability(name)
	return err
}

func (w *Workspace) pluginIndexCapability(name string) (*plugins.IndexCapability, error) {
	if w.pluginsOrgOff() {
		return nil, ErrPluginOrgDisabled
	}
	l, err := w.findLoadedPlugin(name)
	if err != nil {
		return nil, err
	}
	if cfg := w.settings(); cfg != nil && slices.Contains(cfg.Plugins.Disable, l.Name) {
		return nil, fmt.Errorf("%w: %s (disabled)", ErrPluginNotFound, l.Name)
	}
	if l.Installed != nil {
		if w.pluginStore != nil {
			if fresh, serr := w.pluginStore.Get(l.Name); serr == nil && !fresh.Enabled {
				return nil, fmt.Errorf("%w: %s (disabled)", ErrPluginNotFound, l.Name)
			}
		} else if !l.Installed.Enabled {
			return nil, fmt.Errorf("%w: %s (disabled)", ErrPluginNotFound, l.Name)
		}
	}
	if !l.Index.Enabled() {
		return nil, fmt.Errorf("%w: %s", ErrPluginIndexNotDeclared, l.Name)
	}
	liveHash, err := w.verifyLoadedIntegrity(l)
	if err != nil {
		return nil, err
	}
	if !w.pluginTrustStore().Reviewed(l.Dir, liveHash) {
		return nil, fmt.Errorf("%w: %s", ErrPluginNotTrusted, l.Name)
	}
	return l.Index, nil
}

type namespaceTarget struct {
	isWorkspace bool
	pluginName  string
	partition   string
	key         string
	indexCap    *plugins.IndexCapability
}

func (w *Workspace) resolveNamespaceTarget(raw string) (namespaceTarget, error) {
	s := strings.TrimSpace(raw)
	wsNS := w.URN().Namespace()
	if s == "" || strings.EqualFold(s, "workspace") {
		return namespaceTarget{isWorkspace: true, key: wsNS}, nil
	}
	u, err := urn.Parse(s)
	if err != nil {
		return namespaceTarget{}, fmt.Errorf("invalid namespace URN %q: %w", raw, err)
	}
	switch u.Kind {
	case urn.Workspaces:
		if u.Namespace() != wsNS {
			return namespaceTarget{}, fmt.Errorf("workspace namespace %q does not match current workspace %s", raw, wsNS)
		}
		return namespaceTarget{isWorkspace: true, key: wsNS}, nil
	case urn.Plugins:
		if len(u.IDs) == 0 {
			return namespaceTarget{}, fmt.Errorf("plugin namespace %q must specify a plugin name", raw)
		}
		pluginName := u.IDs[0]
		partition := ""
		if len(u.IDs) >= 2 {
			partition = u.IDs[1]
		}
		cap, err := w.pluginIndexCapability(pluginName)
		if err != nil {
			return namespaceTarget{}, err
		}
		return namespaceTarget{
			pluginName: pluginName,
			partition:  partition,
			key:        u.Namespace(),
			indexCap:   cap,
		}, nil
	default:
		return namespaceTarget{}, fmt.Errorf("unsupported search/graph namespace kind %q in %q", u.Kind, raw)
	}
}

func (w *Workspace) resolveSearchTargets(namespaces []string) ([]namespaceTarget, error) {
	if len(namespaces) == 0 {
		return []namespaceTarget{{isWorkspace: true, key: w.URN().Namespace()}}, nil
	}
	seen := make(map[string]bool, len(namespaces))
	targets := make([]namespaceTarget, 0, len(namespaces))
	for _, raw := range namespaces {
		t, err := w.resolveNamespaceTarget(raw)
		if err != nil {
			return nil, err
		}
		if seen[t.key] {
			continue
		}
		seen[t.key] = true
		targets = append(targets, t)
	}
	return targets, nil
}

// searchFederated routes Workspace.Search across zero, one, or many URN
// namespaces, fusing multi-namespace hits with Reciprocal Rank Fusion while
// preserving each hit's canonical Namespace and URN (Implements: PIDX-10).
func (w *Workspace) searchFederated(ctx context.Context, q api.SearchQuery) (api.SearchResult, error) {
	targets, err := w.resolveSearchTargets(q.Namespaces)
	if err != nil {
		return api.SearchResult{}, err
	}
	limit := q.Limit
	if limit <= 0 {
		limit = search.DefaultLimit
	}
	if len(targets) == 1 {
		t := targets[0]
		if t.isWorkspace {
			return w.searchWorkspace(ctx, q, limit)
		}
		return w.searchPlugin(ctx, t, q, limit)
	}

	var lists [][]api.SearchHit
	var combinedSources []string
	seenSources := map[string]bool{}
	for _, t := range targets {
		var res api.SearchResult
		if t.isWorkspace {
			res, err = w.searchWorkspace(ctx, q, limit)
		} else {
			res, err = w.searchPlugin(ctx, t, q, limit)
		}
		if err != nil {
			return api.SearchResult{}, err
		}
		lists = append(lists, res.Hits)
		for _, s := range res.Sources {
			if !seenSources[s] {
				seenSources[s] = true
				combinedSources = append(combinedSources, s)
			}
		}
	}
	return api.SearchResult{
		Sources: combinedSources,
		Hits:    fuseFederatedHits(lists, limit),
	}, nil
}

func (w *Workspace) searchPlugin(ctx context.Context, t namespaceTarget, q api.SearchQuery, limit int) (api.SearchResult, error) {
	if t.indexCap == nil || !t.indexCap.Search {
		return api.SearchResult{}, fmt.Errorf("%w: %s (search disabled)", ErrPluginIndexNotDeclared, t.pluginName)
	}
	w.applyPluginIndexQuota(t.pluginName, t.indexCap)
	var sources []string
	if t.partition != "" {
		sources = []string{t.partition}
	}
	hits, err := w.PluginIndexManager().Search(ctx, t.pluginName, search.Query{
		Text:    q.Text,
		Sources: sources,
		Limit:   limit,
		Mode:    q.Mode,
		Hidden:  q.Hidden,
		Folder:  strings.TrimSpace(q.Folder),
	})
	if err := mapSearchError(err, q.Mode); err != nil {
		return api.SearchResult{}, err
	}
	apiHits := toAPISearchHits(hits)
	if len(sources) == 0 {
		seen := map[string]bool{}
		for _, h := range apiHits {
			if h.Source != "" && !seen[h.Source] {
				seen[h.Source] = true
				sources = append(sources, h.Source)
			}
		}
	}
	return api.SearchResult{Sources: sources, Hits: apiHits}, nil
}

func (w *Workspace) queryPluginGraph(ctx context.Context, t namespaceTarget, q api.GraphQuery) (api.GraphResult, error) {
	if t.indexCap == nil || !t.indexCap.Graph {
		return api.GraphResult{}, fmt.Errorf("%w: %s (graph disabled)", ErrPluginIndexNotDeclared, t.pluginName)
	}
	w.applyPluginIndexQuota(t.pluginName, t.indexCap)
	mgr := w.PluginIndexManager()
	var hintRefs []string
	op := strings.ToLower(strings.TrimSpace(q.Operation))
	if t.indexCap.Search && ((op == "" && strings.TrimSpace(q.Query) != "") || op == "query") {
		if strings.TrimSpace(q.Query) != "" {
			var sources []string
			if t.partition != "" {
				sources = []string{t.partition}
			}
			if hits, err := mgr.Search(ctx, t.pluginName, search.Query{
				Text:    q.Query,
				Sources: sources,
				Limit:   10,
				Hidden:  true,
			}); err == nil {
				hintRefs = uniqueHitRefs(hits)
			}
		}
	}

	var res api.GraphResult
	err := mgr.WithGraph(ctx, t.pluginName, func(g *graph.Index) error {
		var qerr error
		// Scope graph queries strictly to t.partition when a partition URN was requested
		// (Implements: PIDX-10).
		res, qerr = w.dispatchGraphQuery(ctx, g.ForSource(t.partition), func() []string { return hintRefs }, q)
		return qerr
	})
	return res, err
}

// fuseFederatedHits merges ranked hit slices from multiple URN namespaces via
// Reciprocal Rank Fusion, preserving each hit's canonical Namespace and URN
// (Implements: PIDX-10).
func fuseFederatedHits(lists [][]api.SearchHit, limit int) []api.SearchHit {
	type hitKey struct {
		ns     string
		urn    string
		source string
		ref    string
	}
	scores := make(map[hitKey]float64)
	byKey := make(map[hitKey]api.SearchHit)
	for _, list := range lists {
		for rank, h := range list {
			k := hitKey{ns: h.Namespace, urn: h.URN, source: h.Source, ref: h.Ref}
			scores[k] += 1.0 / float64(federatedRRFK+rank+1)
			if _, exists := byKey[k]; !exists {
				byKey[k] = h
			}
		}
	}
	keys := make([]hitKey, 0, len(scores))
	for k := range scores {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		si, sj := scores[keys[i]], scores[keys[j]]
		if si != sj {
			return si > sj
		}
		if keys[i].urn != keys[j].urn {
			return keys[i].urn < keys[j].urn
		}
		if keys[i].ns != keys[j].ns {
			return keys[i].ns < keys[j].ns
		}
		if keys[i].source != keys[j].source {
			return keys[i].source < keys[j].source
		}
		return keys[i].ref < keys[j].ref
	})
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	out := make([]api.SearchHit, len(keys))
	for i, k := range keys {
		h := byKey[k]
		h.Score = scores[k]
		out[i] = h
	}
	return out
}
