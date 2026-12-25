// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/retail-cortex/blitz/pkg/api"
)

func sampleReasoning() api.Reasoning {
	u := &api.Usage{Input: 12_400, Output: 830, CostUSD: 0.0031, Priced: true}
	return api.Reasoning{
		Turns: []api.ReasoningTurn{{Index: 0, Prompt: "fix the failing test", Calls: 2, Thoughts: 2, Usage: api.Usage{CostUSD: 0.004, Priced: true}}},
		Turn:  0,
		Nodes: []api.ReasoningNode{
			{ID: "t", Kind: "turn", Title: "fix the failing test"},
			{ID: "c1", Parent: "t", Kind: "call", Model: "gemini-flash", Author: "conductor", Usage: u, Duration: 2100 * time.Millisecond},
			{ID: "th1", Parent: "c1", Kind: "thought", Title: "Finding the test", Text: "It's in pkg/x.\nThe assertion is wrong."},
			{ID: "tool1", Parent: "c1", Kind: "tool", Tool: "run_shell_command", Args: map[string]any{"command": "go test ./..."}, Status: api.NodeFailed, Duration: 1300 * time.Millisecond},
			{ID: "a1", Parent: "c1", Kind: "agent", Title: "reviewer"},
			{ID: "c2", Parent: "a1", Kind: "call", Model: "claude", Author: "reviewer", Hidden: true},
			{ID: "x", Parent: "c2", Kind: "text", Text: "Looks right now."},
		},
	}
}

func sampleGlobalReasoning() api.Reasoning {
	uMid := &api.Usage{Calls: 1, Input: 4_000, Output: 250, CostUSD: 0.0012, Priced: true}
	uFrontier := &api.Usage{Calls: 1, Input: 15_000, Output: 1_200, CostUSD: 0.0185, Priced: true}
	return api.Reasoning{
		Global: true,
		Turn:   -1,
		Turns: []api.ReasoningTurn{
			{
				Index:      0,
				Prompt:     "check go conventions",
				Calls:      1,
				Thoughts:   1,
				Skills:     2,
				SkillNames: []string{"code-review", "go"},
				Tiers:      []string{"mid"},
				Usage:      api.Usage{Calls: 1, CostUSD: 0.0012, Priced: true},
			},
			{
				Index:      1,
				Prompt:     "run tdd audit and fix",
				Calls:      2,
				Thoughts:   0,
				Skills:     1,
				SkillNames: []string{"testing-tdd"},
				Tiers:      []string{"frontier"},
				Usage:      api.Usage{Calls: 2, CostUSD: 0.0185, Priced: true},
			},
		},
		Nodes: []api.ReasoningNode{
			{ID: "t0", Kind: api.NodeTurn, TurnIndex: 0, Title: "check go conventions"},
			{ID: "sk0", Parent: "t0", Kind: api.NodeSkill, TurnIndex: 0, SkillName: "code-review", SkillType: 1, SkillAppliedType: 1, SkillAction: api.SkillActionMention, Status: api.NodeOK},
			{ID: "c0", Parent: "t0", Kind: api.NodeCall, TurnIndex: 0, Model: "gemini-2.5-flash", Author: "conductor", Tier: "mid", Usage: uMid, Duration: 900 * time.Millisecond},
			{ID: "th0", Parent: "c0", Kind: api.NodeThought, TurnIndex: 0, Title: "Loading Go skill", Text: "Need references."},
			{ID: "sk1", Parent: "c0", Kind: api.NodeSkill, TurnIndex: 0, SkillName: "go", SkillType: 2, SkillAppliedType: 2, SkillAction: api.SkillActionActivate, RefsAvailable: 3, RefsRead: 1, Status: api.NodeOK, Duration: 15 * time.Millisecond},
			{ID: "sk2", Parent: "c0", Kind: api.NodeSkill, TurnIndex: 0, SkillName: "go", SkillType: 2, SkillAppliedType: 2, SkillAction: api.SkillActionReference, Args: map[string]any{"skill_name": "go", "path": "references/testing.md"}, Status: api.NodeOK, Duration: 8 * time.Millisecond},
			{ID: "tool0", Parent: "c0", Kind: api.NodeTool, TurnIndex: 0, Tool: "read_file", Args: map[string]any{"path": "main.go"}, Status: api.NodeOK, Duration: 4 * time.Millisecond},

			{ID: "t1", Kind: api.NodeTurn, TurnIndex: 1, Title: "run tdd audit and fix"},
			{ID: "sk_cmd", Parent: "t1", Kind: api.NodeSkill, TurnIndex: 1, SkillName: "check-preflight", SkillType: 1, SkillAppliedType: 1, SkillAction: api.SkillActionCommand, Status: api.NodeRunning},
			{ID: "c1", Parent: "t1", Kind: api.NodeCall, TurnIndex: 1, Model: "claude-opus", Author: "conductor", Tier: "frontier", Effort: "high", Escalated: true, Usage: uFrontier, Duration: 3200 * time.Millisecond},
			{ID: "sk3", Parent: "c1", Kind: api.NodeSkill, TurnIndex: 1, SkillName: "testing-tdd", SkillType: 3, SkillAppliedType: 1, SkillMeta: true, SkillAction: api.SkillActionActivate, ScriptsAvailable: 2, ScriptsRun: 1, Status: api.NodeOK, Duration: 22 * time.Millisecond},
			{ID: "sk4", Parent: "c1", Kind: api.NodeSkill, TurnIndex: 1, SkillName: "testing-tdd", SkillType: 3, SkillAppliedType: 3, SkillAction: api.SkillActionScript, Args: map[string]any{"skill": "testing-tdd", "script": "audit.py"}, Status: api.NodeFailed, Duration: 410 * time.Millisecond},
			{ID: "a1", Parent: "c1", Kind: api.NodeAgent, TurnIndex: 1, Title: "architect", Tier: "frontier", Escalated: true},
			{ID: "c2", Parent: "a1", Kind: api.NodeCall, TurnIndex: 1, Model: "gemini-2.5-pro", Author: "architect", Tier: "lightweight", RoutingNote: "fallback from primary"},
		},
		Skills: []api.ReasoningSkillSummary{
			{Name: "code-review", SkillType: 1, AppliedType: 1, Mentions: 1, CallsAfter: 1},
			{Name: "go", SkillType: 2, AppliedType: 2, Activations: 1, RefsAvailable: 3, RefsRead: 1, CallsAfter: 1, CostAfterUSD: 0.0012},
			{Name: "testing-tdd", SkillType: 3, AppliedType: 3, Meta: true, Activations: 1, ScriptsAvailable: 2, ScriptsRun: 1, Failures: 1, CallsAfter: 2, CostAfterUSD: 0.0185},
		},
		Routing: api.ReasoningRoutingSummary{
			ByTier: []api.TierUsage{
				{Tier: "mid", Usage: *uMid},
				{Tier: "frontier", Usage: *uFrontier},
			},
			Escalations:        1,
			Fallbacks:          1,
			DynamicEffortCalls: 1,
		},
	}
}

