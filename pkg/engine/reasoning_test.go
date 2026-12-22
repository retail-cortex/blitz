// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	adksession "google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// A saved session's turns come back with the graph of the one asked for:
// its prompt, its model calls, the tools they called and what those
// returned (spec_066 RSN-01).
func TestWorkspaceReasoning(t *testing.T) {
	w, _ := openTestWith(t, nil,
		toolCall("list_files", map[string]any{"directory": "."}), text("Nothing much."),
		text("Hello again."))
	s := newSession(t, w)
	_, err := w.Run(context.Background(), s.ID, api.Turn{Text: "what's here?"}, func(api.Event) {})
	require.NoError(t, err)
	_, err = w.Run(context.Background(), s.ID, api.Turn{Text: "hi"}, func(api.Event) {})
	require.NoError(t, err)

	r, err := w.Reasoning(s.ID, api.ReasoningOptions{Turn: 0})
	require.NoError(t, err)
	require.Len(t, r.Turns, 2)
	assert.Equal(t, "what's here?", r.Turns[0].Prompt)
	assert.Equal(t, 2, r.Turns[0].Calls)
	assert.Equal(t, 0, r.Turn)
	assert.False(t, r.Global)
	assert.Equal(t, []string{"turn", "call", "tool", "call", "text"}, rzKinds(r.Nodes))
	assert.Equal(t, "list_files", r.Nodes[2].Tool)
	assert.Equal(t, api.NodeOK, r.Nodes[2].Status, "%v", r.Nodes[2].Result)
	assert.NotNil(t, r.Nodes[2].Result)
	assert.Equal(t, r.Nodes[1].ID, r.Nodes[2].Parent, "the tool hangs from the call that chose it")

	last, err := w.Reasoning(s.ID, api.ReasoningOptions{Turn: -1})
	require.NoError(t, err)
	assert.Equal(t, 1, last.Turn, "a negative turn is the last")
	assert.Equal(t, "Hello again.", last.Nodes[len(last.Nodes)-1].Text)

	global, err := w.Reasoning(s.ID, api.ReasoningOptions{Global: true})
	require.NoError(t, err)
	assert.True(t, global.Global)
	assert.Equal(t, -1, global.Turn)
	assert.Equal(t, []string{"turn", "call", "tool", "call", "text", "turn", "call", "text"}, rzKinds(global.Nodes))
	assert.Equal(t, 0, global.Nodes[0].TurnIndex)
	assert.Equal(t, 1, global.Nodes[5].TurnIndex)

	none, err := w.Reasoning("session-20990101-000000-none", api.ReasoningOptions{Turn: -1})
	require.NoError(t, err)
	assert.Empty(t, none.Turns)
	assert.Equal(t, -1, none.Turn)
	_, err = w.Reasoning("../x", api.ReasoningOptions{Turn: 0})
	assert.Error(t, err)
}

func rzKinds(nodes []api.ReasoningNode) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.Kind
	}
	return out
}

var rzT0 = time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)

func rzAt(s int) time.Time { return rzT0.Add(time.Duration(s) * time.Second) }

func rzPrompt(s int, text string) *adksession.Event {
	ev := &adksession.Event{InvocationID: "inv"}
	ev.Author, ev.Timestamp = "user", rzAt(s)
	ev.Content = genai.NewContentFromText(text, genai.RoleUser)
	return ev
}

func rzAnswer(s int, author string, thoughts int32, parts ...*genai.Part) *adksession.Event {
	ev := &adksession.Event{InvocationID: "inv"}
	ev.Author, ev.Timestamp = author, rzAt(s)
	ev.LLMResponse = model.LLMResponse{
		Content:        &genai.Content{Role: genai.RoleModel, Parts: parts},
		UsageMetadata:  &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 20, ThoughtsTokenCount: thoughts},
		CustomMetadata: map[string]any{runtime.OriginKey: map[string]any{"api": "gemini", "provider": "google", "model": "gemini-3-pro"}},
	}
	return ev
}

func rzThought(s string) *genai.Part { return &genai.Part{Text: s, Thought: true} }

func rzCall(id, name string, args map[string]any) *genai.Part {
	return &genai.Part{FunctionCall: &genai.FunctionCall{ID: id, Name: name, Args: args}}
}

func rzResponse(s int, author, id, name string, res map[string]any) *adksession.Event {
	ev := &adksession.Event{InvocationID: "inv"}
	ev.Author, ev.Timestamp = author, rzAt(s)
	ev.Content = &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{FunctionResponse: &genai.FunctionResponse{ID: id, Name: name, Response: res}}}}
	return ev
}

func rzPriced(_ string, um *genai.GenerateContentResponseUsageMetadata) api.Usage {
	u := tokensOnly(um)
	u.Priced, u.Unpriced, u.CostUSD = true, 0, 0.01
	return u
}

