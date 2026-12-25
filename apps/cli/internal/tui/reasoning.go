// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/i18n"
)

// cmdReasoning is /reasoning [turn|all|turns] [--full] [--all] [--skills]
// [--skill-type 1|2|3] [--tier lightweight|mid|frontier|escalated] [--failed]:
// a turn's or full session's reasoning graph as a tree (spec_067_cli_parity
// CLP-47, spec_066_reasoning).
func cmdReasoning(app *App, args []string) {
	active, ok := app.Workspace.ActiveSession()
	if !ok {
		fmt.Printf("%s✗ %s%s\n", Red, i18n.T("session.none_active"), Reset)
		return
	}
	turn, global, list, filter, valid := parseReasoningArgs(args)
	if !valid {
		fmt.Printf("%s%s%s\n", Yellow, i18n.T("reasoning.usage"), Reset)
		return
	}
	r, err := app.Workspace.Reasoning(active.ID, api.ReasoningOptions{Turn: turn, Global: global})
	if err != nil {
		fmt.Printf("%s✗ %s%s\n", Red, safe(err.Error()), Reset)
		return
	}
	if list {
		PrintReasoningTurns(os.Stdout, r)
		return
	}
	PrintReasoningFiltered(os.Stdout, r, filter)
}

// PrintReasoningTurns lists a session's turns: each one's number, prompt,
// calls, steps of reasoning, skills, tiers and cost.
func PrintReasoningTurns(out io.Writer, r api.Reasoning) {
	if len(r.Turns) == 0 {
		fmt.Fprintf(out, "%s%s%s\n", Dim, i18n.T("reasoning.none"), Reset)
		return
	}
	fmt.Fprintln(out)
	for _, t := range r.Turns {
		fmt.Fprintf(out, "  %s%3d%s  %s  %s%s%s\n", Bold, t.Index+1, Reset, safe(clipLine(t.Prompt, 70)), Dim, turnSummaryFacts(t), Reset)
	}
	fmt.Fprintf(out, "\n  %s%s%s\n\n", Dim, i18n.T("reasoning.pick"), Reset)
}

// PrintReasoning draws one turn's (or global) graph as a tree: its calls with
// their model, routing tier, tokens, time and cost; under each, its steps of
// reasoning, its skills ([T1]/[T2]/[T3]), tools (✓ or ✗) and sub-agents (their
// calls nested), and its words. full prints each node's text too.
func PrintReasoning(out io.Writer, r api.Reasoning, full bool) {
	PrintReasoningFiltered(out, r, ReasoningFilter{Full: full})
}

// PrintReasoningFiltered draws a single-turn or global multi-turn reasoning
// graph filtered by filter, followed by a compact Skill & Routing Summary when
// skill or routing metadata is present.
func PrintReasoningFiltered(out io.Writer, r api.Reasoning, filter ReasoningFilter) {
	if len(r.Turns) == 0 || len(r.Nodes) == 0 {
		fmt.Fprintf(out, "%s%s%s\n", Dim, i18n.T("reasoning.none"), Reset)
		return
	}
	filtered := FilterReasoning(r, filter)
	if filter.Active() && len(filtered.Nodes) == 0 {
		fmt.Fprintf(out, "%s%s%s\n", Dim, i18n.T("reasoning.no_matches"), Reset)
		return
	}

	turnByIndex := make(map[int]api.ReasoningTurn, len(r.Turns))
	for _, t := range r.Turns {
		turnByIndex[t.Index] = t
	}
	children := map[string][]api.ReasoningNode{}
	var roots []api.ReasoningNode
	for _, n := range filtered.Nodes {
		if n.Kind == api.NodeTurn {
			roots = append(roots, n)
			continue
		}
		children[n.Parent] = append(children[n.Parent], n)
	}

	var draw func(parent, indent string)
	draw = func(parent, indent string) {
		kids := children[parent]
		for i, n := range kids {
			last := i == len(kids)-1
			branch, next := "├─ ", "│  "
			if last {
				branch, next = "└─ ", "   "
			}
			fmt.Fprintf(out, "%s%s%s\n", indent, branch, nodeLine(n))
			if filter.Full && n.Text != "" && n.Kind != api.NodeCall {
				for _, l := range strings.Split(strings.TrimSpace(n.Text), "\n") {
					fmt.Fprintf(out, "%s%s  %s%s%s\n", indent, next, Dim, safe(l), Reset)
				}
			}
			draw(n.ID, indent+next)
		}
	}

	if r.Global {
		fmt.Fprintf(out, "\n%s%s%s\n", Bold, i18n.T("reasoning.global_header", "count", strconv.Itoa(len(r.Turns))), Reset)
		for _, rn := range roots {
			t, ok := turnByIndex[rn.TurnIndex]
			if !ok {
				t = api.ReasoningTurn{Index: rn.TurnIndex, Prompt: rn.Title}
			}
			printTurnHeader(out, t, len(r.Turns))
			draw(rn.ID, "")
		}
	} else {
		idx := min(max(r.Turn, 0), len(r.Turns)-1)
		printTurnHeader(out, r.Turns[idx], len(r.Turns))
		root := ""
		if len(roots) > 0 {
			root = roots[0].ID
		}
		draw(root, "")
	}

	if r.Cut {
		key := "reasoning.cut"
		if r.Global {
			key = "reasoning.cut_global"
		}
		fmt.Fprintf(out, "%s%s%s\n", Yellow, i18n.T(key), Reset)
	}

	printReasoningSummary(out, filtered)

	hint := i18n.T("reasoning.more")
	if filter.Full {
		hint = i18n.T("reasoning.less")
	}
	fmt.Fprintf(out, "\n%s%s%s\n\n", Dim, hint, Reset)
}