// /reasoning draws a turn as a tree (CLP-47).
func TestPrintReasoning(t *testing.T) {
	var b bytes.Buffer
	PrintReasoning(&b, sampleReasoning(), false)
	out := stripANSI(b.String())
	for _, want := range []string{
		"Turn 1 of 1  fix the failing test", "2 calls · 2 steps · $0.0040",
		"└─ gemini-flash 12.4k in · 830 out · $0.0031 · 2.1s",
		"   ├─ ◆ Finding the test", "✗ run_shell_command command=go test ./... · 1.3s",
		"└─ ▸ reviewer", "reviewer · claude · reasoned, kept by the provider", "“Looks right now.”", "--full shows",
	} {
		assert.Contains(t, out, want)
	}
	assert.NotContains(t, out, "The assertion is wrong", "the text only with --full")
	assert.NotContains(t, out, "Skill & Routing Summary", "no summary when neither skills nor routing present")
	b.Reset()
	PrintReasoning(&b, sampleReasoning(), true)
	assert.Contains(t, stripANSI(b.String()), "The assertion is wrong")
	b.Reset()
	PrintReasoning(&b, api.Reasoning{}, false)
	assert.Contains(t, b.String(), "No turn to show")
	b.Reset()
	PrintReasoningTurns(&b, sampleReasoning())
	assert.Contains(t, stripANSI(b.String()), "  1  fix the failing test  2 calls")
}

