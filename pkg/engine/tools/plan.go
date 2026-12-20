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
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/retail-cortex/blitz/pkg/api"

	"github.com/retail-cortex/blitz/pkg/i18n"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// PlanInlineComment is a line- or snippet-anchored review comment attached to
// a /plan proposal during plan review (Implements: REV-02).
type PlanInlineComment struct {
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Snippet   string `json:"snippet,omitempty"`
	Comment   string `json:"comment"`
}

// PlanReviewResponse is a structured user response to exit_plan_mode carrying
// an action ("execute", "execute_edits", "keep", or "revise") alongside
// optional general feedback, inline plan comments, and an inline-edited plan
// (Implements: REV-02).
type PlanReviewResponse struct {
	Action   string              `json:"action"`
	Feedback string              `json:"feedback,omitempty"`
	Comments []PlanInlineComment `json:"comments,omitempty"`
	Plan     string              `json:"plan,omitempty"`
}

// EncodePlanReviewAnswer encodes resp as JSON for passing through UserPromptFunc
// (Implements: REV-02).
func EncodePlanReviewAnswer(resp PlanReviewResponse) string {
	b, _ := json.Marshal(resp)
	return string(b)
}

// ParsePlanReviewAnswer parses a structured JSON plan review response. Returns
// ok=false when answer is plain text rather than a PlanReviewResponse JSON
// object (Implements: REV-02).
func ParsePlanReviewAnswer(answer string) (PlanReviewResponse, bool) {
	trimmed := strings.TrimSpace(answer)
	if !strings.HasPrefix(trimmed, "{") {
		return PlanReviewResponse{}, false
	}
	var resp PlanReviewResponse
	if err := json.Unmarshal([]byte(trimmed), &resp); err != nil {
		return PlanReviewResponse{}, false
	}
	resp.Action = strings.TrimSpace(resp.Action)
	resp.Feedback = strings.TrimSpace(resp.Feedback)
	resp.Plan = strings.TrimSpace(resp.Plan)
	var clean []PlanInlineComment
	for _, c := range resp.Comments {
		c.Comment = strings.TrimSpace(c.Comment)
		if c.Comment == "" {
			continue
		}
		c.Snippet = strings.TrimRight(c.Snippet, "\r\n")
		if c.StartLine < 0 {
			c.StartLine = 0
		}
		if c.StartLine == 0 {
			c.EndLine = 0
		} else if c.EndLine < c.StartLine {
			c.EndLine = c.StartLine
		}
		clean = append(clean, c)
	}
	resp.Comments = clean
	if resp.Action == "" && resp.Feedback == "" && len(resp.Comments) == 0 && resp.Plan == "" {
		return PlanReviewResponse{}, false
	}
	return resp, true
}

// formatPlanReviewFeedback renders general feedback, inline-edit notices, and
// line-anchored inline comments into a clear text block for the planning agent
// (Implements: REV-02).
func formatPlanReviewFeedback(feedback string, comments []PlanInlineComment, edited bool) string {
	var parts []string
	if edited {
		parts = append(parts, "The user edited the plan inline (see edited_plan); build on their edits alongside any feedback or inline comments.")
	}
	if fb := strings.TrimSpace(feedback); fb != "" {
		parts = append(parts, fb)
	}
	if len(comments) > 0 {
		var b strings.Builder
		b.WriteString("Inline plan comments:")
		for _, c := range comments {
			b.WriteString("\n- ")
			switch {
			case c.StartLine > 0 && c.EndLine > c.StartLine:
				fmt.Fprintf(&b, "Lines %d-%d: ", c.StartLine, c.EndLine)
			case c.StartLine > 0:
				fmt.Fprintf(&b, "Line %d: ", c.StartLine)
			}
			if c.Snippet != "" {
				fmt.Fprintf(&b, "%q — ", c.Snippet)
			}
			b.WriteString(c.Comment)
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "\n\n")
}

// PlanGate is one turn's plan state, shared by the plan tools and the
// front end's workspace: whether the agent is planning (only reading), and
// what the user decided about its plan.
type PlanGate struct {
	mu       sync.Mutex
	planning bool
	approved bool
	mode     api.PermissionMode // the mode to carry the plan out in
	plan     string
	path     string // where the approved plan was saved
	comments []PlanInlineComment
}

// Comments returns a copy of any unresolved inline review comments attached
// during the most recent plan review (Implements: REV-02).
func (g *PlanGate) Comments() []PlanInlineComment {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.comments)
}

// NewPlanGate starts a turn's plan state; planning is whether it plans
// first.
func NewPlanGate(planning bool) *PlanGate { return &PlanGate{planning: planning} }

