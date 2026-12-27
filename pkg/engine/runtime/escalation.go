// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"fmt"
	"iter"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/observability"
	"github.com/retail-cortex/blitz/pkg/textutil"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const (
	escalationMaxOutputTokens  int32 = 500
	verifyDiffMaxOutputTokens  int32 = 600
	verifyDiffMaxBytes               = 12 * 1024
	dossierGoalMaxChars              = 800
	dossierDiffMaxBytes              = 4096
	dossierAttemptMaxChars           = 500
	dossierMaxChars                  = 10 * 1024
	postAdvisorPromoteFailures int64 = 1

	escalationInstruction = `You are a Frontier engineering advisor assisting a lower-tier agent that hit repeated failures.
Review the compact Failure Dossier, diagnose the root cause concisely, and give a concrete, minimal fix or next step. Be direct and avoid fluff.`

	verifyDiffInstruction = `You are a Frontier code reviewer performing an asymmetric diff check after a Mid-Tier coding agent modified files, aligned with the code-review skill pillars (correctness, concurrency/race safety, error handling, modularity/DRY, resource hygiene, security, and test quality).
Compare the git diff against the task prompt. Report only concrete bugs, logic flaws, race conditions, security/resource leaks, or missed requirements in concise bullet points. If no critical flaws are found, reply "No critical issues found."`
)

var (
	escalationTimeout = 30 * time.Second
	verifyDiffTimeout = 30 * time.Second
	gitDiffTimeout    = 5 * time.Second
	gitDiffFn         = runGitDiff
)

// isLowerTier reports whether tier is eligible to escalate to Frontier.
func isLowerTier(tier string) bool {
	return tier == tiers.Lightweight || tier == tiers.Mid
}

// escalatingModel wraps a lower-tier sub-agent's primary model so that once
// waterfall or budget escalation triggers, subsequent tool-loop turns in that
// sub-agent execute directly on the promoted Frontier endpoint
// (Implements: TIER-05, TIER-11).
type escalatingModel struct {
	primary  model.LLM
	promoted atomic.Pointer[model.LLM]
}

// promote swaps subsequent GenerateContent calls to llm.
func (m *escalatingModel) promote(llm model.LLM) {
	if llm == nil {
		return
	}
	m.promoted.Store(&llm)
}

// current returns the active model and whether it has been promoted to Frontier.
func (m *escalatingModel) current() (model.LLM, bool) {
	if p := m.promoted.Load(); p != nil && *p != nil {
		return *p, true
	}
	return m.primary, false
}

// Name returns the active (primary or promoted Frontier) model's name.
func (m *escalatingModel) Name() string {
	cur, _ := m.current()
	return cur.Name()
}

// Capabilities returns the active (primary or promoted Frontier) model's capabilities.
func (m *escalatingModel) Capabilities() model.Capabilities {
	cur, _ := m.current()
	return cur.Capabilities()
}

// GenerateContent delegates to the promoted Frontier endpoint when set (tagging
// ctx with the Frontier tier), else to primary (Implements: TIER-05, TIER-11).
func (m *escalatingModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	cur, promoted := m.current()
	if promoted {
		ctx = withActiveTier(ctx, tiers.Frontier)
	}
	return cur.GenerateContent(ctx, req, stream)
}

// fileWriteTools are tools that modify files in the workspace (used to track
// touched files and gate asymmetric verify_diff review; Implements: TIER-08).
var fileWriteTools = map[string]bool{
	"create_file":     true,
	"edit":            true,
	"replace_in_file": true,
	"delete_snippet":  true,
	"apply_patch":     true,
	"delete_file":     true,
	"notebook_edit":   true,
}

func isFileWriteTool(name string) bool { return fileWriteTools[name] }