// Global multi-turn rendering includes skill type badges, routing tags, and
// the Skill & Routing Summary section.
func TestPrintReasoningGlobalAndSummary(t *testing.T) {
	r := sampleGlobalReasoning()
	r.Cut = true
	var b bytes.Buffer
	PrintReasoningFiltered(&b, r, ReasoningFilter{})
	out := stripANSI(b.String())

	for _, want := range []string{
		"All turns (2)",
		"Turn 1 of 2  check go conventions",
		"2 skills · mid",
		"Turn 2 of 2  run tdd audit and fix",
		"✓ [T1] code-review \\mention",
		"gemini-2.5-flash [mid] 4.0k in · 250 out · $0.0012 · 900ms",
		"✓ [T2] go activated · 1/3 refs · 15ms",
		"✓ [T2] go read ref · path=references/testing.md · 8ms",
		"… [T1] check-preflight /command",
		"claude-opus [frontier] [escalated] 15.0k in · 1.2k out · $0.0185 · effort: high · 3.2s",
		"✓ [T3] testing-tdd activated · meta · 1/2 scripts · depth 1/3 · 22ms",
		"✗ [T3] testing-tdd ran script · script=audit.py · 410ms",
		"▸ architect [frontier] [escalated]",
		"architect · gemini-2.5-pro [lightweight] [fallback]",
		"The session is longer than this",
		"Skill & Routing Summary",
		"Skills:",
		"[T1] code-review 1x · after: 1 call",
		"[T2] go 1x · depth 2/2 · 1/3 refs · after: 1 call $0.0012",
		"[T3] testing-tdd (meta) 1x · depth 3/3 · 1/2 scripts · after: 2 calls $0.0185 1 failed",
		"Routing:",
		"[mid] 1 call · 4.0k in · 250 out · $0.0012",
		"[frontier] 1 call · 15.0k in · 1.2k out · $0.0185",
		"1 escalation · 1 fallback · 1 dynamic effort call",
	} {
		assert.Contains(t, out, want)
	}

	b.Reset()
	PrintReasoningTurns(&b, r)
	turnsOut := stripANSI(b.String())
	assert.Contains(t, turnsOut, "2 skills · mid")
	assert.Contains(t, turnsOut, "1 skill · frontier")
}

// FilterReasoning and PrintReasoningFiltered apply --skills, --skill-type,
// --tier, and --failed while retaining ancestor spine nodes.
func TestFilterReasoning(t *testing.T) {
	base := sampleGlobalReasoning()
	cases := []struct {
		name        string
		filter      ReasoningFilter
		wantIn      []string
		wantOut     []string
		wantNoMatch bool
	}{
		{
			name:    "skills only",
			filter:  ReasoningFilter{SkillsOnly: true},
			wantIn:  []string{"[T1] code-review", "[T2] go", "[T3] testing-tdd", "gemini-2.5-flash [mid]", "claude-opus [frontier]"},
			wantOut: []string{"read_file", "Loading Go skill", "architect · gemini-2.5-pro"},
		},
		{
			name:    "skill type 1",
			filter:  ReasoningFilter{SkillType: 1},
			wantIn:  []string{"[T1] code-review", "[T1] check-preflight", "Turn 1 of 2", "Turn 2 of 2"},
			wantOut: []string{"[T2] go", "[T3] testing-tdd", "read_file"},
		},
		{
			name:    "skill type 2",
			filter:  ReasoningFilter{SkillType: 2},
			wantIn:  []string{"Turn 1 of 2", "gemini-2.5-flash [mid]", "[T2] go", "references/testing.md"},
			wantOut: []string{"Turn 2 of 2", "[T1] code-review", "[T3] testing-tdd"},
		},
		{
			name:    "skill type 3",
			filter:  ReasoningFilter{SkillType: 3},
			wantIn:  []string{"Turn 2 of 2", "claude-opus [frontier]", "[T3] testing-tdd", "script=audit.py"},
			wantOut: []string{"Turn 1 of 2", "[T2] go", "read_file"},
		},
		{
			name:    "tier mid",
			filter:  ReasoningFilter{Tier: "mid"},
			wantIn:  []string{"Turn 1 of 2", "gemini-2.5-flash [mid]", "[T2] go", "read_file", "[mid] 1 call"},
			wantOut: []string{"Turn 2 of 2", "claude-opus", "[frontier] 1 call"},
		},
		{
			name:    "tier frontier",
			filter:  ReasoningFilter{Tier: "frontier"},
			wantIn:  []string{"Turn 2 of 2", "claude-opus [frontier]", "[T3] testing-tdd", "[frontier] 1 call"},
			wantOut: []string{"Turn 1 of 2", "gemini-2.5-flash", "[mid] 1 call"},
		},
		{
			name:    "tier lightweight retains ancestor spine",
			filter:  ReasoningFilter{Tier: "lightweight"},
			wantIn:  []string{"Turn 2 of 2", "claude-opus [frontier] [escalated]", "▸ architect [frontier] [escalated]", "architect · gemini-2.5-pro [lightweight] [fallback]"},
			wantOut: []string{"Turn 1 of 2", "gemini-2.5-flash", "script=audit.py"},
		},
		{
			name:    "tier escalated",
			filter:  ReasoningFilter{Tier: "escalated"},
			wantIn:  []string{"Turn 2 of 2", "claude-opus [frontier] [escalated]", "▸ architect [frontier] [escalated]"},
			wantOut: []string{"Turn 1 of 2", "gemini-2.5-flash"},
		},
		{
			name:    "failed only",
			filter:  ReasoningFilter{OnlyFailed: true},
			wantIn:  []string{"Turn 2 of 2", "claude-opus [frontier]", "✗ [T3] testing-tdd ran script · script=audit.py"},
			wantOut: []string{"Turn 1 of 2", "read_file", "[T2] go"},
		},
		{
			name:        "no matches",
			filter:      ReasoningFilter{SkillType: 2, OnlyFailed: true},
			wantNoMatch: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			PrintReasoningFiltered(&b, base, tc.filter)
			out := stripANSI(b.String())
			if tc.wantNoMatch {
				assert.Contains(t, out, "No reasoning nodes match")
				return
			}
			for _, w := range tc.wantIn {
				assert.Contains(t, out, w)
			}
			for _, wo := range tc.wantOut {
				assert.NotContains(t, out, wo)
			}
		})
	}
}

