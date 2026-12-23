// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"cmp"
	"encoding/json"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	adksession "google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

var (
	// skillInjectedMentionRE matches the deterministic header skillNote appends
	// when \skill-name is expanded in a user prompt.
	skillInjectedMentionRE = regexp.MustCompile(`The user asked for the skill "([^"]+)"`)
	// skillCommandRE matches the deterministic prefix /skill-name expands to.
	skillCommandRE = regexp.MustCompile(`^Use the skill "([^"]+)" for this request:`)
)

// promptSkill is one skill triggered directly by the user's turn prompt
// (\skill-name mention or /skill-name slash command).
type promptSkill struct {
	name   string
	action string
}

// promptSkills detects /skill-name command expansions and \skill-name mentions
// in a turn's prompt text, deduplicated by skill name in order of appearance.
func promptSkills(prompt, agent string, lookup skillLookupFunc) []promptSkill {
	if prompt == "" {
		return nil
	}
	var out []promptSkill
	seen := map[string]bool{}
	add := func(name, action string) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, promptSkill{name: name, action: action})
	}
	if m := skillCommandRE.FindStringSubmatch(strings.TrimSpace(prompt)); len(m) == 2 {
		add(m[1], api.SkillActionCommand)
	}
	for _, m := range skillInjectedMentionRE.FindAllStringSubmatch(prompt, -1) {
		add(m[1], api.SkillActionMention)
	}
	if lookup != nil {
		for _, m := range skillMentionRE.FindAllStringSubmatch(prompt, -1) {
			name := m[1]
			if seen[name] {
				continue
			}
			if st, _, _, _ := lookup(agent, name); st > 0 {
				add(name, api.SkillActionMention)
			}
		}
	}
	return out
}

// skillArgName extracts the target skill name from a skill tool's arguments.
func skillArgName(toolName string, args map[string]any) string {
	switch toolName {
	case "activate_skill", "read_skill_file":
		return strArg(args, "skill_name", "skill", "name")
	case "run_skill_script":
		return strArg(args, "skill", "skill_name", "name")
	default:
		return ""
	}
}

func strArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := args[k].(string); ok && s != "" {
			return s
		}
	}
	return ""
}

// skillMeta holds resolved capability metadata for a skill.
type skillMeta struct {
	skillType int
	isMeta    bool
	refs      int
	scripts   int
}

// skillMetaFromResponse extracts declared skill metadata directly from an
// activate_skill FunctionResponse so historical sessions preserve their
// original artifact counts even if the skill later changes on disk.
func skillMetaFromResponse(res map[string]any) (skillMeta, bool) {
	if len(res) == 0 {
		return skillMeta{}, false
	}
	hasPayload := false
	for _, k := range []string{"instructions", "resources", "references", "scripts", "members", "skill_name"} {
		if _, ok := res[k]; ok {
			hasPayload = true
			break
		}
	}
	if !hasPayload {
		return skillMeta{}, false
	}
	refs := sliceLen(res["references"])
	scripts := sliceLen(res["scripts"])
	members := sliceMaps(res["members"])
	isMeta := len(members) > 0
	for _, m := range members {
		refs += sliceLen(m["references"])
		scripts += sliceLen(m["scripts"])
	}
	return skillMeta{
		skillType: skills.SkillTypeFromArtifacts(refs > 0, scripts > 0),
		isMeta:    isMeta,
		refs:      refs,
		scripts:   scripts,
	}, true
}

