// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (h sessionService) GetUsage(ctx context.Context, r req[pb.GetUsageRequest]) (*connect.Response[pb.GetUsageResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	u, c, calls, totals, err := loadSessionUsage(w, r.Msg.SessionId, r.Msg.Parts)
	if err != nil {
		return nil, toAPI(err)
	}
	res := &pb.GetUsageResponse{
		Usage:       usageMsg(u),
		AutoCompact: c.AutoCompact,
		Threshold:   int32(c.Threshold),
		Keep:        int32(c.Keep),
		ByModel:     usageGroupsMsg(totals.ByModel),
		ByPurpose:   usageGroupsMsg(totals.ByPurpose),
	}
	for _, p := range c.Parts {
		res.Parts = append(res.Parts, &pb.ContextPart{Name: p.Name, Tokens: p.Tokens})
	}
	if r.Msg.Calls {
		for _, call := range calls {
			res.Calls = append(res.Calls, usageCallMsg(call))
		}
	}
	return ok(res)
}

func loadSessionUsage(w *workspace, sessionID string, parts bool) (api.Usage, api.ContextInfo, []api.Call, api.Totals, error) {
	if sessionID != "" {
		c, err := w.ContextOf(sessionID, parts)
		if err != nil {
			return api.Usage{}, api.ContextInfo{}, nil, api.Totals{}, err
		}
		calls, totals, err := w.SessionLedgerOf(sessionID)
		if err != nil {
			return api.Usage{}, api.ContextInfo{}, nil, api.Totals{}, err
		}
		return w.UsageOf(sessionID), c, calls, totals, nil
	}
	u, err := w.SessionUsage()
	if err != nil {
		return api.Usage{}, api.ContextInfo{}, nil, api.Totals{}, err
	}
	c, err := w.Context(parts)
	if err != nil {
		return api.Usage{}, api.ContextInfo{}, nil, api.Totals{}, err
	}
	calls, totals, err := w.SessionLedger()
	if err != nil {
		return api.Usage{}, api.ContextInfo{}, nil, api.Totals{}, err
	}
	return u, c, calls, totals, nil
}

const (
	usageLedgerSuffix = ".usage.jsonl"
	usageMetaSuffix   = ".meta.json"
)

// parseUsageWindow normalizes an AggregateUsage window ("24h", "7d", "30d",
// "90d"; defaults to "7d" when empty).
func parseUsageWindow(raw string) (window string, dur time.Duration, hourly bool, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "7d":
		return "7d", 7 * 24 * time.Hour, false, nil
	case "24h":
		return "24h", 24 * time.Hour, true, nil
	case "30d":
		return "30d", 30 * 24 * time.Hour, false, nil
	case "90d":
		return "90d", 90 * 24 * time.Hour, false, nil
	default:
		return "", 0, false, invalid(fmt.Errorf("invalid usage window %q: use 24h, 7d, 30d, or 90d", raw))
	}
}

type usageSessionMeta struct {
	Workspace    string `json:"workspace"`
	WorktreePath string `json:"worktree_path"`
}

func sessionMatchesWorkspace(dir, id, scopeDir string) bool {
	if scopeDir == "" {
		return true
	}
	data, err := os.ReadFile(filepath.Join(dir, id+usageMetaSuffix))
	if err != nil {
		return false
	}
	var m usageSessionMeta
	if json.Unmarshal(data, &m) != nil {
		return false
	}
	wtPrefix := filepath.Join(scopeDir, ".blitz", "worktrees") + string(filepath.Separator)
	for _, cand := range []string{m.Workspace, m.WorktreePath} {
		if cand == "" {
			continue
		}
		clean := filepath.Clean(cand)
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			clean = resolved
		}
		if clean == scopeDir || strings.HasPrefix(clean, wtPrefix) {
			return true
		}
	}
	return false
}

func readLedgerCalls(path string, since, until time.Time) []api.Call {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []api.Call
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		var c api.Call
		if json.Unmarshal(sc.Bytes(), &c) != nil {
			continue
		}
		if !c.Time.IsZero() && !c.Time.Before(since) && !c.Time.After(until) {
			out = append(out, c)
		}
	}
	return out
}