// Each case is a turn's events and what its graph holds.
func TestBuildReasoning(t *testing.T) {
	for _, tc := range []struct {
		name  string
		evs   []*adksession.Event
		subs  []*adksession.Event
		check func(t *testing.T, r api.Reasoning)
	}{
		{
			name: "reasoning split at its headings, under its call",
			evs: []*adksession.Event{rzPrompt(0, "fix it"), rzAnswer(3, "blitz", 40,
				rzThought("**Reading the code**\nThe uploader has no retry.\n**Choosing a fix**\nWrap Do in a loop."),
				&genai.Part{Text: "Done."})},
			check: func(t *testing.T, r api.Reasoning) {
				assert.Equal(t, []string{"turn", "call", "thought", "thought", "text"}, rzKinds(r.Nodes))
				assert.Equal(t, "Reading the code", r.Nodes[2].Title)
				assert.Equal(t, "The uploader has no retry.", r.Nodes[2].Text)
				assert.Equal(t, "Choosing a fix", r.Nodes[3].Title)
				assert.Equal(t, "gemini-3-pro", r.Nodes[1].Model)
				assert.Equal(t, "google", r.Nodes[1].Provider)
				assert.Equal(t, 3*time.Second, r.Nodes[1].Duration)
				assert.Equal(t, int64(40), r.Nodes[1].Usage.Reasoning)
				assert.False(t, r.Nodes[1].Hidden)
				assert.Equal(t, 2, r.Turns[0].Thoughts)
				assert.InDelta(t, 0.01, r.Nodes[0].Usage.CostUSD, 1e-9, "the turn sums its calls")
			},
		},
		{
			name: "paragraphs without headings are its steps",
			evs:  []*adksession.Event{rzPrompt(0, "q"), rzAnswer(1, "blitz", 0, rzThought("First I look. Then more.\n\nThen I decide."))},
			check: func(t *testing.T, r api.Reasoning) {
				require.Equal(t, []string{"turn", "call", "thought", "thought"}, rzKinds(r.Nodes))
				assert.Equal(t, "First I look.", r.Nodes[2].Title)
				assert.Equal(t, "Then I decide.", r.Nodes[3].Title)
			},
		},
		{
			name: "long reasoning is grouped to a readable number of steps",
			evs:  []*adksession.Event{rzPrompt(0, "q"), rzAnswer(1, "blitz", 0, rzThought(strings.Repeat("A step.\n\n", 30)))},
			check: func(t *testing.T, r api.Reasoning) {
				assert.Len(t, r.Nodes, 2+maxThoughtSteps)
			},
		},
		{
			name: "reasoning the provider keeps to itself is marked hidden",
			evs:  []*adksession.Event{rzPrompt(0, "q"), rzAnswer(1, "blitz", 512, &genai.Part{Text: "42"})},
			check: func(t *testing.T, r api.Reasoning) {
				assert.True(t, r.Nodes[1].Hidden)
				assert.Equal(t, 0, r.Turns[0].Thoughts)
			},
		},
		{
			name: "a failed tool, and one still waiting",
			evs: []*adksession.Event{rzPrompt(0, "q"),
				rzAnswer(1, "blitz", 0, rzCall("a", "read_file", map[string]any{"path": "x"}), rzCall("b", "run_shell", map[string]any{"command": "make"})),
				rzResponse(2, "blitz", "a", "read_file", map[string]any{"error": "no such file"})},
			check: func(t *testing.T, r api.Reasoning) {
				assert.Equal(t, api.NodeFailed, r.Nodes[2].Status)
				assert.Equal(t, time.Second, r.Nodes[2].Duration)
				assert.Equal(t, api.NodeRunning, r.Nodes[3].Status)
				assert.Equal(t, api.NodeRunning, r.Nodes[0].Status, "the turn is still going")
			},
		},
		{
			name: "a sub-agent's calls nest under it, its cost in the turn's",
			evs: []*adksession.Event{rzPrompt(0, "review"),
				rzAnswer(1, "blitz", 0, rzCall("s", "invoke_agent", map[string]any{"agent_name": "reviewer", "prompt": "look"})),
				rzResponse(9, "blitz", "s", "invoke_agent", map[string]any{"response": "fine"}),
				rzAnswer(10, "blitz", 0, &genai.Part{Text: "It's fine."})},
			subs: []*adksession.Event{
				rzAnswer(3, "reviewer", 0, rzThought("Checking the diff."), rzCall("r", "git_diff", nil)),
				rzResponse(4, "reviewer", "r", "git_diff", map[string]any{"diff": ""}),
				rzAnswer(5, "reviewer", 0, &genai.Part{Text: "fine"}),
				rzAnswer(20, "reviewer", 0, &genai.Part{Text: "another run, later"})},
			check: func(t *testing.T, r api.Reasoning) {
				assert.Equal(t, []string{"turn", "call", "agent", "call", "thought", "tool", "call", "text", "call", "text"}, rzKinds(r.Nodes))
				agent := r.Nodes[2]
				assert.Equal(t, "reviewer", agent.Title)
				assert.Equal(t, agent.ID, r.Nodes[3].Parent)
				assert.Equal(t, 2, agent.Usage.Calls)
				assert.Equal(t, 4, r.Nodes[0].Usage.Calls, "two of its own, two of the sub-agent's")
				assert.Equal(t, "reviewer", r.Nodes[3].Author)
			},
		},
		{
			name: "a background agent has no nested calls",
			evs: []*adksession.Event{rzPrompt(0, "q"),
				rzAnswer(1, "blitz", 0, rzCall("s", "invoke_agent", map[string]any{"agent_name": "qa", "background": true})),
				rzResponse(2, "blitz", "s", "invoke_agent", map[string]any{"task_id": "task-1"})},
			check: func(t *testing.T, r api.Reasoning) {
				assert.Equal(t, "qa (background)", r.Nodes[2].Title)
				assert.Len(t, r.Nodes, 3)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := buildReasoning(tc.evs, tc.subs, api.ReasoningOptions{Turn: -1}, rzPriced, nil)
			require.NotEmpty(t, r.Nodes)
			tc.check(t, r)
		})
	}
}