func printTurnHeader(out io.Writer, t api.ReasoningTurn, totalTurns int) {
	fmt.Fprintf(out, "\n%s%s%s  %s\n", Bold, i18n.T("reasoning.turn", "n", strconv.Itoa(t.Index+1), "of", strconv.Itoa(totalTurns)), Reset, safe(clipLine(t.Prompt, 80)))
	fmt.Fprintf(out, "%s%s%s\n", Dim, turnSummaryFacts(t), Reset)
}

// printReasoningSummary prints a compact Skill & Routing Summary section after
// the tree whenever skill applications or routing telemetry are present.
func printReasoningSummary(out io.Writer, r api.Reasoning) {
	hasSkills := len(r.Skills) > 0
	hasRouting := len(r.Routing.ByTier) > 0 || r.Routing.Escalations > 0 || r.Routing.Fallbacks > 0 || r.Routing.DynamicEffortCalls > 0
	if !hasSkills && !hasRouting {
		return
	}
	fmt.Fprintf(out, "\n%s%s%s\n", Bold, i18n.T("reasoning.summary_heading"), Reset)
	if hasSkills {
		fmt.Fprintf(out, "  %s%s:%s\n", Dim, i18n.T("reasoning.summary_skills"), Reset)
		for _, s := range r.Skills {
			fmt.Fprintf(out, "    %s\n", skillSummaryLine(s))
		}
	}
	if hasRouting {
		fmt.Fprintf(out, "  %s%s:%s\n", Dim, i18n.T("reasoning.summary_routing"), Reset)
		for _, tu := range r.Routing.ByTier {
			fmt.Fprintf(out, "    %s\n", tierUsageLine(tu))
		}
		var counters []string
		if r.Routing.Escalations > 0 {
			counters = append(counters, Yellow+i18n.N("reasoning.escalations", r.Routing.Escalations)+Reset)
		}
		if r.Routing.Fallbacks > 0 {
			counters = append(counters, Yellow+i18n.N("reasoning.fallbacks", r.Routing.Fallbacks)+Reset)
		}
		if r.Routing.DynamicEffortCalls > 0 {
			counters = append(counters, Dim+i18n.N("reasoning.dynamic_effort", r.Routing.DynamicEffortCalls)+Reset)
		}
		if len(counters) > 0 {
			fmt.Fprintf(out, "    %s\n", strings.Join(counters, Dim+" · "+Reset))
		}
	}
}

func skillSummaryLine(s api.ReasoningSkillSummary) string {
	var parts []string
	name := Bold + safe(s.Name) + Reset
	if s.Meta {
		name += " " + Dim + "(" + i18n.T("reasoning.skill_meta") + ")" + Reset
	}
	parts = append(parts, skillTypeBadge(s.SkillType)+" "+name)

	var facts []string
	if triggers := s.Activations + s.Mentions + s.Commands; triggers > 0 {
		facts = append(facts, fmt.Sprintf("%dx", triggers))
	}
	if s.SkillType >= 2 && s.AppliedType > 0 {
		facts = append(facts, i18n.T("reasoning.skill_depth", "applied", strconv.Itoa(s.AppliedType), "declared", strconv.Itoa(s.SkillType)))
	}
	if s.RefsAvailable > 0 || s.RefsRead > 0 {
		facts = append(facts, i18n.T("reasoning.skill_refs", "read", strconv.Itoa(s.RefsRead), "avail", strconv.Itoa(s.RefsAvailable)))
	}
	if s.ScriptsAvailable > 0 || s.ScriptsRun > 0 {
		facts = append(facts, i18n.T("reasoning.skill_scripts", "run", strconv.Itoa(s.ScriptsRun), "avail", strconv.Itoa(s.ScriptsAvailable)))
	}
	if s.CallsAfter > 0 {
		after := i18n.T("reasoning.skill_after", "calls", i18n.N("reasoning.calls", s.CallsAfter))
		if s.CostAfterUSD > 0 {
			after += " " + fmt.Sprintf("$%.4f", s.CostAfterUSD)
		}
		facts = append(facts, after)
	}
	line := strings.Join(parts, " ")
	if len(facts) > 0 {
		line += " " + Dim + strings.Join(facts, " · ") + Reset
	}
	if s.Failures > 0 {
		line += " " + Red + i18n.T("reasoning.skill_failed", "count", strconv.Itoa(s.Failures)) + Reset
	}
	return line
}