func callPrice(c api.Call, pricing map[string]config.ModelPrice) (config.ModelPrice, bool) {
	if c.Price != nil {
		return config.ModelPrice{
			InputPerMTok:       c.Price.Input,
			CachedInputPerMTok: c.Price.CachedInput,
			CacheWritePerMTok:  c.Price.CacheWrite,
			OutputPerMTok:      c.Price.Output,
		}, true
	}
	if c.Model == "" {
		return config.ModelPrice{}, false
	}
	return config.PriceFor(pricing, c.Model)
}

func costAtPrice(u api.Usage, p config.ModelPrice) float64 {
	writeRate := p.CacheWritePerMTok
	if writeRate == 0 {
		writeRate = p.InputPerMTok
	}
	uncached := max(u.Input-u.Cached-u.CacheWrite, 0)
	return (float64(uncached)*p.InputPerMTok + float64(u.Cached)*p.CachedInputPerMTok +
		float64(u.CacheWrite)*writeRate + float64(u.Output)*p.OutputPerMTok) / 1e6
}

func selectFrontierBaseline(cfg *config.Config, pricing map[string]config.ModelPrice, calls []api.Call) (string, config.ModelPrice, bool) {
	if cfg != nil && strings.TrimSpace(cfg.Tiers.Frontier) != "" {
		_, name := runtime.ParseModelRef(strings.TrimSpace(cfg.Tiers.Frontier), "")
		if p, ok := config.PriceFor(pricing, name); ok {
			return name, p, true
		}
	}
	var bestName string
	var bestPrice config.ModelPrice
	bestScore := -1.0
	for _, c := range calls {
		if c.Model == "" || c.Usage.Calls == 0 || c.Usage.Unpriced > 0 {
			continue
		}
		p, ok := callPrice(c, pricing)
		if !ok {
			continue
		}
		if score := p.InputPerMTok + p.OutputPerMTok; score > bestScore {
			bestScore, bestName, bestPrice = score, c.Model, p
		}
	}
	return bestName, bestPrice, bestScore >= 0
}

// AggregateUsage scans saved <id>.usage.jsonl ledgers across the requested
// window ("24h", "7d", "30d", or "90d") and reports cost, token breakdown,
// prompt cache hit rate/savings, and model tiering savings (Implements: SRV-08).
func (h sessionService) AggregateUsage(ctx context.Context, r req[pb.AggregateUsageRequest]) (*connect.Response[pb.AggregateUsageResponse], error) {
	window, dur, hourly, err := parseUsageWindow(r.Msg.Window)
	if err != nil {
		return nil, err
	}
	until := timeNow().UTC()
	since := until.Add(-dur)

	scopeDir, err := h.resolveUsageScope(ctx, r.Msg.Workspace, r.Msg.All)
	if err != nil {
		return nil, err
	}
	cfg, pricing := h.loadUsagePricing(scopeDir, until)
	matched, sessionCount := h.collectUsageCalls(scopeDir, since, until)

	totals := api.Sum(matched)
	var cacheHitRate float64
	if totals.All.Input > 0 {
		cacheHitRate = min(1.0, float64(totals.All.Cached)/float64(totals.All.Input))
	}
	cacheSavingsUSD, buckets := summarizeUsageCalls(matched, pricing, hourly)
	frontierModel, frontierBaselineUSD, tierSavingsUSD := computeTierSavings(cfg, pricing, matched)

	return ok(&pb.AggregateUsageResponse{
		Window:              window,
		Since:               timestamppb.New(since),
		Until:               timestamppb.New(until),
		Sessions:            int32(sessionCount),
		Total:               usageMsg(totals.All),
		ByModel:             usageGroupsMsg(totals.ByModel),
		ByPurpose:           usageGroupsMsg(totals.ByPurpose),
		Buckets:             buckets,
		CacheHitRate:        cacheHitRate,
		CacheSavingsUsd:     cacheSavingsUSD,
		TierSavingsUsd:      tierSavingsUSD,
		FrontierBaselineUsd: frontierBaselineUSD,
		FrontierModel:       frontierModel,
	})
}