// Remembered secrets are masked in the reasoning, its titles and the
// prompt (spec_056 CA-29a).
func TestReasoningMasksSecrets(t *testing.T) {
	const secret = "s3cr3t-reasoning-value-77"
	redact.Remember(secret)
	r := buildReasoning([]*adksession.Event{rzPrompt(0, "use "+secret),
		rzAnswer(1, "blitz", 0, rzThought("**Key "+secret+"**\nIt is "+secret), &genai.Part{Text: "ok " + secret})}, nil, api.ReasoningOptions{Turn: 0}, rzPriced, nil)
	for _, n := range r.Nodes {
		assert.NotContains(t, n.Title+n.Text, secret, n.Kind)
	}
	assert.NotContains(t, r.Turns[0].Prompt, secret)
}

// A turn too big to draw is cut, and says so.
func TestReasoningCut(t *testing.T) {
	evs := []*adksession.Event{rzPrompt(0, "q")}
	for i := range api.MaxReasoningNodes {
		evs = append(evs, rzAnswer(i+1, "blitz", 0, rzCall(fmt.Sprint(i), "read_file", nil)))
	}
	r := buildReasoning(evs, nil, api.ReasoningOptions{Turn: 0}, rzPriced, nil)
	assert.True(t, r.Cut)
	assert.Len(t, r.Nodes, api.MaxReasoningNodes)
	assert.Equal(t, api.MaxReasoningNodes, r.Turns[0].Calls, "the summary counts them all")
}

func rzAnswerRouted(s int, author string, rt runtime.Routing, parts ...*genai.Part) *adksession.Event {
	ev := rzAnswer(s, author, 0, parts...)
	meta := map[string]any{}
	if rt.Tier != "" {
		meta["tier"] = rt.Tier
	}
	if rt.Effort != "" {
		meta["effort"] = rt.Effort
	}
	if rt.Escalated {
		meta["escalated"] = true
	}
	if rt.FallbackFrom != "" {
		meta["fallback_from"] = rt.FallbackFrom
	}
	ev.CustomMetadata[runtime.RoutingKey] = meta
	return ev
}

func rzLookupMap(m map[string]skillMeta) skillLookupFunc {
	return func(_, name string) (int, bool, int, int) {
		if sm, ok := m[name]; ok {
			return sm.skillType, sm.isMeta, sm.refs, sm.scripts
		}
		return 0, false, 0, 0
	}
}

