// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/session"
)

// stubSession is a session with only an ID.
type stubSession struct {
	session.Session
	id string
}

func (s stubSession) ID() string { return s.id }

type sessionIC struct {
	*mockIC
	sess session.Session
}

func (s sessionIC) Session() session.Session { return s.sess }

// planContext is a tool context in session s with the plan state g.
func planContext(ctx context.Context, g *PlanGate) agent.Context {
	ic := sessionIC{mockIC: &mockIC{ctx: WithPlanGate(ctx, g)}, sess: stubSession{id: "s/1"}}
	return agent.NewToolContext(ic, "call", &session.EventActions{}, nil)
}

func TestTodoTool(t *testing.T) {
	td := toolOf(t)(NewTodoTool())
	out := runTool(t, td, map[string]any{"items": []any{
		map[string]any{"content": "read the code", "status": "completed"},
		map[string]any{"content": "write the fix", "status": "in-progress"},
		map[string]any{"content": " add a test ", "status": ""},
	}})
	items := TodoItems(out)
	require.Len(t, items, 3, "items %+v", items)
	require.Equal(t, TaskDone, items[0].Status, "items %+v", items)
	require.Equal(t, TaskInProgress, items[1].Status, "items %+v", items)
	require.Equal(t, TaskPending, items[2].Status, "items %+v", items)
	require.Equal(t, "add a test", items[2].Content, "items %+v", items)
	assert.Equal(t, "1/3", fmt.Sprint(out["done"], "/", out["total"]), "counts %v", out)
	assert.Nil(t, out["note"], "counts %v", out)
	two := runTool(t, td, map[string]any{"items": []any{
		map[string]any{"content": "a", "status": "in_progress"}, map[string]any{"content": "b", "status": "in_progress"},
	}})
	assert.NotNil(t, two["note"], "two items in progress without a note")
	for _, bad := range []map[string]any{
		{"items": []any{map[string]any{"content": "", "status": "done"}}},
		{"items": []any{map[string]any{"content": "x", "status": "someday"}}},
	} {
		assert.NotEqual(t, "", errOf(runTool(t, td, bad)), "accepted %v", bad)
	}
	assert.Nil(t, TodoItems(map[string]any{"answer": "x"}), "items read from another tool's result")
}

func TestExitPlanMode(t *testing.T) {
	ws, dir := newTestWorkspace(t)
	hooks := NewHooks(Policy{})
	var asked string
	answer := ""
	hooks.SetUserPrompter(func(_ context.Context, q string, options []string) (string, error) {
		asked = q
		if answer == "" {
			return options[0], nil
		}
		if answer == "edits" {
			return options[1], nil
		}
		if answer == "keep" {
			return options[2], nil
		}
		return answer, nil
	})
	exit := toolOf(t)(NewExitPlanModeTool(ws, hooks))
	plan := map[string]any{"plan": "1. Add the flag\n2. Test it"}

	// Not planning: refused.
	out, _ := exit.Run(planContext(context.Background(), NewPlanGate(false)), plan)
	require.NotEqual(t, "", errOf(out), "outside plan mode: %v", out)

	// Approved: saved, and the gate says how to carry it out.
	g := NewPlanGate(true)
	out, _ = exit.Run(planContext(context.Background(), g), plan)
	require.Equal(t, true, out["approved"], "approve: %v (asked %q)", out, asked)
	require.Equal(t, ".blitz/plans/s_1-1.md", out["plan_file"], "approve: %v (asked %q)", out, asked)
	require.Contains(t, asked, "2. Test it", "approve: %v (asked %q)", out, asked)
	b, _ := os.ReadFile(filepath.Join(dir, ".blitz", "plans", "s_1-1.md"))
	assert.Contains(t, string(b), "1. Add the flag", "saved plan %q", b)
	assert.False(t, g.Planning(), "still planning after approval")
	_, path, mode, ok := g.Take()
	assert.True(t, ok, "take: %v %v %v", path, mode, ok)
	assert.Equal(t, api.ModeDefault, mode, "take: %v %v %v", path, mode, ok)
	assert.Equal(t, ".blitz/plans/s_1-1.md", path, "take: %v %v %v", path, mode, ok)
	_, _, _, ok = g.Take()
	assert.False(t, ok, "an approval was taken twice")

	answer = "edits"
	g = NewPlanGate(true)
	exit.Run(planContext(context.Background(), g), plan)
	_, path, mode, _ = g.Take()
	assert.Equal(t, api.ModeAcceptEdits, mode, "accept-edits: %v %v", mode, path)
	assert.Equal(t, ".blitz/plans/s_1-2.md", path, "accept-edits: %v %v", mode, path)

	answer = "keep"
	g = NewPlanGate(true)
	out, _ = exit.Run(planContext(context.Background(), g), plan)
	assert.Equal(t, false, out["approved"], "keep planning: %v", out)
	assert.True(t, g.Planning(), "keep planning: %v", out)

	answer = "skip step 2"
	out, _ = exit.Run(planContext(context.Background(), g), plan)
	assert.Equal(t, "skip step 2", out["feedback"], "feedback: %v", out)
	assert.True(t, g.Planning(), "feedback: %v", out)

	// Nobody to review: the agent answers with the plan.
	quiet := toolOf(t)(NewExitPlanModeTool(ws, NewHooks(Policy{})))
	out, _ = quiet.Run(planContext(context.Background(), NewPlanGate(true)), plan)
	assert.Equal(t, false, out["approved"], "no reviewer: %v", out)
	assert.Contains(t, out["message"].(string), "No one can review", "no reviewer: %v", out)
}