// Planning reports whether the agent is planning: tools that change
// anything are refused.
func (g *PlanGate) Planning() bool {
	if g == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.planning
}

// Take returns the approved plan, the file it was saved to and the mode to
// carry it out in (ok is false when none was approved), and clears the
// approval, so each plan is carried out once.
func (g *PlanGate) Take() (plan, path string, mode api.PermissionMode, ok bool) {
	if g == nil {
		return "", "", "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	plan, path, mode, ok = g.plan, g.path, g.mode, g.approved
	g.approved = false
	return plan, path, mode, ok
}

type planGateKey struct{}

// WithPlanGate gives a turn its plan state.
func WithPlanGate(ctx context.Context, g *PlanGate) context.Context {
	return context.WithValue(ctx, planGateKey{}, g)
}

// PlanGateFrom returns the turn's plan state (nil outside a turn).
func PlanGateFrom(ctx context.Context) *PlanGate {
	g, _ := ctx.Value(planGateKey{}).(*PlanGate)
	return g
}

// EnterPlanModeInput is enter_plan_mode's argument.
type EnterPlanModeInput struct {
	Reason string `json:"reason,omitempty" jsonschema:"Why this task needs a plan first"`
}

// NewEnterPlanModeTool lets the agent choose to plan before changing
// anything ([blitz] plan_review = "agent-decides").
func NewEnterPlanModeTool(hooks *Hooks) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{
			Name: "enter_plan_mode",
			Description: "Switch to plan mode before a non-trivial or risky change: from now on you may only read and search. " +
				"Investigate, then call exit_plan_mode with your plan for the user to approve. Skip this for small, clear tasks.",
		},
		func(ctx agent.Context, _ EnterPlanModeInput) (map[string]any, error) {
			g := PlanGateFrom(ctx)
			if g == nil || isUnattended(ctx) || hooks.Mode() == api.ModeDontAsk || hooks.userPrompter() == nil {
				return map[string]any{"error": "no one can review a plan now: go ahead with the task yourself"}, nil
			}
			if g.Planning() {
				return map[string]any{"message": "You are already in plan mode."}, nil
			}
			g.mu.Lock()
			g.planning = true
			g.mu.Unlock()
			return map[string]any{"message": "Plan mode is on: investigate, then call exit_plan_mode with the plan."}, nil
		},
	)
}

// ExitPlanModeInput is exit_plan_mode's argument.
type ExitPlanModeInput struct {
	Plan string `json:"plan" jsonschema:"The complete plan in Markdown: objective, numbered steps naming files and functions, risks, and how to verify"`
}

// NewExitPlanModeTool shows the agent's plan to the user, who carries it
// out (in the default or accept-edits mode), asks for changes, or keeps
// planning. An approved plan is saved under .blitz/plans in the workspace
// and ends the planning: the workspace then asks the agent to carry it out.
func NewExitPlanModeTool(ws *Workspace, hooks *Hooks) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{
			Name: "exit_plan_mode",
			Description: "In plan mode, present your finished plan for the user to approve. If they approve, end your turn " +
				"with one short sentence: you'll then be asked to carry it out. If they give feedback, revise the plan and call this again.",
		},
		func(ctx agent.Context, in ExitPlanModeInput) (map[string]any, error) {
			g := PlanGateFrom(ctx)
			if !g.Planning() {
				return map[string]any{"error": "you aren't in plan mode; go ahead with the task"}, nil
			}
			plan := strings.TrimSpace(in.Plan)
			if plan == "" {
				return map[string]any{"error": "the plan is empty"}, nil
			}
			noReview := map[string]any{"approved": false, "message": "No one can review the plan now: end your turn with the plan as your answer."}
			if isUnattended(ctx) || hooks.Mode() == api.ModeDontAsk {
				return noReview, nil
			}
			prompter := hooks.userPrompter()
			if prompter == nil {
				return noReview, nil
			}
			execute, executeEdits, keep := i18n.T("plan.review.execute"), i18n.T("plan.review.execute_edits"), i18n.T("plan.review.keep")
			hooks.Notify(ctx, "question", i18n.T("plan.review.title"))
			answer, err := prompter(ctx, i18n.T("plan.review.title")+"\n\n"+plan+"\n\n"+i18n.T("plan.review.ask"), []string{execute, executeEdits, keep})
			if err != nil {
				return map[string]any{"error": fmt.Sprintf("the review failed: %v", err)}, nil
			}
			return handlePlanReviewAnswer(ws, ctx.SessionID(), g, plan, answer, execute, executeEdits, keep), nil
		},
	)
}