func TestBuildReasoningSkills(t *testing.T) {
	lookup := rzLookupMap(map[string]skillMeta{
		"simple-skill": {skillType: skills.SkillTypeInstructions},
		"go":           {skillType: skills.SkillTypeReferences, refs: 3},
		"tdd":          {skillType: skills.SkillTypeScripts, refs: 1, scripts: 2},
		"meta-pack":    {skillType: skills.SkillTypeScripts, isMeta: true, refs: 2, scripts: 1},
	})

	t.Run("activate_skill derives type from response first, then falls back to lookup", func(t *testing.T) {
		evs := []*adksession.Event{
			rzPrompt(0, "check code"),
			rzAnswer(1, "blitz", 0,
				rzCall("a1", "activate_skill", map[string]any{"skill_name": "simple-skill"}),
				rzCall("a2", "activate_skill", map[string]any{"skill_name": "go"}),
				rzCall("a3", "activate_skill", map[string]any{"skill_name": "meta-pack"}),
				rzCall("a4", "activate_skill", map[string]any{"skill_name": "tdd"}),
			),
			// simple-skill: historical response has 2 refs even though lookup says Type 1 -> response wins.
			rzResponse(2, "blitz", "a1", "activate_skill", map[string]any{
				"skill_name":   "simple-skill",
				"instructions": "follow rules",
				"references":   []any{"references/a.md", "references/b.md"},
			}),
			// go: empty response payload -> falls back to lookup (Type 2, 3 refs).
			rzResponse(3, "blitz", "a2", "activate_skill", map[string]any{}),
			// meta-pack: members carry refs and scripts -> Type 3, SkillMeta true.
			rzResponse(4, "blitz", "a3", "activate_skill", map[string]any{
				"skill_name":   "meta-pack",
				"instructions": "combo",
				"members": []any{
					map[string]any{"skill_name": "m1", "references": []any{"references/one.md"}},
					map[string]any{"skill_name": "m2", "scripts": []any{map[string]any{"name": "audit"}}},
				},
			}),
			// a4 left running -> uses lookup while running.
		}
		r := buildReasoning(evs, nil, api.ReasoningOptions{Turn: 0}, rzPriced, lookup)
		require.Equal(t, []string{"turn", "call", "skill", "skill", "skill", "skill"}, rzKinds(r.Nodes))

		nSimple := r.Nodes[2]
		assert.Equal(t, api.SkillActionActivate, nSimple.SkillAction)
		assert.Equal(t, skills.SkillTypeReferences, nSimple.SkillType, "response overrides lookup")
		assert.Equal(t, skills.SkillTypeInstructions, nSimple.SkillAppliedType)
		assert.Equal(t, 2, nSimple.RefsAvailable)

		nGo := r.Nodes[3]
		assert.Equal(t, skills.SkillTypeReferences, nGo.SkillType, "fallback to lookup")
		assert.Equal(t, 3, nGo.RefsAvailable)

		nMeta := r.Nodes[4]
		assert.True(t, nMeta.SkillMeta)
		assert.Equal(t, skills.SkillTypeScripts, nMeta.SkillType)
		assert.Equal(t, 1, nMeta.RefsAvailable)
		assert.Equal(t, 1, nMeta.ScriptsAvailable)

		nRunning := r.Nodes[5]
		assert.Equal(t, api.NodeRunning, nRunning.Status)
		assert.Equal(t, skills.SkillTypeScripts, nRunning.SkillType)
		assert.Equal(t, 2, nRunning.ScriptsAvailable)

		assert.Equal(t, 4, r.Turns[0].Skills)
		assert.Equal(t, []string{"simple-skill", "go", "meta-pack", "tdd"}, r.Turns[0].SkillNames)
	})

	t.Run("read_skill_file and run_skill_script upgrade activation node and roll up downstream outcomes", func(t *testing.T) {
		evs := []*adksession.Event{
			rzPrompt(0, "audit go package"),
			rzAnswer(1, "blitz", 0, rzCall("c1", "activate_skill", map[string]any{"skill_name": "tdd"})),
			rzResponse(2, "blitz", "c1", "activate_skill", map[string]any{
				"skill_name":   "tdd",
				"instructions": "test first",
				"references":   []any{"references/guide.md", "references/tables.md"},
				"scripts":      []any{map[string]any{"name": "audit"}},
			}),
			rzAnswer(3, "blitz", 0, rzCall("c2", "read_skill_file", map[string]any{"skill_name": "tdd", "path": "references/guide.md"})),
			rzResponse(4, "blitz", "c2", "read_skill_file", map[string]any{"content": "guide text"}),
			rzAnswer(5, "blitz", 0, rzCall("c3", "run_skill_script", map[string]any{"skill": "tdd", "script": "audit"})),
			rzResponse(6, "blitz", "c3", "run_skill_script", map[string]any{"exit_code": float64(1), "stderr": "lint failed"}),
			rzAnswer(7, "blitz", 0, rzCall("c4", "run_skill_script", map[string]any{"skill": "tdd", "script": "audit"})),
			rzResponse(8, "blitz", "c4", "run_skill_script", map[string]any{"exit_code": float64(0), "stdout": "ok"}),
			rzAnswer(9, "blitz", 0, &genai.Part{Text: "All clean."}),
		}
		r := buildReasoning(evs, nil, api.ReasoningOptions{Turn: 0}, rzPriced, nil)
		require.Equal(t, []string{"turn", "call", "skill", "call", "skill", "call", "skill", "call", "skill", "call", "text"}, rzKinds(r.Nodes))

		act := r.Nodes[2]
		assert.Equal(t, skills.SkillTypeScripts, act.SkillType)
		assert.Equal(t, skills.SkillTypeScripts, act.SkillAppliedType, "upgraded to 3 by script run")
		assert.Equal(t, 2, act.RefsAvailable)
		assert.Equal(t, 1, act.RefsRead)
		assert.Equal(t, 1, act.ScriptsAvailable)
		assert.Equal(t, 2, act.ScriptsRun, "both failed-exit and ok script runs counted")

		ref := r.Nodes[4]
		assert.Equal(t, api.SkillActionReference, ref.SkillAction)
		assert.Equal(t, "tdd · references/guide.md", ref.Title)
		assert.Equal(t, skills.SkillTypeScripts, ref.SkillType)
		assert.Equal(t, skills.SkillTypeReferences, ref.SkillAppliedType)

		failScript := r.Nodes[6]
		assert.Equal(t, api.SkillActionScript, failScript.SkillAction)
		assert.Equal(t, "tdd · audit", failScript.Title)
		assert.Equal(t, api.NodeFailed, failScript.Status)
		assert.Equal(t, 1, failScript.ScriptsRun)

		okScript := r.Nodes[8]
		assert.Equal(t, api.NodeOK, okScript.Status)

		require.Len(t, r.Skills, 1)
		sum := r.Skills[0]
		assert.Equal(t, "tdd", sum.Name)
		assert.Equal(t, 3, sum.SkillType)
		assert.Equal(t, 3, sum.AppliedType)
		assert.Equal(t, 1, sum.Activations)
		assert.Equal(t, 2, sum.RefsAvailable)
		assert.Equal(t, 1, sum.RefsRead, "not double-counted from activation node")
		assert.Equal(t, 1, sum.ScriptsAvailable)
		assert.Equal(t, 2, sum.ScriptsRun, "not double-counted from activation node")
		assert.Equal(t, 1, sum.Failures)
		assert.Equal(t, []string{"blitz"}, sum.Agents)
		assert.Equal(t, []int{0}, sum.Turns)
		assert.Equal(t, 4, sum.CallsAfter, "calls after activation call")
		assert.Equal(t, 1, sum.FailuresAfter, "failed script in downstream call")
		assert.InDelta(t, 0.04, sum.CostAfterUSD, 1e-9)
	})

	t.Run("failed activate, failed ref, blocked script, and timed-out script", func(t *testing.T) {
		evs := []*adksession.Event{
			rzPrompt(0, "try skills"),
			rzAnswer(1, "blitz", 0,
				rzCall("f1", "activate_skill", map[string]any{"skill_name": "missing"}),
				rzCall("f2", "read_skill_file", map[string]any{"skill_name": "go", "path": "references/missing.md"}),
				rzCall("f3", "run_skill_script", map[string]any{"skill": "tdd", "script": "blocked"}),
				rzCall("f4", "run_skill_script", map[string]any{"skill": "tdd", "script": "slow"}),
			),
			rzResponse(2, "blitz", "f1", "activate_skill", map[string]any{"error": "skill not found"}),
			rzResponse(3, "blitz", "f2", "read_skill_file", map[string]any{"error": "not found"}),
			rzResponse(4, "blitz", "f3", "run_skill_script", map[string]any{"error": "blocked by policy", "exit_code": 0}),
			rzResponse(5, "blitz", "f4", "run_skill_script", map[string]any{"error": "timed out", "timed_out": true}),
			rzAnswer(6, "blitz", 0, &genai.Part{Text: "done"}),
		}
		r := buildReasoning(evs, nil, api.ReasoningOptions{Turn: 0}, rzPriced, lookup)
		assert.Equal(t, api.NodeFailed, r.Nodes[2].Status)
		assert.Equal(t, 0, r.Nodes[2].SkillAppliedType)
		assert.Equal(t, api.NodeFailed, r.Nodes[3].Status)
		assert.Equal(t, 0, r.Nodes[3].RefsRead)
		assert.Equal(t, api.NodeFailed, r.Nodes[4].Status)
		assert.Equal(t, 0, r.Nodes[4].ScriptsRun, "blocked before running")
		assert.Equal(t, api.NodeFailed, r.Nodes[5].Status)
		assert.Equal(t, 1, r.Nodes[5].ScriptsRun, "timed-out script did execute")
		assert.Equal(t, 3, r.Nodes[5].SkillAppliedType)

		byName := map[string]api.ReasoningSkillSummary{}
		for _, s := range r.Skills {
			byName[s.Name] = s
		}
		assert.Equal(t, 0, byName["missing"].Activations)
		assert.Equal(t, 1, byName["missing"].Failures)
		assert.Equal(t, 0, byName["missing"].CallsAfter, "unapplied skill has no CallsAfter")
		assert.Equal(t, 0, byName["go"].RefsRead)
		assert.Equal(t, 1, byName["go"].Failures)
		assert.Equal(t, 1, byName["tdd"].ScriptsRun)
		assert.Equal(t, 2, byName["tdd"].Failures)
		assert.Equal(t, 1, byName["tdd"].CallsAfter)
	})

	t.Run("prompt mentions and slash commands emit NodeSkill under NodeTurn", func(t *testing.T) {
		mentionPrompt := "Check this \\go please\n\n---\nThe user asked for the skill \"go\" (\\go). Use it for this request. Its instructions:\n\nBe clean."
		cmdPrompt := "Use the skill \"tdd\" for this request: fix bug\n\nThe skill's instructions:\n\nWrite tests."
		evs := []*adksession.Event{
			rzPrompt(0, mentionPrompt),
			rzAnswer(1, "blitz", 0, rzCall("r1", "read_skill_file", map[string]any{"skill_name": "go", "path": "references/testing.md"})),
			rzResponse(2, "blitz", "r1", "read_skill_file", map[string]any{"content": "table tests"}),
			rzAnswer(3, "blitz", 0, &genai.Part{Text: "done"}),
			rzPrompt(10, cmdPrompt),
			rzAnswer(11, "blitz", 0, &genai.Part{Text: "tested"}),
			rzPrompt(20, `Try \simple-skill and \unknown-word`),
			rzAnswer(21, "blitz", 0, &genai.Part{Text: "ok"}),
		}
		r := buildReasoning(evs, nil, api.ReasoningOptions{Global: true}, rzPriced, lookup)
		require.Len(t, r.Turns, 3)
		assert.Equal(t, []string{"go"}, r.Turns[0].SkillNames)
		assert.Equal(t, []string{"tdd"}, r.Turns[1].SkillNames)
		assert.Equal(t, []string{"simple-skill"}, r.Turns[2].SkillNames)

		// Turn 0: NodeSkill (mention) directly under NodeTurn, upgraded to depth 2 by read_skill_file.
		assert.Equal(t, api.NodeTurn, r.Nodes[0].Kind)
		assert.Equal(t, api.NodeSkill, r.Nodes[1].Kind)
		assert.Equal(t, r.Nodes[0].ID, r.Nodes[1].Parent)
		assert.Equal(t, api.SkillActionMention, r.Nodes[1].SkillAction)
		assert.Equal(t, "go", r.Nodes[1].SkillName)
		assert.Equal(t, 2, r.Nodes[1].SkillAppliedType, "upgraded by read_skill_file")
		assert.Equal(t, 1, r.Nodes[1].RefsRead)

		byName := map[string]api.ReasoningSkillSummary{}
		for _, s := range r.Skills {
			byName[s.Name] = s
		}
		assert.Equal(t, 1, byName["go"].Mentions)
		assert.Equal(t, 1, byName["go"].RefsRead)
		assert.Equal(t, 2, byName["go"].CallsAfter, "both calls in turn 0 follow turn-start mention")
		assert.Equal(t, 1, byName["tdd"].Commands)
		assert.Equal(t, 1, byName["tdd"].CallsAfter)
		assert.Equal(t, 1, byName["simple-skill"].Mentions)
		assert.NotContains(t, byName, "unknown-word")
	})

	t.Run("cross-turn skill attribution in single-turn view and sub-agent scoping", func(t *testing.T) {
		evs := []*adksession.Event{
			rzPrompt(0, "turn 0"),
			rzAnswer(1, "blitz", 0, rzCall("a1", "activate_skill", map[string]any{"skill_name": "tdd"})),
			rzResponse(2, "blitz", "a1", "activate_skill", map[string]any{
				"skill_name":   "tdd",
				"instructions": "test first",
				"references":   []any{"references/a.md", "references/b.md"},
				"scripts":      []any{map[string]any{"name": "audit"}},
			}),
			rzAnswer(3, "blitz", 0, &genai.Part{Text: "ready"}),
			rzPrompt(10, "turn 1"),
			rzAnswer(11, "blitz", 0,
				rzCall("r1", "read_skill_file", map[string]any{"skill_name": "tdd", "path": "references/a.md"}),
				rzCall("ag1", "invoke_agent", map[string]any{"agent_name": "coder", "prompt": "edit"}),
			),
			rzResponse(12, "blitz", "r1", "read_skill_file", map[string]any{"content": "ref"}),
			rzResponse(18, "blitz", "ag1", "invoke_agent", map[string]any{"response": "edited"}),
			rzAnswer(19, "blitz", 0, &genai.Part{Text: "done"}),
		}
		subs := []*adksession.Event{
			rzAnswer(13, "coder", 0, rzCall("sa1", "activate_skill", map[string]any{"skill_name": "go"})),
			rzResponse(14, "coder", "sa1", "activate_skill", map[string]any{"skill_name": "go", "instructions": "go rules", "references": []any{"references/r.md"}}),
			rzAnswer(15, "coder", 0, rzCall("st1", "run_shell_command", map[string]any{"command": "test"})),
			rzResponse(16, "coder", "st1", "run_shell_command", map[string]any{"error": "fail"}),
			rzAnswer(17, "coder", 0, &genai.Part{Text: "fixed"}),
		}
		// Single-turn view of Turn 1 with nil lookup still inherits tdd's Type 3 & counts from Turn 0!
		r := buildReasoning(evs, subs, api.ReasoningOptions{Turn: 1}, rzPriced, nil)
		assert.Equal(t, 1, r.Turn)
		byName := map[string]api.ReasoningSkillSummary{}
		for _, s := range r.Skills {
			byName[s.Name] = s
		}
		assert.Equal(t, 3, byName["tdd"].SkillType, "inherited from turn 0 response")
		assert.Equal(t, 2, byName["tdd"].RefsAvailable)
		assert.Equal(t, 1, byName["tdd"].ScriptsAvailable)
		assert.Equal(t, 2, byName["tdd"].AppliedType)
		assert.Equal(t, 1, byName["tdd"].CallsAfter, "only root call at t=19 after turn 1 call 1")

		// Sub-agent's skill is scoped to coder's agent node (doesn't count root call at t=19).
		assert.Equal(t, []string{"coder"}, byName["go"].Agents)
		assert.Equal(t, 2, byName["go"].CallsAfter, "coder calls at t=15 and t=17")
		assert.Equal(t, 1, byName["go"].FailuresAfter, "coder failed tool at t=16")
		assert.InDelta(t, 0.02, byName["go"].CostAfterUSD, 1e-9)
	})
}