func sliceLen(v any) int {
	if v == nil {
		return 0
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() == reflect.Slice {
		return rv.Len()
	}
	return 0
}

func sliceMaps(v any) []map[string]any {
	switch s := v.(type) {
	case []map[string]any:
		return s
	case []any:
		out := make([]map[string]any, 0, len(s))
		for _, item := range s {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	default:
		return nil
	}
}

func intFromAny(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	default:
		return 0, false
	}
}

// routingNote formats human-readable escalation/fallback context for a call.
func routingNote(r runtime.Routing) string {
	var parts []string
	if r.Escalated {
		parts = append(parts, "escalated to frontier")
	}
	if r.FallbackFrom != "" {
		parts = append(parts, "fallback from "+r.FallbackFrom)
	}
	return strings.Join(parts, "; ")
}

func tierOrder(t string) int {
	switch t {
	case tiers.Lightweight:
		return 0
	case tiers.Mid:
		return 1
	case tiers.Frontier:
		return 2
	default:
		return 3
	}
}

func sortTiers(ts []string) {
	slices.SortFunc(ts, func(a, b string) int {
		if c := cmp.Compare(tierOrder(a), tierOrder(b)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})
}

// summarizeSkills computes per-skill application roll-ups and downstream
// call-stack outcomes (CallsAfter, FailuresAfter, CostAfterUSD) across nodes.
func summarizeSkills(nodes []api.ReasoningNode) []api.ReasoningSkillSummary {
	idToIdx := make(map[string]int, len(nodes))
	for i, n := range nodes {
		idToIdx[n.ID] = i
	}
	parentIdx := make([]int, len(nodes))
	for i, n := range nodes {
		if idx, ok := idToIdx[n.Parent]; ok && n.Parent != "" {
			parentIdx[i] = idx
		} else {
			parentIdx[i] = -1
		}
	}
	enclosingScope := func(idx int) int {
		cur := parentIdx[idx]
		for cur >= 0 {
			if nodes[cur].Kind == api.NodeTurn || nodes[cur].Kind == api.NodeAgent {
				return cur
			}
			cur = parentIdx[cur]
		}
		return -1
	}
	directChildUnder := func(idx, scopeIdx int) int {
		if scopeIdx < 0 || idx == scopeIdx {
			return -1
		}
		cur := idx
		for cur >= 0 {
			p := parentIdx[cur]
			if p == scopeIdx {
				return cur
			}
			cur = p
		}
		return -1
	}

	type skillAcc struct {
		summary    api.ReasoningSkillSummary
		agents     map[string]bool
		turns      map[int]bool
		scopeSlots map[int]int // scopeIdx -> earliest trigger slot index
	}
	var order []string
	byName := map[string]*skillAcc{}
	get := func(name string) *skillAcc {
		if acc, ok := byName[name]; ok {
			return acc
		}
		acc := &skillAcc{
			summary:    api.ReasoningSkillSummary{Name: name},
			agents:     map[string]bool{},
			turns:      map[int]bool{},
			scopeSlots: map[int]int{},
		}
		byName[name] = acc
		order = append(order, name)
		return acc
	}

	for i, n := range nodes {
		if n.Kind != api.NodeSkill || n.SkillName == "" {
			continue
		}
		acc := get(n.SkillName)
		s := &acc.summary
		s.SkillType = max(s.SkillType, n.SkillType)
		s.AppliedType = max(s.AppliedType, n.SkillAppliedType)
		if s.SkillType < s.AppliedType {
			s.SkillType = s.AppliedType
		}
		if n.SkillMeta {
			s.Meta = true
		}
		s.RefsAvailable = max(s.RefsAvailable, n.RefsAvailable)
		s.ScriptsAvailable = max(s.ScriptsAvailable, n.ScriptsAvailable)
		switch n.SkillAction {
		case api.SkillActionActivate:
			if n.Status != api.NodeFailed {
				s.Activations++
			}
		case api.SkillActionMention:
			s.Mentions++
		case api.SkillActionCommand:
			s.Commands++
		case api.SkillActionReference:
			if n.RefsRead > 0 {
				s.RefsRead += n.RefsRead
			}
		case api.SkillActionScript:
			if n.ScriptsRun > 0 {
				s.ScriptsRun += n.ScriptsRun
			}
		}
		if n.Status == api.NodeFailed {
			s.Failures++
		}
		if n.Author != "" {
			acc.agents[n.Author] = true
		}
		acc.turns[n.TurnIndex] = true

		if n.SkillAppliedType > 0 {
			scopeIdx := enclosingScope(i)
			if slot := directChildUnder(i, scopeIdx); slot >= 0 {
				if prev, ok := acc.scopeSlots[scopeIdx]; !ok || slot < prev {
					acc.scopeSlots[scopeIdx] = slot
				}
			}
		}
	}
	if len(order) == 0 {
		return nil
	}

	out := make([]api.ReasoningSkillSummary, 0, len(order))
	for _, name := range order {
		acc := byName[name]
		if len(acc.scopeSlots) > 0 {
			for j, n := range nodes {
				isCallNode := n.Kind == api.NodeCall
				isFailNode := n.Status == api.NodeFailed && n.Kind != api.NodeTurn
				if !isCallNode && !isFailNode {
					continue
				}
				downstream := false
				for scopeIdx, triggerSlot := range acc.scopeSlots {
					if slot := directChildUnder(j, scopeIdx); slot > triggerSlot {
						downstream = true
						break
					}
				}
				if !downstream {
					continue
				}
				if isCallNode {
					acc.summary.CallsAfter++
					if n.Usage != nil {
						acc.summary.CostAfterUSD += n.Usage.CostUSD
					}
				}
				if isFailNode {
					acc.summary.FailuresAfter++
				}
			}
		}
		if len(acc.agents) > 0 {
			agents := make([]string, 0, len(acc.agents))
			for a := range acc.agents {
				agents = append(agents, a)
			}
			slices.Sort(agents)
			acc.summary.Agents = agents
		}
		if len(acc.turns) > 0 {
			turns := make([]int, 0, len(acc.turns))
			for t := range acc.turns {
				turns = append(turns, t)
			}
			slices.Sort(turns)
			acc.summary.Turns = turns
		}
		out = append(out, acc.summary)
	}
	return out
}

// summarizeRouting aggregates model-tier usage, escalations, fallbacks, and
// dynamic effort calls across all NodeCall nodes in the graph.
func summarizeRouting(nodes []api.ReasoningNode, fallbackIdx map[int]bool) api.ReasoningRoutingSummary {
	var out api.ReasoningRoutingSummary
	byTier := map[string]*api.Usage{}
	for i, n := range nodes {
		if n.Kind != api.NodeCall {
			continue
		}
		if n.Tier != "" {
			u := byTier[n.Tier]
			if u == nil {
				u = &api.Usage{Priced: true}
				byTier[n.Tier] = u
			}
			if n.Usage != nil {
				u.Add(*n.Usage)
			}
		}
		if n.Escalated {
			out.Escalations++
		}
		if fallbackIdx[i] {
			out.Fallbacks++
		}
		if n.Effort != "" {
			out.DynamicEffortCalls++
		}
	}
	if len(byTier) > 0 {
		tierNames := make([]string, 0, len(byTier))
		for t := range byTier {
			tierNames = append(tierNames, t)
		}
		sortTiers(tierNames)
		out.ByTier = make([]api.TierUsage, 0, len(tierNames))
		for _, t := range tierNames {
			out.ByTier = append(out.ByTier, api.TierUsage{Tier: t, Usage: *byTier[t]})
		}
	}
	return out
}

// seedPriorSkills scans turns prior to the selected turn (and sub-agent events
// before cutoff) so single-turn views preserve declared skill metadata for
// skills activated in earlier turns.
func (b *reasoningBuilder) seedPriorSkills(prior []turnSpan, subs []*adksession.Event, cutoff time.Time) {
	if len(prior) == 0 {
		return
	}
	seedEvents := func(evs []*adksession.Event) {
		pending := map[string]agentSkillKey{}
		for _, ev := range evs {
			if ev == nil || ev.Content == nil || ev.Partial {
				continue
			}
			for _, p := range ev.Content.Parts {
				if fc := p.FunctionCall; fc != nil && fc.Name == "activate_skill" {
					if name := skillArgName(fc.Name, fc.Args); name != "" {
						pending[fc.ID] = agentSkillKey{agent: ev.Author, skill: name}
					}
				}
				if fr := p.FunctionResponse; fr != nil {
					if key, ok := pending[fr.ID]; ok {
						delete(pending, fr.ID)
						if e, _ := fr.Response["error"].(string); e != "" {
							continue
						}
						if m, ok := skillMetaFromResponse(fr.Response); ok {
							b.rememberMeta(key.agent, key.skill, m)
						}
					}
				}
			}
		}
	}
	for _, t := range prior {
		seedEvents(t.evs)
	}
	var priorSubs []*adksession.Event
	for _, ev := range subs {
		if ev != nil && ev.Timestamp.Before(cutoff) {
			priorSubs = append(priorSubs, ev)
		}
	}
	seedEvents(priorSubs)
}

func (b *reasoningBuilder) rememberMeta(agent, name string, m skillMeta) {
	if name == "" || m.skillType == 0 {
		return
	}
	b.knownMeta[agentSkillKey{agent: agent, skill: name}] = m
	b.latestKnownMeta[name] = m
}

func (b *reasoningBuilder) recordActiveSkill(agent, name string, nodeIdx int, m skillMeta) {
	if name == "" {
		return
	}
	b.activeNode[agentSkillKey{agent: agent, skill: name}] = nodeIdx
	b.latestActiveNode[name] = nodeIdx
	b.rememberMeta(agent, name, m)
}

func (b *reasoningBuilder) findActiveSkill(agent, name string) (int, bool) {
	if idx, ok := b.activeNode[agentSkillKey{agent: agent, skill: name}]; ok {
		return idx, true
	}
	idx, ok := b.latestActiveNode[name]
	return idx, ok
}

func (b *reasoningBuilder) resolveSkillMeta(agent, name string) skillMeta {
	if m, ok := b.knownMeta[agentSkillKey{agent: agent, skill: name}]; ok {
		return m
	}
	if m, ok := b.latestKnownMeta[name]; ok {
		return m
	}
	if b.lookup != nil && name != "" {
		if st, isMeta, refs, scripts := b.lookup(agent, name); st > 0 {
			return skillMeta{skillType: st, isMeta: isMeta, refs: refs, scripts: scripts}
		}
	}
	return skillMeta{}
}

// skillCallNode creates a NodeSkill for activate_skill, read_skill_file, or
// run_skill_script while its result is still pending.
func (b *reasoningBuilder) skillCallNode(fc *genai.FunctionCall, parent, author string, start time.Time) api.ReasoningNode {
	skillName := skillArgName(fc.Name, fc.Args)
	m := b.resolveSkillMeta(author, skillName)
	n := api.ReasoningNode{
		Parent:           parent,
		Kind:             api.NodeSkill,
		Tool:             fc.Name,
		Title:            cmp.Or(skillName, fc.Name),
		Args:             clipValues(fc.Args),
		Author:           author,
		Status:           api.NodeRunning,
		Start:            start,
		SkillName:        skillName,
		SkillType:        m.skillType,
		SkillMeta:        m.isMeta,
		RefsAvailable:    m.refs,
		ScriptsAvailable: m.scripts,
	}
	switch fc.Name {
	case "activate_skill":
		n.SkillAction = api.SkillActionActivate
		n.SkillType = max(n.SkillType, skills.SkillTypeInstructions)
		n.SkillAppliedType = skills.SkillTypeInstructions
	case "read_skill_file":
		n.SkillAction = api.SkillActionReference
		if path := strArg(fc.Args, "path"); path != "" && skillName != "" {
			n.Title = skillName + " · " + path
		}
		n.SkillType = max(n.SkillType, skills.SkillTypeReferences)
		n.SkillAppliedType = skills.SkillTypeReferences
		n.RefsRead = 1
	case "run_skill_script":
		n.SkillAction = api.SkillActionScript
		if script := strArg(fc.Args, "script"); script != "" && skillName != "" {
			n.Title = skillName + " · " + script
		}
		n.SkillType = skills.SkillTypeScripts
		n.SkillAppliedType = skills.SkillTypeScripts
		n.ScriptsRun = 1
	}
	return n
}

// finishSkill updates a NodeSkill node with its FunctionResponse, syncing
// declared artifact counts and upgrading realized depth on its activation node.
func (b *reasoningBuilder) finishSkill(i int, res map[string]any) {
	n := &b.nodes[i]
	switch n.SkillAction {
	case api.SkillActionActivate:
		if n.Status == api.NodeFailed {
			n.SkillAppliedType = 0
			return
		}
		if sn := strArg(res, "skill_name"); sn != "" && n.SkillName == "" {
			n.SkillName, n.Title = sn, sn
		}
		m, fromResp := skillMetaFromResponse(res)
		if !fromResp {
			m = b.resolveSkillMeta(n.Author, n.SkillName)
			if m.skillType == 0 {
				m.skillType = skills.SkillTypeInstructions
			}
		}
		n.SkillType = m.skillType
		n.SkillMeta = m.isMeta
		n.RefsAvailable = m.refs
		n.ScriptsAvailable = m.scripts
		n.SkillAppliedType = max(n.SkillAppliedType, skills.SkillTypeInstructions)
		b.recordActiveSkill(n.Author, n.SkillName, i, m)

	case api.SkillActionReference:
		if n.Status == api.NodeFailed {
			n.RefsRead = 0
			n.SkillAppliedType = 0
			return
		}
		n.RefsRead = 1
		n.SkillAppliedType = skills.SkillTypeReferences
		n.SkillType = max(n.SkillType, skills.SkillTypeReferences)
		if actIdx, ok := b.findActiveSkill(n.Author, n.SkillName); ok {
			act := &b.nodes[actIdx]
			act.RefsRead++
			act.SkillAppliedType = max(act.SkillAppliedType, skills.SkillTypeReferences)
			act.SkillType = max(act.SkillType, skills.SkillTypeReferences)
			n.SkillType = max(n.SkillType, act.SkillType)
			n.RefsAvailable = max(n.RefsAvailable, act.RefsAvailable)
			n.ScriptsAvailable = max(n.ScriptsAvailable, act.ScriptsAvailable)
			n.SkillMeta = n.SkillMeta || act.SkillMeta
		}

	case api.SkillActionScript:
		timedOut, _ := res["timed_out"].(bool)
		exitCode, hasExit := intFromAny(res["exit_code"])
		if timedOut || (hasExit && exitCode != 0) {
			n.Status = api.NodeFailed
		}
		scriptRan := n.Status == api.NodeOK || timedOut || (hasExit && exitCode != 0)
		if !scriptRan {
			n.ScriptsRun = 0
			n.SkillAppliedType = 0
			return
		}
		n.ScriptsRun = 1
		n.SkillAppliedType = skills.SkillTypeScripts
		n.SkillType = skills.SkillTypeScripts
		if actIdx, ok := b.findActiveSkill(n.Author, n.SkillName); ok {
			act := &b.nodes[actIdx]
			act.ScriptsRun++
			act.SkillAppliedType = skills.SkillTypeScripts
			act.SkillType = skills.SkillTypeScripts
			n.RefsAvailable = max(n.RefsAvailable, act.RefsAvailable)
			n.ScriptsAvailable = max(n.ScriptsAvailable, act.ScriptsAvailable)
			n.SkillMeta = n.SkillMeta || act.SkillMeta
		}
	}
}