func tierUsageLine(tu api.TierUsage) string {
	facts := []string{i18n.N("reasoning.calls", tu.Usage.Calls)}
	if tu.Usage.Input > 0 || tu.Usage.Output > 0 {
		facts = append(facts, humanTokens(tu.Usage.Input)+" in", humanTokens(tu.Usage.Output)+" out")
	}
	if tu.Usage.Priced && tu.Usage.CostUSD > 0 {
		facts = append(facts, fmt.Sprintf("$%.4f", tu.Usage.CostUSD))
	}
	return tierBadge(tu.Tier) + " " + Dim + strings.Join(facts, " · ") + Reset
}

// nodeLine is a node as one line of the tree.
func nodeLine(n api.ReasoningNode) string {
	switch n.Kind {
	case api.NodeCall:
		return callLine(n)
	case api.NodeThought:
		return Magenta + "◆ " + Reset + safe(clipLine(n.Title, 90))
	case api.NodeSkill:
		return skillLine(n)
	case api.NodeTool:
		return toolLine(n)
	case api.NodeAgent:
		return agentLine(n)
	case api.NodeText:
		return Dim + "“" + Reset + safe(clipLine(n.Text, 90)) + Dim + "”" + Reset
	}
	return safe(clipLine(n.Title, 90))
}

func callLine(n api.ReasoningNode) string {
	model := n.Model
	if n.Author != "" && n.Author != "conductor" && n.Author != "blitz" {
		model = n.Author + " · " + model
	}
	facts := []string{}
	if n.Usage != nil {
		facts = append(facts, humanTokens(n.Usage.Input)+" in", humanTokens(n.Usage.Output)+" out")
		if n.Usage.Priced && n.Usage.CostUSD > 0 {
			facts = append(facts, fmt.Sprintf("$%.4f", n.Usage.CostUSD))
		}
	}
	if n.Effort != "" {
		facts = append(facts, i18n.T("reasoning.effort", "effort", safe(n.Effort)))
	}
	if n.Duration > 0 {
		facts = append(facts, shortDuration(n.Duration))
	}
	hidden := ""
	if n.Hidden {
		hidden = Dim + " · " + i18n.T("reasoning.hidden") + Reset
	}
	line := Bold + safe(model) + Reset + routingBadges(n.Tier, n.Escalated, n.RoutingNote)
	if len(facts) > 0 {
		line += " " + Dim + strings.Join(facts, " · ") + Reset
	}
	return line + hidden
}

func skillLine(n api.ReasoningNode) string {
	mark, color := statusMark(n.Status)
	name := cmp.Or(n.SkillName, n.Title)
	var details []string
	if action := skillActionLabel(n.SkillAction); action != "" {
		details = append(details, action)
	}
	if n.SkillAction == api.SkillActionReference || n.SkillAction == api.SkillActionScript {
		if args := skillArgLine(n); args != "" {
			details = append(details, safe(clipLine(args, 60)))
		}
	} else {
		if n.SkillMeta {
			details = append(details, i18n.T("reasoning.skill_meta"))
		}
		if n.RefsAvailable > 0 || n.RefsRead > 0 {
			details = append(details, i18n.T("reasoning.skill_refs", "read", strconv.Itoa(n.RefsRead), "avail", strconv.Itoa(n.RefsAvailable)))
		}
		if n.ScriptsAvailable > 0 || n.ScriptsRun > 0 {
			details = append(details, i18n.T("reasoning.skill_scripts", "run", strconv.Itoa(n.ScriptsRun), "avail", strconv.Itoa(n.ScriptsAvailable)))
		}
		if n.SkillType >= 2 && n.SkillAppliedType > 0 && n.SkillAppliedType < n.SkillType {
			details = append(details, i18n.T("reasoning.skill_depth", "applied", strconv.Itoa(n.SkillAppliedType), "declared", strconv.Itoa(n.SkillType)))
		}
	}
	if n.Duration > 0 {
		details = append(details, shortDuration(n.Duration))
	}
	suffix := ""
	if len(details) > 0 {
		suffix = " " + Dim + strings.Join(details, " · ") + Reset
	}
	return fmt.Sprintf("%s%s%s %s %s%s%s%s", color, mark, Reset, skillTypeBadge(n.SkillType), Bold, safe(name), Reset, suffix)
}