func TestBuildReasoningRouting(t *testing.T) {
	evs := []*adksession.Event{
		rzPrompt(0, "solve complex bug"),
		rzAnswerRouted(1, "blitz", runtime.Routing{Tier: tiers.Mid, Effort: "medium"},
			rzCall("ag1", "invoke_agent", map[string]any{"agent_name": "coder", "tier": tiers.Mid})),
		rzResponse(8, "blitz", "ag1", "invoke_agent", map[string]any{"response": "done"}),
		rzAnswerRouted(9, "blitz", runtime.Routing{Tier: tiers.Lightweight, FallbackFrom: "primary-model"},
			&genai.Part{Text: "Summarized."}),
	}
	subs := []*adksession.Event{
		rzAnswerRouted(3, "coder", runtime.Routing{Tier: tiers.Mid, Effort: "low"},
			rzCall("t1", "run_shell_command", map[string]any{"command": "test"})),
		rzResponse(4, "coder", "t1", "run_shell_command", map[string]any{"error": "boom"}),
		rzAnswerRouted(6, "coder", runtime.Routing{Tier: tiers.Frontier, Effort: "high", Escalated: true, FallbackFrom: "mid-model"},
			&genai.Part{Text: "Fixed after escalation."}),
	}

	r := buildReasoning(evs, subs, api.ReasoningOptions{Turn: 0}, rzPriced, nil)
	require.Len(t, r.Turns, 1)
	assert.Equal(t, []string{tiers.Lightweight, tiers.Mid, tiers.Frontier}, r.Turns[0].Tiers)

	// Root Call 1 (mid, medium)
	assert.Equal(t, tiers.Mid, r.Nodes[1].Tier)
	assert.Equal(t, "medium", r.Nodes[1].Effort)
	assert.False(t, r.Nodes[1].Escalated)

	// NodeAgent captured args["tier"] and inherited Escalated from child call.
	agentNode := r.Nodes[2]
	assert.Equal(t, api.NodeAgent, agentNode.Kind)
	assert.Equal(t, tiers.Mid, agentNode.Tier)
	assert.True(t, agentNode.Escalated)
	assert.Equal(t, "escalated to frontier", agentNode.RoutingNote)

	// Escalated child call has both escalated and fallback note.
	escCall := r.Nodes[5]
	assert.Equal(t, api.NodeCall, escCall.Kind)
	assert.Equal(t, tiers.Frontier, escCall.Tier)
	assert.True(t, escCall.Escalated)
	assert.Equal(t, "escalated to frontier; fallback from mid-model", escCall.RoutingNote)

	// Routing summary: 3 tiers in canonical order, 1 escalation (not double-counted by NodeAgent), 2 fallbacks, 3 dynamic effort calls.
	assert.Equal(t, 1, r.Routing.Escalations)
	assert.Equal(t, 2, r.Routing.Fallbacks)
	assert.Equal(t, 3, r.Routing.DynamicEffortCalls)
	require.Len(t, r.Routing.ByTier, 3)
	assert.Equal(t, tiers.Lightweight, r.Routing.ByTier[0].Tier)
	assert.Equal(t, 1, r.Routing.ByTier[0].Usage.Calls)
	assert.True(t, r.Routing.ByTier[0].Usage.Priced)
	assert.Equal(t, tiers.Mid, r.Routing.ByTier[1].Tier)
	assert.Equal(t, 2, r.Routing.ByTier[1].Usage.Calls)
	assert.Equal(t, tiers.Frontier, r.Routing.ByTier[2].Tier)
	assert.Equal(t, 1, r.Routing.ByTier[2].Usage.Calls)
}