func TestEnterPlanMode(t *testing.T) {
	hooks := NewHooks(Policy{})
	enter := toolOf(t)(NewEnterPlanModeTool(hooks))
	g := NewPlanGate(false)
	out, _ := enter.Run(planContext(context.Background(), g), map[string]any{})
	require.NotEqual(t, "", errOf(out), "without a reviewer: %v", out)
	require.False(t, g.Planning(), "without a reviewer: %v", out)
	hooks.SetUserPrompter(func(context.Context, string, []string) (string, error) { return "", nil })
	out, _ = enter.Run(planContext(context.Background(), g), map[string]any{"reason": "risky"})
	require.Equal(t, "", errOf(out), "enter: %v", out)
	require.True(t, g.Planning(), "enter: %v", out)
}

// Proves REV-02: exit_plan_mode accepts structured inline comments alongside
// keep/revise actions and withholds CarryOutPrompt approval until revised and
// approved cleanly.
func TestExitPlanModeStructuredComments(t *testing.T) {
	ws, _ := newTestWorkspace(t)
	hooks := NewHooks(Policy{})
	var reply string
	hooks.SetUserPrompter(func(_ context.Context, _ string, _ []string) (string, error) {
		return reply, nil
	})
	exit := toolOf(t)(NewExitPlanModeTool(ws, hooks))
	plan := map[string]any{"plan": "1. Add RPCs\n2. Wire UI\n3. Run tests"}

	// Nil gate returns nil comments.
	var nilGate *PlanGate
	assert.Nil(t, nilGate.Comments())

	// ParsePlanReviewAnswer rejects plain text, invalid JSON, and empty objects.
	for _, raw := range []string{"plain text", "{bad json", `{"action":"  ","comments":[{"comment":"  "}]}`} {
		_, ok := ParsePlanReviewAnswer(raw)
		assert.False(t, ok, "raw=%q", raw)
	}

	// Revise with structured inline comments stays in plan mode before CarryOutPrompt (REV-02).
	g := NewPlanGate(true)
	reply = EncodePlanReviewAnswer(PlanReviewResponse{
		Action:   "revise",
		Feedback: "Tighten step 2",
		Comments: []PlanInlineComment{
			{StartLine: 2, EndLine: 1, Snippet: "2. Wire UI\n", Comment: "Include SpecsPane too"},
			{StartLine: -1, EndLine: 5, Comment: "General note"},
			{StartLine: 3, Comment: "   "}, // dropped
		},
	})
	out, _ := exit.Run(planContext(context.Background(), g), plan)
	assert.Equal(t, false, out["approved"])
	assert.Equal(t, "revise", out["action"])
	assert.True(t, g.Planning())
	_, _, _, ok := g.Take()
	assert.False(t, ok, "must not approve for CarryOutPrompt while revisions are requested")

	rawComments, castOK := out["comments"].([]any)
	require.True(t, castOK)
	require.Len(t, rawComments, 2)
	comments := g.Comments()
	require.Len(t, comments, 2)
	assert.Equal(t, 2, comments[0].StartLine)
	assert.Equal(t, 2, comments[0].EndLine)
	assert.Equal(t, "2. Wire UI", comments[0].Snippet)
	assert.Equal(t, "Include SpecsPane too", comments[0].Comment)
	assert.Equal(t, 0, comments[1].StartLine)
	assert.Equal(t, 0, comments[1].EndLine)
	assert.Contains(t, out["feedback"], "Tighten step 2")
	assert.Contains(t, out["feedback"], "Line 2:")
	assert.Contains(t, out["feedback"], "Include SpecsPane too")

	// Keep with inline comments stays in plan mode and surfaces comments (REV-02).
	reply = EncodePlanReviewAnswer(PlanReviewResponse{
		Action: "keep",
		Comments: []PlanInlineComment{
			{StartLine: 1, EndLine: 2, Comment: "Split RPCs from UI"},
		},
	})
	out, _ = exit.Run(planContext(context.Background(), g), plan)
	assert.Equal(t, false, out["approved"])
	assert.Equal(t, "keep", out["action"])
	assert.True(t, g.Planning())
	assert.Contains(t, out["feedback"], "Lines 1-2:")
	assert.Len(t, g.Comments(), 1)

	// Execute with unresolved inline comments coerces to revise so comments aren't lost (REV-02).
	for _, action := range []string{"execute", "execute_edits"} {
		reply = EncodePlanReviewAnswer(PlanReviewResponse{
			Action: action,
			Comments: []PlanInlineComment{
				{StartLine: 3, Comment: "Add race flag"},
			},
		})
		out, _ = exit.Run(planContext(context.Background(), g), plan)
		assert.Equal(t, false, out["approved"], "action=%s", action)
		assert.Equal(t, "revise", out["action"], "action=%s", action)
		assert.True(t, g.Planning())
	}

	// Clean structured execute_edits approves and clears pending comments.
	reply = EncodePlanReviewAnswer(PlanReviewResponse{Action: "execute_edits"})
	out, _ = exit.Run(planContext(context.Background(), g), plan)
	assert.Equal(t, true, out["approved"])
	assert.False(t, g.Planning())
	assert.Empty(t, g.Comments())
	_, _, mode, approved := g.Take()
	assert.True(t, approved)
	assert.Equal(t, api.ModeAcceptEdits, mode)

	// Clean structured execute approves with default mode.
	g2 := NewPlanGate(true)
	reply = EncodePlanReviewAnswer(PlanReviewResponse{Action: "execute"})
	out, _ = exit.Run(planContext(context.Background(), g2), plan)
	assert.Equal(t, true, out["approved"])
	_, _, mode, approved = g2.Take()
	assert.True(t, approved)
	assert.Equal(t, api.ModeDefault, mode)
}