// writtenPathsFrom extracts clean workspace file paths modified by a
// successful fileWriteTools call from its result (falling back to args).
func writtenPathsFrom(toolName string, args, result map[string]any) []string {
	switch toolName {
	case "create_file", "edit", "replace_in_file", "delete_snippet", "delete_file", "notebook_edit":
		if p, _ := result["path"].(string); p != "" {
			return []string{filepath.Clean(p)}
		}
		if p, _ := args["path"].(string); p != "" {
			return []string{filepath.Clean(p)}
		}
	case "apply_patch":
		var out []string
		if files, ok := result["files"].([]any); ok {
			for _, f := range files {
				if m, ok := f.(map[string]any); ok {
					if p, _ := m["path"].(string); p != "" {
						out = append(out, filepath.Clean(p))
					}
					if mv, _ := m["moved_to"].(string); mv != "" {
						out = append(out, filepath.Clean(mv))
					}
				}
			}
		}
		return out
	}
	return nil
}

// workspaceDir returns the engine's configured workspace directory, or "".
func (e *Engine) workspaceDir() string {
	if e.toolReg != nil && e.toolReg.Workspace() != nil {
		if dir := e.toolReg.Workspace().Dir(); dir != "" {
			return dir
		}
	}
	if e.cfg != nil {
		return e.cfg.Tools.WorkspaceDir
	}
	return ""
}

// formatFailureSummary builds a concise, bounded failure trace for escalation
// diagnosis.
func formatFailureSummary(toolName string, args map[string]any, errMsg, detail string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Tool: %s\n", toolName)
	if len(args) > 0 {
		if s := argsSummary(args); s != "" {
			fmt.Fprintf(&b, "Args: %s\n", s)
		}
	}
	if errMsg != "" {
		fmt.Fprintf(&b, "Error: %s\n", textutil.Ellipsize(errMsg, 400))
	}
	if detail != "" {
		fmt.Fprintf(&b, "Output tail:\n%s\n", textutil.Tail(detail, 600))
	}
	return strings.TrimSpace(b.String())
}

// buildFailureDossier assembles a compact (~1k-3k token) structured dossier
// for Stage 1 Frontier Advisor calls: task goal, scoped git diff of touched
// files, prior failed attempts, and the latest error/output tail.
func (e *Engine) buildFailureDossier(ctx context.Context, st *runState, fromTier, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Escalation reason: %s (from %s tier)\n", reason, fromTier)
	if st != nil && strings.TrimSpace(st.goal) != "" {
		fmt.Fprintf(&b, "\nGoal:\n%s\n", textutil.Ellipsize(strings.TrimSpace(st.goal), dossierGoalMaxChars))
	}
	if st != nil {
		touched := st.touchedFileList()
		if len(touched) > 0 {
			fmt.Fprintf(&b, "\nTouched files: %s\n", strings.Join(touched, ", "))
		}
		if st.wroteFiles.Load() || len(touched) > 0 {
			if diff := strings.TrimSpace(gitDiffFn(ctx, e.workspaceDir(), dossierDiffMaxBytes, touched)); diff != "" {
				fmt.Fprintf(&b, "\nScoped git diff:\n%s\n", diff)
			}
		}
		history := st.recentFailures()
		if len(history) > 1 {
			b.WriteString("\nPrior failed attempts:\n")
			for i, attempt := range history[:len(history)-1] {
				fmt.Fprintf(&b, "%d. %s\n", i+1, textutil.Ellipsize(attempt, dossierAttemptMaxChars))
			}
		}
		if len(history) > 0 {
			fmt.Fprintf(&b, "\nLatest failure:\n%s\n", history[len(history)-1])
		} else {
			b.WriteString("\nLatest failure: (no failure detail recorded)\n")
		}
	} else {
		b.WriteString("\nLatest failure: (no failure detail recorded)\n")
	}
	return textutil.Ellipsize(strings.TrimSpace(b.String()), dossierMaxChars)
}