func TestBuildReasoningGlobalCutAndEmpty(t *testing.T) {
	empty := buildReasoning(nil, nil, api.ReasoningOptions{Global: true}, rzPriced, nil)
	assert.True(t, empty.Global)
	assert.Equal(t, -1, empty.Turn)
	assert.Empty(t, empty.Nodes)

	// Global graph uses MaxReasoningGlobalNodes (4000) instead of MaxReasoningNodes (1500).
	var evs []*adksession.Event
	tSec := 0
	for turn := range 2 {
		evs = append(evs, rzPrompt(tSec, fmt.Sprintf("turn %d", turn)))
		tSec++
		for i := range 1100 {
			evs = append(evs, rzAnswer(tSec, "blitz", 0, rzCall(fmt.Sprintf("%d-%d", turn, i), "read_file", nil)))
			tSec++
		}
	}
	r := buildReasoning(evs, nil, api.ReasoningOptions{Global: true}, rzPriced, nil)
	assert.True(t, r.Global)
	assert.Equal(t, -1, r.Turn)
	assert.True(t, r.Cut)
	assert.Len(t, r.Nodes, api.MaxReasoningGlobalNodes)
	assert.Equal(t, 0, r.Nodes[0].TurnIndex)
	assert.Equal(t, 1, r.Nodes[len(r.Nodes)-1].TurnIndex)
}