func TestReasoningCommand(t *testing.T) {
	app := newTestApp(t, nil)
	_, _ = app.Workspace.NewSession()
	out := stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), "/reasoning", app) }))
	assert.Contains(t, out, "No turn to show")
	for _, bad := range []string{
		"/reasoning zero",
		"/reasoning --skill-type",
		"/reasoning --skill-type 4",
		"/reasoning --skill-type=0",
		"/reasoning --tier",
		"/reasoning --tier bogus",
	} {
		out = stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), bad, app) }))
		assert.Contains(t, out, "/reasoning [<turn>|all|turns]", bad)
	}
	assert.True(t, strings.Contains(shortDuration(850*time.Millisecond), "850ms"))
	assert.Equal(t, "3m4s", shortDuration(184*time.Second))
}

// /reasoning turns lists them; a turn by number, all/--all, and filter flags
// come back from the workspace.
func TestReasoningCommandArgs(t *testing.T) {
	app, s := stubApp(t, "")
	_, _ = app.Workspace.NewSession()
	var asked []api.ReasoningOptions
	s.reasoning = func(_ string, opts api.ReasoningOptions) (api.Reasoning, error) {
		asked = append(asked, opts)
		if opts.Global {
			return sampleGlobalReasoning(), nil
		}
		return sampleReasoning(), nil
	}
	out := stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), "/reasoning turns", app) }))
	assert.Contains(t, out, "fix the failing test")
	out = stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), "/reasoning 1 --full", app) }))
	assert.Contains(t, out, "The assertion is wrong")
	out = stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), "/reasoning all --skills --skill-type 2", app) }))
	assert.Contains(t, out, "All turns (2)")
	assert.Contains(t, out, "[T2] go")
	assert.NotContains(t, out, "[T3] testing-tdd")
	out = stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), "/reasoning --all --tier=frontier --failed", app) }))
	assert.Contains(t, out, "✗ [T3] testing-tdd")
	assert.NotContains(t, out, "gemini-2.5-flash")

	require.Equal(t, []api.ReasoningOptions{
		{Turn: -1, Global: false},
		{Turn: 0, Global: false},
		{Turn: -1, Global: true},
		{Turn: -1, Global: true},
	}, asked)

	s.reasoning = func(string, api.ReasoningOptions) (api.Reasoning, error) {
		return api.Reasoning{}, errors.New("no log")
	}
	assert.Contains(t, stripANSI(captureStdout(t, func() { HandleCommand(context.Background(), "/reasoning", app) })), "no log")
	app2, _ := stubApp(t, "")
	assert.Contains(t, stripANSI(captureStdout(t, func() { cmdReasoning(app2, nil) })), "✗")
}