// maybeEscalateFailures executes the two-stage escalation state machine on
// deterministic tool/command failures (Implements: TIER-05, TIER-11):
//   - Stage 1 (escalationNone -> escalationAdvising -> escalationAdvised):
//     builds a compact Failure Dossier and consults Frontier as an Advisor
//     without promoting the active model, keeping Mid's prompt cache hot.
//     Concurrent failures in the same parallel tool batch observe
//     escalationAdvising and return "" instead of prematurely jumping to
//     Stage 2; if the Advisor call fails, the stage rolls back to
//     escalationNone so a subsequent failure can retry.
//   - Stage 2 (escalationAdvised -> escalationPromoted): if another
//     deterministic failure occurs after Stage 1 and st.promoteModel is set,
//     promotes directly to Frontier without an extra blind diagnosis call;
//     pruneCutFor automatically prunes history across the model switch.
func (e *Engine) maybeEscalateFailures(ctx context.Context, st *runState, fails int64) string {
	if st == nil {
		return ""
	}
	fromTier := activeTierFrom(ctx)
	if !isLowerTier(fromTier) {
		return ""
	}
	resolved := e.resolvedTiers(st)
	if !resolved.IsEnabled() || !resolved.EscalateEnabled() {
		return ""
	}
	switch st.escalationStage.Load() {
	case escalationNone:
		if resolved.EscalateAfterFailures <= 0 || fails < int64(resolved.EscalateAfterFailures) {
			return ""
		}
		if !st.escalationStage.CompareAndSwap(escalationNone, escalationAdvising) {
			return ""
		}
		diag, ok := e.adviseFailure(ctx, st, resolved, fromTier, "failures")
		if !ok {
			st.escalationStage.CompareAndSwap(escalationAdvising, escalationNone)
			return ""
		}
		st.postAdvisorFailures.Store(0)
		st.escalationStage.CompareAndSwap(escalationAdvising, escalationAdvised)
		return diag
	case escalationAdvising:
		return ""
	case escalationAdvised:
		if st.promoteModel == nil {
			return ""
		}
		if st.postAdvisorFailures.Add(1) < postAdvisorPromoteFailures {
			return ""
		}
		if !st.escalationStage.CompareAndSwap(escalationAdvised, escalationPromoted) {
			return ""
		}
		e.promoteToFrontier(ctx, st, resolved, fromTier, "post_advisor_failure")
		return ""
	default:
		return ""
	}
}

// maybeEscalateBudget runs Stage 1 dynamic budget-cap Advisor escalation in
// beforeModel when a lower-tier budgeted run consumes at least
// escalate_budget_pct% of its maxTurns while deterministic failures remain
// unresolved (Implements: TIER-06).
//
// Once advice is obtained, it is persisted on st and spliced deterministically
// at the same content index on every subsequent turn so it never vanishes on
// turn T+1 and never busts the lower-tier prompt cache. It never mutates the
// caller's contents slice.
func (e *Engine) maybeEscalateBudget(ctx context.Context, contents []*genai.Content) []*genai.Content {
	st := stateFrom(ctx)
	if st == nil {
		return contents
	}
	if advice, at, ok := st.getBudgetAdvice(); ok {
		return spliceBudgetAdvice(contents, advice, at)
	}
	if st.escalationStage.Load() != escalationNone || st.maxTurns <= 0 {
		return contents
	}
	activeTier := activeTierFrom(ctx)
	if !isLowerTier(activeTier) {
		return contents
	}
	resolved := e.resolvedTiers(st)
	if !resolved.IsEnabled() || !resolved.EscalateEnabled() {
		return contents
	}
	pct := resolved.EscalateBudgetPct
	if pct <= 0 || st.turns.Load()*100 < int64(st.maxTurns*pct) || st.tierFailures.Load() <= 0 {
		return contents
	}
	if !st.escalationStage.CompareAndSwap(escalationNone, escalationAdvised) {
		return contents
	}
	diag, ok := e.adviseFailure(ctx, st, resolved, activeTier, "budget")
	if !ok || diag == "" {
		return contents
	}
	st.postAdvisorFailures.Store(0)
	msg := "[Frontier advisor guidance — budget threshold reached with unresolved failures]\n" + diag
	at := len(contents)
	st.setBudgetAdvice(msg, at)
	return spliceBudgetAdvice(contents, msg, at)
}