func TestWorkspaceReasoningSkillsAndLookup(t *testing.T) {
	w, _ := openTestWith(t, nil,
		toolCall("activate_skill", map[string]any{"skill_name": "combo-pack"}),
		toolCall("read_skill_file", map[string]any{"skill_name": "ref-only", "path": "references/guide.md"}),
		text("All done."),
	)
	save := func(spec api.SkillSpec) {
		_, probs, err := w.SaveSkill(spec, "", "")
		require.NoError(t, err)
		require.Empty(t, probs)
	}
	save(api.SkillSpec{Name: "ref-only", Description: "Ref skill", Instructions: "Read guide."})
	_, err := w.WriteSkillFile("ref-only", "references/guide.md", []byte("Follow guide."))
	require.NoError(t, err)
	save(api.SkillSpec{Name: "script-only", Description: "Script skill", Instructions: "Run check."})
	_, err = w.WriteSkillFile("script-only", "scripts/check.py", []byte("print('ok')\n"))
	require.NoError(t, err)
	save(api.SkillSpec{Name: "combo-pack", Description: "Meta", Members: []string{"ref-only", "script-only"}, Instructions: "Combine."})

	st, isMeta, refs, scriptsCount := w.lookupSkill("blitz", "combo-pack")
	assert.Equal(t, skills.SkillTypeScripts, st)
	assert.True(t, isMeta)
	assert.Equal(t, 1, refs)
	assert.Equal(t, 1, scriptsCount)

	st, isMeta, refs, scriptsCount = w.lookupSkill("blitz", "nonexistent")
	assert.Equal(t, 0, st)
	assert.False(t, isMeta)
	assert.Equal(t, 0, refs)
	assert.Equal(t, 0, scriptsCount)

	s := newSession(t, w)
	_, err = w.Run(context.Background(), s.ID, api.Turn{Text: "Run check"}, func(api.Event) {})
	require.NoError(t, err)

	r, err := w.Reasoning(s.ID, api.ReasoningOptions{Turn: 0})
	require.NoError(t, err)
	require.Len(t, r.Turns, 1)
	assert.Equal(t, 2, r.Turns[0].Skills)
	assert.Equal(t, []string{"combo-pack", "ref-only"}, r.Turns[0].SkillNames)
	require.Len(t, r.Skills, 2)
	assert.Equal(t, "combo-pack", r.Skills[0].Name)
	assert.True(t, r.Skills[0].Meta)
	assert.Equal(t, 3, r.Skills[0].SkillType)
	assert.Equal(t, 1, r.Skills[0].RefsAvailable)
	assert.Equal(t, 1, r.Skills[0].ScriptsAvailable)
	assert.Equal(t, "ref-only", r.Skills[1].Name)
	assert.Equal(t, 2, r.Skills[1].SkillType)
	assert.Equal(t, 2, r.Skills[1].AppliedType)
	assert.Equal(t, 1, r.Skills[1].RefsRead)
}