// handlePlanReviewAnswer interprets both plain-text and structured JSON plan
// review responses (with inline edits and inline comments alongside
// keep/revise/execute actions) so CarryOutPrompt only runs after the plan is
// approved without pending inline revision comments (Implements: REV-02).
func handlePlanReviewAnswer(ws *Workspace, sessionID string, g *PlanGate, plan, answer, execute, executeEdits, keep string) map[string]any {
	approvePlan := func(mode api.PermissionMode, approvedPlan string, edited bool) map[string]any {
		path, err := savePlan(ws, sessionID, approvedPlan)
		g.mu.Lock()
		g.approved, g.planning, g.mode, g.plan, g.path, g.comments = true, false, mode, approvedPlan, path, nil
		g.mu.Unlock()
		msg := "The user approved the plan. End your turn now with one short sentence; you'll be asked to carry it out next."
		if edited {
			msg = "The user edited and approved the plan. End your turn now with one short sentence; when asked to carry it out next, follow the updated_plan (never the earlier draft)."
		}
		out := map[string]any{"approved": true, "message": msg}
		if edited {
			out["plan_edited"] = true
			out["updated_plan"] = approvedPlan
		}
		if err == nil {
			out["plan_file"] = path
		}
		return out
	}

	revisionResponse := func(action, msg string, resp PlanReviewResponse, effectivePlan string, edited bool) map[string]any {
		g.mu.Lock()
		g.comments = slices.Clone(resp.Comments)
		g.mu.Unlock()
		out := map[string]any{
			"approved": false,
			"action":   action,
			"message":  msg,
		}
		if len(resp.Comments) > 0 {
			out["comments"] = resp.Comments
		}
		if edited {
			out["edited_plan"] = effectivePlan
		}
		if fb := formatPlanReviewFeedback(resp.Feedback, resp.Comments, edited); fb != "" {
			out["feedback"] = fb
		}
		return out
	}

	if resp, ok := ParsePlanReviewAnswer(answer); ok {
		effectivePlan := plan
		edited := resp.Plan != "" && resp.Plan != strings.TrimSpace(plan)
		if edited {
			effectivePlan = resp.Plan
		}
		action := strings.ToLower(resp.Action)
		switch {
		case resp.Action == execute || action == "execute":
			if len(resp.Comments) == 0 && resp.Feedback == "" {
				return approvePlan(api.ModeDefault, effectivePlan, edited)
			}
			action = "revise"
		case resp.Action == executeEdits || action == "execute_edits":
			if len(resp.Comments) == 0 && resp.Feedback == "" {
				return approvePlan(api.ModeAcceptEdits, effectivePlan, edited)
			}
			action = "revise"
		case resp.Action == keep || action == "keep":
			msg := "The user wants to keep planning. End your turn and wait for their next message."
			if edited {
				msg = "The user edited the plan inline and wants to keep planning. Build on their inline edits (edited_plan) alongside any feedback and inline comments; end your turn and wait for their next message."
			}
			return revisionResponse("keep", msg, resp, effectivePlan, edited)
		default:
			action = "revise"
		}
		msg := "The user wants changes: revise the plan to address this feedback and inline comments, then call exit_plan_mode again."
		if edited {
			msg = "The user edited the plan inline and wants changes: build on their inline edits (edited_plan) and address any feedback and inline comments, then call exit_plan_mode again."
		}
		return revisionResponse(action, msg, resp, effectivePlan, edited)
	}

	switch answer = strings.TrimSpace(answer); answer {
	case execute, executeEdits:
		mode := api.ModeDefault
		if answer == executeEdits {
			mode = api.ModeAcceptEdits
		}
		return approvePlan(mode, plan, false)
	case keep, "":
		g.mu.Lock()
		g.comments = nil
		g.mu.Unlock()
		return map[string]any{"approved": false, "action": "keep", "message": "The user wants to keep planning. End your turn and wait for their next message."}
	default:
		g.mu.Lock()
		g.comments = nil
		g.mu.Unlock()
		return map[string]any{"approved": false, "action": "revise", "feedback": answer, "message": "The user wants changes: revise the plan with this feedback, then call exit_plan_mode again."}
	}
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// savePlan writes an approved plan to .blitz/plans/<session>-<n>.md in the
// workspace and returns its workspace-relative path. It goes through the
// workspace like the file tools: not in a read-only workspace, and not
// through a link out of it.
func savePlan(ws *Workspace, session, plan string) (string, error) {
	base := unsafeName.ReplaceAllString(session, "_")
	if base == "" {
		base = "plan"
	}
	for n := 1; ; n++ {
		rel := filepath.Join(".blitz", "plans", fmt.Sprintf("%s-%d.md", base, n))
		err := ws.CreateExclusive(context.Background(), rel, []byte(plan+"\n"))
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		return filepath.ToSlash(rel), nil
	}
}