func spliceBudgetAdvice(contents []*genai.Content, advice string, at int) []*genai.Content {
	idx := max(0, min(at, len(contents)))
	cp := make([]*genai.Content, 0, len(contents)+1)
	cp = append(cp, contents[:idx]...)
	cp = append(cp, genai.NewContentFromText(advice, genai.RoleUser))
	cp = append(cp, contents[idx:]...)
	return cp
}

// adviseFailure runs Stage 1: a bounded ephemeral Frontier Advisor call over
// the compact Failure Dossier without promoting the active model, keeping the
// lower-tier session's prefix cache hot (Implements: TIER-05, TIER-06, TIER-10).
func (e *Engine) adviseFailure(ctx context.Context, st *runState, resolved tiers.Settings, fromTier, reason string) (string, bool) {
	llm, err := e.resolveTierLLM(ctx, resolved, tiers.Frontier)
	if err != nil || llm == nil {
		slog.WarnContext(ctx, "tier advisor skipped; frontier model unavailable",
			"from_tier", fromTier, "reason", reason, "error", err)
		return "", false
	}

	dossier := e.buildFailureDossier(ctx, st, fromTier, reason)
	// Explicit one-shot Frontier Advisor call: compact Failure Dossier +
	// Tools: nil (via askModelCapped) keeps normal dossiers under Gemini 4's
	// 4,096-token implicit-cache write surcharge floor.
	ectx, cancel := context.WithTimeout(withOneShot(withActiveTier(ctx, tiers.Frontier)), escalationTimeout)
	defer cancel()
	text, err := e.askModelCapped(ectx, llm, escalationInstruction, dossier, escalationMaxOutputTokens)
	if err != nil {
		slog.WarnContext(ctx, "tier advisor failed; failing open",
			"from_tier", fromTier, "to_tier", tiers.Frontier, "reason", reason, "error", err)
		return "", false
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", false
	}
	if notice := e.noticeTo(ctx); notice != nil {
		notice(fmt.Sprintf("Advisor consulted %s → %s (%s) via %s", fromTier, tiers.Frontier, reason, llm.Name()))
	}
	trace.SpanFromContext(ctx).AddEvent("tier.escalated", trace.WithAttributes(
		attribute.String("from_tier", fromTier),
		attribute.String("to_tier", tiers.Frontier),
		attribute.String("reason", reason),
		attribute.String("stage", "advisor"),
		attribute.Bool("one_shot", true),
	))
	observability.RecordTierEscalation(ctx, fromTier, tiers.Frontier, reason)
	observability.RecordTierCall(ctx, tiers.Frontier, "advisor", llm.Name())
	return text, true
}

// promoteToFrontier runs Stage 2: swaps the sub-agent's active endpoint
// directly to Frontier without issuing an extra blind diagnosis call. The
// model switch triggers pruneCutFor on the next turn so Frontier receives a
// pruned history automatically (Implements: TIER-05, TIER-11).
func (e *Engine) promoteToFrontier(ctx context.Context, st *runState, resolved tiers.Settings, fromTier, reason string) bool {
	if st == nil || st.promoteModel == nil {
		return false
	}
	llm, err := e.resolveTierLLM(ctx, resolved, tiers.Frontier)
	if err != nil || llm == nil {
		slog.WarnContext(ctx, "tier promotion skipped; frontier model unavailable",
			"from_tier", fromTier, "reason", reason, "error", err)
		return false
	}
	st.promoteModel(llm)
	// Reset churn/failure counters so the promoted Frontier model starts with a
	// clean slate (Implements: HE-07a, TIER-05, TIER-11).
	st.consecutiveRefusals.Store(0)
	st.duplicates.Clear()
	st.failures.Clear()
	if notice := e.noticeTo(ctx); notice != nil {
		notice(fmt.Sprintf("Promoted %s → %s (%s) via %s", fromTier, tiers.Frontier, reason, llm.Name()))
	}
	trace.SpanFromContext(ctx).AddEvent("tier.escalated", trace.WithAttributes(
		attribute.String("from_tier", fromTier),
		attribute.String("to_tier", tiers.Frontier),
		attribute.String("reason", reason),
		attribute.String("stage", "promote"),
	))
	observability.RecordTierEscalation(ctx, fromTier, tiers.Frontier, reason)
	return true
}