func TestReasoningRollupHelpers(t *testing.T) {
	assert.Equal(t, 0, sliceLen(nil))
	assert.Equal(t, 0, sliceLen(42))
	assert.Equal(t, 2, sliceLen([]string{"a", "b"}))
	assert.Nil(t, sliceMaps("not-a-slice"))
	assert.Len(t, sliceMaps([]map[string]any{{"a": 1}}), 1)

	v, ok := intFromAny(int32(7))
	assert.True(t, ok)
	assert.Equal(t, 7, v)
	v, ok = intFromAny(int64(9))
	assert.True(t, ok)
	assert.Equal(t, 9, v)
	v, ok = intFromAny(json.Number("12"))
	assert.True(t, ok)
	assert.Equal(t, 12, v)
	_, ok = intFromAny("nope")
	assert.False(t, ok)

	ts := []string{"custom", tiers.Frontier, tiers.Lightweight, "alpha", tiers.Mid}
	sortTiers(ts)
	assert.Equal(t, []string{tiers.Lightweight, tiers.Mid, tiers.Frontier, "alpha", "custom"}, ts)

	// Prior sub-agent activation + failed prior activation + cross-agent ref read + empty response fallback.
	evs := []*adksession.Event{
		rzPrompt(0, `Use the skill "deleted-skill" for this request: start`),
		rzAnswer(1, "blitz", 0,
			rzCall("pfail", "activate_skill", map[string]any{"skill_name": "broken"}),
			rzCall("pag", "invoke_agent", map[string]any{"agent_name": "coder"}),
		),
		rzResponse(2, "blitz", "pfail", "activate_skill", map[string]any{"error": "missing"}),
		rzResponse(6, "blitz", "pag", "invoke_agent", map[string]any{"response": "ok"}),
		rzPrompt(10, "next turn"),
		rzAnswer(11, "blitz", 0,
			rzCall("c1", "activate_skill", map[string]any{}),
			rzCall("c2", "activate_skill", map[string]any{"skill_name": "ghost"}),
			rzCall("c3", "read_skill_file", map[string]any{"skill_name": "sub-skill", "path": "references/r.md"}),
		),
		rzResponse(12, "blitz", "c1", "activate_skill", map[string]any{"skill_name": "recovered", "instructions": "hi"}),
		rzResponse(13, "blitz", "c2", "activate_skill", map[string]any{}),
		rzResponse(14, "blitz", "c3", "read_skill_file", map[string]any{"content": "ok"}),
	}
	subs := []*adksession.Event{
		rzAnswer(3, "coder", 0, rzCall("sa", "activate_skill", map[string]any{"skill_name": "sub-skill"})),
		rzResponse(4, "coder", "sa", "activate_skill", map[string]any{
			"skill_name":   "sub-skill",
			"instructions": "sub",
			"references":   []any{"references/r.md"},
			"scripts":      []any{map[string]any{"name": "run"}},
		}),
	}
	r := buildReasoning(evs, subs, api.ReasoningOptions{Turn: 1}, rzPriced, nil)
	byName := map[string]api.ReasoningSkillSummary{}
	for _, s := range r.Skills {
		byName[s.Name] = s
	}
	assert.Equal(t, 1, byName["recovered"].SkillType)
	assert.Equal(t, 1, byName["ghost"].SkillType)
	assert.Equal(t, 3, byName["sub-skill"].SkillType, "inherited from prior turn sub-agent via cross-agent latestKnownMeta")
	assert.Equal(t, 1, byName["sub-skill"].ScriptsAvailable)

	// Global mode also covers deleted-skill command defaulting to Type 1 when lookup is nil.
	g := buildReasoning(evs, subs, api.ReasoningOptions{Global: true}, rzPriced, nil)
	assert.Equal(t, 1, g.Skills[0].SkillType)
	assert.Equal(t, "deleted-skill", g.Skills[0].Name)
}

func TestThoughtSteps(t *testing.T) {
	for _, tc := range []struct {
		in     string
		titles []string
	}{
		{"", nil},
		{"  \n ", nil},
		{"One line only", []string{"One line only"}},
		{"**Only a heading**", []string{"Only a heading"}},
		{"Intro.\n**Heading**\nBody", []string{"Intro.", "Heading"}},
		{"**not** a heading line", []string{"not** a heading line"}},
		{strings.Repeat("x", 200), []string{strings.Repeat("x", 79) + "…"}},
	} {
		t.Run(tc.in, func(t *testing.T) {
			var got []string
			for _, s := range thoughtSteps(tc.in) {
				got = append(got, s.title)
			}
			assert.Equal(t, tc.titles, got)
		})
	}
}