func toolLine(n api.ReasoningNode) string {
	mark, color := statusMark(n.Status)
	args := ""
	if len(n.Args) > 0 {
		args = " " + Dim + safe(clipLine(argLine(n.Args), 70)) + Reset
	}
	d := ""
	if n.Duration > 0 {
		d = Dim + " · " + shortDuration(n.Duration) + Reset
	}
	return fmt.Sprintf("%s%s%s %s%s%s", color, mark, Reset, safe(n.Tool), args, d)
}

func agentLine(n api.ReasoningNode) string {
	return Cyan + "▸ " + Reset + Bold + safe(n.Title) + Reset + routingBadges(n.Tier, n.Escalated, n.RoutingNote)
}

func statusMark(status string) (mark, color string) {
	switch status {
	case api.NodeFailed:
		return "✗", Red
	case api.NodeRunning:
		return "…", Yellow
	default:
		return "✓", Green
	}
}

func normalizedSkillType(t int) int {
	if t == 3 {
		return 3
	}
	if t == 2 {
		return 2
	}
	return 1
}

func skillTypeBadge(t int) string {
	nt := normalizedSkillType(t)
	color := Cyan
	switch nt {
	case 2:
		color = Blue
	case 3:
		color = Magenta
	}
	return color + fmt.Sprintf("[T%d]", nt) + Reset
}

func tierBadge(tier string) string {
	color := Cyan
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "lightweight":
		color = Dim
	case "mid":
		color = Cyan
	case "frontier":
		color = Magenta
	}
	return color + "[" + safe(tier) + "]" + Reset
}

func routingBadges(tier string, escalated bool, note string) string {
	var b strings.Builder
	if tier != "" {
		b.WriteByte(' ')
		b.WriteString(tierBadge(tier))
	}
	if escalated {
		b.WriteByte(' ')
		b.WriteString(Yellow + "[" + i18n.T("reasoning.escalated") + "]" + Reset)
	} else if note != "" {
		b.WriteByte(' ')
		b.WriteString(Yellow + "[" + i18n.T("reasoning.fallback") + "]" + Reset)
	}
	return b.String()
}

func skillActionLabel(action string) string {
	switch action {
	case api.SkillActionActivate:
		return i18n.T("reasoning.skill_action.activate")
	case api.SkillActionMention:
		return i18n.T("reasoning.skill_action.mention")
	case api.SkillActionCommand:
		return i18n.T("reasoning.skill_action.command")
	case api.SkillActionReference:
		return i18n.T("reasoning.skill_action.reference")
	case api.SkillActionScript:
		return i18n.T("reasoning.skill_action.script")
	default:
		return i18n.T("reasoning.skill_action.activate")
	}
}

func skillArgLine(n api.ReasoningNode) string {
	if len(n.Args) == 0 {
		return ""
	}
	filtered := make(map[string]any, len(n.Args))
	for k, v := range n.Args {
		if (k == "skill" || k == "skill_name") && fmt.Sprint(v) == n.SkillName {
			continue
		}
		filtered[k] = v
	}
	if len(filtered) == 0 {
		return ""
	}
	return argLine(filtered)
}

// argLine is a tool's arguments in a line: key=value, sorted.
func argLine(args map[string]any) string {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+clipLine(fmt.Sprint(args[k]), 40))
	}
	return strings.Join(parts, " ")
}

func turnSummaryFacts(t api.ReasoningTurn) string {
	facts := []string{i18n.N("reasoning.calls", t.Calls), i18n.N("reasoning.steps", t.Thoughts)}
	if t.Skills > 0 {
		facts = append(facts, i18n.N("reasoning.skills", t.Skills))
	}
	if len(t.Tiers) > 0 {
		facts = append(facts, strings.Join(t.Tiers, "→"))
	}
	if t.Usage.Priced && t.Usage.CostUSD > 0 {
		facts = append(facts, fmt.Sprintf("$%.4f", t.Usage.CostUSD))
	}
	return strings.Join(facts, " · ")
}

// clipLine is s on one line, at most n runes.
func clipLine(s string, n int) string { return clip(oneLine(s), n) }

// shortDuration is d in a word: 850ms, 2.1s, 3m4s.
func shortDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
	case d < time.Minute:
		return strconv.FormatFloat(d.Seconds(), 'f', 1, 64) + "s"
	}
	return d.Round(time.Second).String()
}