func (h sessionService) resolveUsageScope(ctx context.Context, rawWorkspace string, all bool) (string, error) {
	ws := strings.TrimSpace(rawWorkspace)
	if ws == "" {
		return "", nil
	}
	w, err := h.s.workspace(ctx, ws)
	if err != nil {
		return "", err
	}
	if all {
		return "", nil
	}
	return w.Dir(), nil
}

func (h sessionService) loadUsagePricing(scopeDir string, until time.Time) (*config.Config, map[string]config.ModelPrice) {
	var cfg *config.Config
	if scopeDir != "" {
		cfg, _ = config.LoadWorkspace(h.s.configDir, scopeDir)
	} else {
		cfg, _ = config.Load(h.s.configDir)
	}
	pricing := config.DefaultPricingAt(until)
	if cfg != nil && len(cfg.Pricing) > 0 {
		maps.Copy(pricing, cfg.Pricing)
	}
	return cfg, pricing
}

func (h sessionService) collectUsageCalls(scopeDir string, since, until time.Time) ([]api.Call, int) {
	var matched []api.Call
	seenSessions := map[string]bool{}
	matchedSessions := map[string]bool{}
	for _, dir := range h.s.storageDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			id, ok := ledgerSessionID(e, seenSessions)
			if !ok || !sessionMatchesWorkspace(dir, id, scopeDir) {
				continue
			}
			calls := readLedgerCalls(filepath.Join(dir, e.Name()), since, until)
			if len(calls) > 0 {
				matchedSessions[id] = true
				matched = append(matched, calls...)
			}
		}
	}
	return matched, len(matchedSessions)
}

func ledgerSessionID(e os.DirEntry, seen map[string]bool) (string, bool) {
	if e.IsDir() || !strings.HasSuffix(e.Name(), usageLedgerSuffix) {
		return "", false
	}
	id := strings.TrimSuffix(e.Name(), usageLedgerSuffix)
	if seen[id] {
		return "", false
	}
	seen[id] = true
	return id, true
}

func summarizeUsageCalls(matched []api.Call, pricing map[string]config.ModelPrice, hourly bool) (float64, []*pb.UsageBucket) {
	var cacheSavingsUSD float64
	bucketsMap := map[string]*api.Usage{}
	bucketLayout := "2006-01-02"
	if hourly {
		bucketLayout = "2006-01-02T15:00Z"
	}
	for _, c := range matched {
		if c.Usage.Cached > 0 {
			if p, ok := callPrice(c, pricing); ok && p.InputPerMTok > p.CachedInputPerMTok {
				cacheSavingsUSD += float64(c.Usage.Cached) * (p.InputPerMTok - p.CachedInputPerMTok) / 1e6
			}
		}
		key := c.Time.UTC().Format(bucketLayout)
		b := bucketsMap[key]
		if b == nil {
			b = &api.Usage{Priced: true}
			bucketsMap[key] = b
		}
		b.Add(c.Usage)
	}
	bucketKeys := slices.Sorted(maps.Keys(bucketsMap))
	buckets := make([]*pb.UsageBucket, len(bucketKeys))
	for i, k := range bucketKeys {
		buckets[i] = &pb.UsageBucket{Label: k, Usage: usageMsg(*bucketsMap[k])}
	}
	return cacheSavingsUSD, buckets
}

func computeTierSavings(cfg *config.Config, pricing map[string]config.ModelPrice, matched []api.Call) (string, float64, float64) {
	frontierModel, frontierPrice, hasFrontier := selectFrontierBaseline(cfg, pricing, matched)
	if !hasFrontier {
		return frontierModel, 0, 0
	}
	var frontierBaselineUSD, actualModelCost float64
	for _, c := range matched {
		if c.Model == "" || c.Usage.Calls == 0 || c.Usage.Unpriced > 0 {
			continue
		}
		actualModelCost += c.Usage.CostUSD
		frontierBaselineUSD += max(costAtPrice(c.Usage, frontierPrice), c.Usage.CostUSD)
	}
	return frontierModel, frontierBaselineUSD, max(frontierBaselineUSD-actualModelCost, 0)
}