func TestParsePlanReviewAnswerPlanField(t *testing.T) {
	cases := []struct {
		name     string
		raw      string
		wantOK   bool
		wantPlan string
	}{
		{
			name:     "plan only payload is valid and trimmed",
			raw:      `{"plan":"  # Edited Plan\n1. Step A  \n"}`,
			wantOK:   true,
			wantPlan: "# Edited Plan\n1. Step A",
		},
		{
			name:     "action with edited plan trims plan",
			raw:      `{"action":"execute","plan":"\n1. Keep A\n2. Change B\n"}`,
			wantOK:   true,
			wantPlan: "1. Keep A\n2. Change B",
		},
		{
			name:   "whitespace-only plan with empty fields is rejected",
			raw:    `{"action":"  ","feedback":" ","plan":"  \n\t  "}`,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParsePlanReviewAnswer(tc.raw)
			require.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantPlan, got.Plan)
		})
	}
}

// Proves REV-02: inline-edited plans are saved, stored on PlanGate, and
// surfaced in exit_plan_mode tool outputs on approval, revision, and keep,
// while unedited plans and plain-text answers remain backwards-compatible.
func TestExitPlanModeInlineEditedPlan(t *testing.T) {
	const origPlan = "1. Add RPCs\n2. Wire UI\n3. Run tests"
	const editedPlan = "1. Add RPCs\n2. Wire Visual Editor\n3. Run race tests"

	t.Run("approve with edited plan", func(t *testing.T) {
		cases := []struct {
			name     string
			action   string
			wantMode api.PermissionMode
		}{
			{name: "execute", action: "execute", wantMode: api.ModeDefault},
			{name: "execute_edits", action: "execute_edits", wantMode: api.ModeAcceptEdits},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ws, dir := newTestWorkspace(t)
				hooks := NewHooks(Policy{})
				hooks.SetUserPrompter(func(_ context.Context, _ string, _ []string) (string, error) {
					return EncodePlanReviewAnswer(PlanReviewResponse{
						Action: tc.action,
						Plan:   "  " + editedPlan + "\n",
					}), nil
				})
				exit := toolOf(t)(NewExitPlanModeTool(ws, hooks))
				g := NewPlanGate(true)

				out, err := exit.Run(planContext(context.Background(), g), map[string]any{"plan": origPlan})
				require.NoError(t, err)

				assert.Equal(t, true, out["approved"])
				assert.Equal(t, true, out["plan_edited"])
				assert.Equal(t, editedPlan, out["updated_plan"])
				assert.Contains(t, out["message"], "edited and approved")
				assert.Contains(t, out["message"], "updated_plan")
				assert.False(t, g.Planning())
				assert.Empty(t, g.Comments())

				planFile, ok := out["plan_file"].(string)
				require.True(t, ok)
				require.NotEmpty(t, planFile)

				saved, readErr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(planFile)))
				require.NoError(t, readErr)
				assert.Equal(t, editedPlan+"\n", string(saved))

				gotPlan, gotPath, gotMode, approved := g.Take()
				assert.True(t, approved)
				assert.Equal(t, editedPlan, gotPlan)
				assert.Equal(t, planFile, gotPath)
				assert.Equal(t, tc.wantMode, gotMode)
			})
		}
	})

	t.Run("revise or keep with edited plan and comments", func(t *testing.T) {
		cases := []struct {
			name         string
			resp         PlanReviewResponse
			wantAction   string
			wantComments int
			wantSubstr   []string
		}{
			{
				name: "revise with edited plan and comments",
				resp: PlanReviewResponse{
					Action:   "revise",
					Feedback: "Also verify mobile width",
					Plan:     editedPlan,
					Comments: []PlanInlineComment{
						{StartLine: 2, Snippet: "2. Wire Visual Editor", Comment: "Include Source toggle"},
					},
				},
				wantAction:   "revise",
				wantComments: 1,
				wantSubstr:   []string{"edited_plan", "Also verify mobile width", "Line 2:", "Include Source toggle"},
			},
			{
				name: "keep with edited plan and comments",
				resp: PlanReviewResponse{
					Action: "keep",
					Plan:   editedPlan,
					Comments: []PlanInlineComment{
						{StartLine: 1, EndLine: 2, Comment: "Check RPC schema first"},
					},
				},
				wantAction:   "keep",
				wantComments: 1,
				wantSubstr:   []string{"edited_plan", "Lines 1-2:", "Check RPC schema first"},
			},
			{
				name: "execute with edited plan and comment coerces to revise",
				resp: PlanReviewResponse{
					Action: "execute",
					Plan:   editedPlan,
					Comments: []PlanInlineComment{
						{StartLine: 3, Comment: "Add preflight step"},
					},
				},
				wantAction:   "revise",
				wantComments: 1,
				wantSubstr:   []string{"edited_plan", "Line 3:", "Add preflight step"},
			},
			{
				name: "plan-only payload without action routes to revise",
				resp: PlanReviewResponse{
					Plan: editedPlan,
				},
				wantAction:   "revise",
				wantComments: 0,
				wantSubstr:   []string{"edited_plan"},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ws, _ := newTestWorkspace(t)
				hooks := NewHooks(Policy{})
				hooks.SetUserPrompter(func(_ context.Context, _ string, _ []string) (string, error) {
					return EncodePlanReviewAnswer(tc.resp), nil
				})
				exit := toolOf(t)(NewExitPlanModeTool(ws, hooks))
				g := NewPlanGate(true)

				out, err := exit.Run(planContext(context.Background(), g), map[string]any{"plan": origPlan})
				require.NoError(t, err)

				assert.Equal(t, false, out["approved"])
				assert.Equal(t, tc.wantAction, out["action"])
				assert.Equal(t, editedPlan, out["edited_plan"])
				assert.Contains(t, out["message"], "edited_plan")
				assert.True(t, g.Planning())
				assert.Len(t, g.Comments(), tc.wantComments)

				_, _, _, approved := g.Take()
				assert.False(t, approved)

				fb, ok := out["feedback"].(string)
				require.True(t, ok)
				for _, sub := range tc.wantSubstr {
					assert.Contains(t, fb, sub)
				}
			})
		}
	})

	t.Run("unedited plan and plain text remain backwards-compatible", func(t *testing.T) {
		cases := []struct {
			name     string
			answerFn func(options []string) string
			wantMode api.PermissionMode
		}{
			{
				name: "structured execute with whitespace-only diff is not marked edited",
				answerFn: func(_ []string) string {
					return EncodePlanReviewAnswer(PlanReviewResponse{
						Action: "execute",
						Plan:   "\n  " + origPlan + "  \n\n",
					})
				},
				wantMode: api.ModeDefault,
			},
			{
				name: "plain-text execute option",
				answerFn: func(options []string) string {
					return options[0]
				},
				wantMode: api.ModeDefault,
			},
			{
				name: "plain-text execute_edits option",
				answerFn: func(options []string) string {
					return options[1]
				},
				wantMode: api.ModeAcceptEdits,
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				ws, dir := newTestWorkspace(t)
				hooks := NewHooks(Policy{})
				hooks.SetUserPrompter(func(_ context.Context, _ string, options []string) (string, error) {
					return tc.answerFn(options), nil
				})
				exit := toolOf(t)(NewExitPlanModeTool(ws, hooks))
				g := NewPlanGate(true)

				out, err := exit.Run(planContext(context.Background(), g), map[string]any{"plan": origPlan})
				require.NoError(t, err)

				assert.Equal(t, true, out["approved"])
				assert.NotContains(t, out, "plan_edited")
				assert.NotContains(t, out, "updated_plan")
				assert.Equal(t, "The user approved the plan. End your turn now with one short sentence; you'll be asked to carry it out next.", out["message"])

				planFile, ok := out["plan_file"].(string)
				require.True(t, ok)
				saved, readErr := os.ReadFile(filepath.Join(dir, filepath.FromSlash(planFile)))
				require.NoError(t, readErr)
				assert.Equal(t, origPlan+"\n", string(saved))

				gotPlan, gotPath, gotMode, approved := g.Take()
				assert.True(t, approved)
				assert.Equal(t, origPlan, gotPlan)
				assert.Equal(t, planFile, gotPath)
				assert.Equal(t, tc.wantMode, gotMode)
			})
		}
	})
}