// verifyDiff runs a short, output-capped Frontier diff critique after a
// Mid-Tier sub-agent modifies workspace files (Implements: TIER-08).
// When touchedFiles is non-empty, git diff is scoped to those paths so
// unrelated dirty working-tree changes are excluded.
// It fails open (returning "") when not in a git repo, when the diff is empty,
// or if the Frontier call fails.
func (e *Engine) verifyDiff(ctx context.Context, resolved tiers.Settings, agentName, prompt, response string, touchedFiles []string) string {
	dir := e.workspaceDir()
	diff := strings.TrimSpace(gitDiffFn(ctx, dir, verifyDiffMaxBytes, touchedFiles))
	if diff == "" {
		return ""
	}
	llm, err := e.resolveTierLLM(ctx, resolved, tiers.Frontier)
	if err != nil || llm == nil {
		slog.WarnContext(ctx, "verify_diff skipped; frontier model unavailable", "agent", agentName, "error", err)
		return ""
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Task prompt:\n%s\n\n", textutil.Ellipsize(prompt, 2000))
	if response != "" {
		fmt.Fprintf(&b, "Agent (%s) summary:\n%s\n\n", agentName, textutil.Ellipsize(response, 1500))
	}
	fmt.Fprintf(&b, "Git diff:\n%s\n", diff)

	// Explicit one-shot Frontier diff verification: bounded diff + Tools: nil
	// (via askModelCapped) keeps normal diffs under Gemini 4's 4,096-token
	// implicit-cache write surcharge floor.
	vctx, cancel := context.WithTimeout(withOneShot(withActiveTier(ctx, tiers.Frontier)), verifyDiffTimeout)
	defer cancel()
	text, err := e.askModelCapped(vctx, llm, verifyDiffInstruction, b.String(), verifyDiffMaxOutputTokens)
	if err != nil {
		slog.WarnContext(ctx, "verify_diff failed; failing open", "agent", agentName, "error", err)
		return ""
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	observability.RecordTierCall(ctx, tiers.Frontier, "verifier", llm.Name())
	trace.SpanFromContext(ctx).AddEvent("tier.verify_diff", trace.WithAttributes(
		attribute.String("agent", agentName),
		attribute.String("model", llm.Name()),
		attribute.Bool("one_shot", true),
	))
	if e.toolReg != nil && !isCleanVerifyDiff(text) {
		e.toolReg.Hooks().Audit().LogContext(ctx, audit.Entry{
			Kind:     audit.KindReview,
			Tool:     "verify_diff",
			Agent:    agentName,
			Decision: "issues",
			Detail:   textutil.Ellipsize(text, 400),
		})
	}
	return text
}

func isCleanVerifyDiff(text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	return low == "" || strings.HasPrefix(low, "no critical issues found")
}

// runGitDiff gathers the working tree diff in dir bounded to maxBytes, scoped
// to paths when non-empty, returning "" cleanly if dir is not a git repo or
// has no diff.
func runGitDiff(ctx context.Context, dir string, maxBytes int, paths []string) string {
	if dir == "" {
		return ""
	}
	dctx, cancel := context.WithTimeout(ctx, gitDiffTimeout)
	defer cancel()
	args := []string{"-C", dir, "diff"}
	var scoped []string
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) {
			if rel, err := filepath.Rel(dir, p); err == nil && !strings.HasPrefix(rel, "..") {
				p = rel
			}
		}
		scoped = append(scoped, filepath.Clean(p))
	}
	if len(scoped) > 0 {
		args = append(args, "--")
		args = append(args, scoped...)
	}
	cmd := exec.CommandContext(dctx, "git", args...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return ""
	}
	s := string(out)
	if maxBytes > 0 && len(s) > maxBytes {
		s = textutil.Ellipsize(s, maxBytes)
	}
	return s
}
