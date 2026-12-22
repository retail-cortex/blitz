// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/retail-cortex/blitz/pkg/api"
)

// ReasoningFilter narrows what PrintReasoningFiltered draws and what
// `blitz sessions reasoning --json` returns when filter flags are active.
type ReasoningFilter struct {
	Full       bool
	SkillsOnly bool
	SkillType  int    // 0 = any; 1, 2, or 3
	Tier       string // "" = any; "lightweight", "mid", "frontier", "escalated"
	OnlyFailed bool
}

// Active reports whether any narrowing filter (beyond Full) is enabled.
func (f ReasoningFilter) Active() bool {
	return f.SkillsOnly || f.SkillType > 0 || strings.TrimSpace(f.Tier) != "" || f.OnlyFailed
}

// ValidSkillType reports whether t is a valid skill capability type (1, 2, or 3).
func ValidSkillType(t int) bool { return t >= 1 && t <= 3 }

// ValidReasoningTier reports whether tier is a valid --tier filter value.
func ValidReasoningTier(tier string) bool {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "lightweight", "mid", "frontier", "escalated":
		return true
	default:
		return false
	}
}

// FilterReasoning applies f to r while retaining every ancestor spine node
// (turn, call, agent) along paths to matching nodes so the call stack stays
// connected. When no narrowing filter is active, r is returned unchanged.
func FilterReasoning(r api.Reasoning, f ReasoningFilter) api.Reasoning {
	if !f.Active() {
		return r
	}
	byID := make(map[string]api.ReasoningNode, len(r.Nodes))
	for _, n := range r.Nodes {
		byID[n.ID] = n
	}

	tierFilter := strings.ToLower(strings.TrimSpace(f.Tier))
	visible := make(map[string]bool, len(r.Nodes))
	keptSkills := map[string]bool{}

	for _, n := range r.Nodes {
		ancestors := reasoningAncestors(n, byID)
		if !matchesReasoningFilter(n, ancestors, f, tierFilter) {
			continue
		}
		visible[n.ID] = true
		if n.Kind == api.NodeSkill {
			if name := cmp.Or(n.SkillName, n.Title); name != "" {
				keptSkills[name] = true
			}
		}
		for _, a := range ancestors {
			visible[a.ID] = true
		}
	}

	out := r
	out.Nodes = filterVisibleNodes(r.Nodes, visible)
	out.Skills = filterSkillSummaries(r.Skills, keptSkills)
	out.Routing.ByTier = filterTierUsage(r.Routing.ByTier, tierFilter)
	return out
}

func reasoningAncestors(n api.ReasoningNode, byID map[string]api.ReasoningNode) []api.ReasoningNode {
	var chain []api.ReasoningNode
	seen := map[string]bool{n.ID: true}
	cur, ok := byID[n.Parent]
	for ok && !seen[cur.ID] {
		seen[cur.ID] = true
		chain = append(chain, cur)
		cur, ok = byID[cur.Parent]
	}
	return chain
}

func effectiveNodeTier(n api.ReasoningNode, ancestors []api.ReasoningNode) string {
	if n.Tier != "" {
		return n.Tier
	}
	for _, a := range ancestors {
		if (a.Kind == api.NodeCall || a.Kind == api.NodeAgent) && a.Tier != "" {
			return a.Tier
		}
	}
	return ""
}

func effectiveNodeEscalated(n api.ReasoningNode, ancestors []api.ReasoningNode) bool {
	if n.Escalated {
		return true
	}
	for _, a := range ancestors {
		if (a.Kind == api.NodeCall || a.Kind == api.NodeAgent) && a.Escalated {
			return true
		}
	}
	return false
}

func matchesReasoningFilter(n api.ReasoningNode, ancestors []api.ReasoningNode, f ReasoningFilter, tierFilter string) bool {
	if f.SkillsOnly && n.Kind != api.NodeSkill {
		return false
	}
	if f.SkillType > 0 && (n.Kind != api.NodeSkill || normalizedSkillType(n.SkillType) != f.SkillType) {
		return false
	}
	if tierFilter == "escalated" && !effectiveNodeEscalated(n, ancestors) {
		return false
	}
	if tierFilter != "" && tierFilter != "escalated" && !strings.EqualFold(effectiveNodeTier(n, ancestors), tierFilter) {
		return false
	}
	if f.OnlyFailed && n.Status != api.NodeFailed {
		return false
	}
	return true
}

func filterVisibleNodes(nodes []api.ReasoningNode, visible map[string]bool) []api.ReasoningNode {
	out := make([]api.ReasoningNode, 0, len(visible))
	for _, n := range nodes {
		if visible[n.ID] {
			out = append(out, n)
		}
	}
	return out
}

func filterSkillSummaries(skills []api.ReasoningSkillSummary, kept map[string]bool) []api.ReasoningSkillSummary {
	if len(skills) == 0 {
		return skills
	}
	out := make([]api.ReasoningSkillSummary, 0, len(skills))
	for _, s := range skills {
		if kept[s.Name] {
			out = append(out, s)
		}
	}
	return out
}

func filterTierUsage(byTier []api.TierUsage, tierFilter string) []api.TierUsage {
	if tierFilter == "" || tierFilter == "escalated" || len(byTier) == 0 {
		return byTier
	}
	out := make([]api.TierUsage, 0, len(byTier))
	for _, tu := range byTier {
		if strings.EqualFold(tu.Tier, tierFilter) {
			out = append(out, tu)
		}
	}
	return out
}

// consumeFlagValue reads the value for a flag written as either "--flag=val"
// or "--flag val", advancing *i when it consumes the next argument.
func consumeFlagValue(args []string, i *int) (string, bool) {
	if _, rest, hasEq := strings.Cut(args[*i], "="); hasEq {
		return rest, true
	}
	if *i+1 >= len(args) {
		return "", false
	}
	*i++
	return args[*i], true
}

// parseReasoningArgs parses /reasoning arguments: optional turn number, "all",
// "turns", and flags --full, --all, --skills, --skill-type 1|2|3,
// --tier lightweight|mid|frontier|escalated, and --failed.
func parseReasoningArgs(args []string) (turn int, global, list bool, filter ReasoningFilter, ok bool) {
	turn = -1
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--full":
			filter.Full = true
		case a == "turns":
			list = true
		case a == "all" || a == "--all":
			global = true
		case a == "--skills":
			filter.SkillsOnly = true
		case a == "--failed":
			filter.OnlyFailed = true
		case a == "--skill-type" || strings.HasPrefix(a, "--skill-type="):
			val, found := consumeFlagValue(args, &i)
			n, err := strconv.Atoi(val)
			if !found || err != nil || !ValidSkillType(n) {
				return 0, false, false, ReasoningFilter{}, false
			}
			filter.SkillType = n
		case a == "--tier" || strings.HasPrefix(a, "--tier="):
			val, found := consumeFlagValue(args, &i)
			if !found || !ValidReasoningTier(val) {
				return 0, false, false, ReasoningFilter{}, false
			}
			filter.Tier = strings.ToLower(strings.TrimSpace(val))
		default:
			n, err := strconv.Atoi(a)
			if err != nil || n < 1 {
				return 0, false, false, ReasoningFilter{}, false
			}
			turn = n - 1
		}
	}
	return turn, global, list, filter, true
}
