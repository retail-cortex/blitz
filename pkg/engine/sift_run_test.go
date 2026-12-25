// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const siftPassJudgeReply = `{"score": 0.9, "reason": "good", "winner": "A"}`

func TestSelfImproveDiffHumanApplyAndPreservedBranch(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()

	commitIn(t, dir, ".agents/AGENTS.md", "# Base Instructions\n", "base agents", false)
	wt, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	commitIn(t, wt.Path, ".agents/AGENTS.md", "# Improved Instructions\nAlways run tests.\n", "candidate edit", false)

	cp := sift.Checkpoint{
		RunID: "si-e2e-1", Workspace: dir, Target: "habits", Mode: sift.ModeHarness,
		Status: sift.StatusCompleted, AllowPaths: config.DefaultSelfImproveAllowPaths, BestNodeID: 1,
		Nodes: []sift.Node{
			{ID: 0, ParentID: -1, Summary: "root"},
			{ID: 1, ParentID: 0, Branch: wt.Branch, Worktree: wt.Path, Summary: "add test-first rule", ChangedFiles: []string{".agents/AGENTS.md"}, Accuracy: 0.9, BTScore: 1.5, EvalDone: true},
		},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp))

	runs, err := w.ListSelfImproveRuns(ctx, 5)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "si-e2e-1", runs[0].RunID)

	diff, err := w.GetSelfImproveDiff(ctx, "si-e2e-1", -1)
	require.NoError(t, err)
	assert.Equal(t, 1, diff.NodeID)
	assert.Contains(t, diff.Diff, "Always run tests.")
	assert.Equal(t, "# Base Instructions\n", read(t, dir, ".agents/AGENTS.md"))

	applied, err := w.ApplySelfImproveNode(ctx, "si-e2e-1", 1)
	require.NoError(t, err)
	assert.Equal(t, []string{".agents/AGENTS.md"}, applied.ChangedFiles)
	assert.Equal(t, "# Improved Instructions\nAlways run tests.\n", read(t, dir, ".agents/AGENTS.md"))

	// Preserved branch allows GetSelfImproveDiff to continue working after apply.
	postDiff, err := w.GetSelfImproveDiff(ctx, "si-e2e-1", 1)
	require.NoError(t, err)
	assert.Contains(t, postDiff.Diff, "Always run tests.")
}

func TestStartSelfImproveCodeModeE2E(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, "app.txt", "baseline\n", "base app", false)

	w.setSettings(func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
		c.Sandbox.Shell = "off"
		c.SelfImprove.Enabled = true
		c.SelfImprove.CodingModel = "claude-haiku-4-5"
		c.SelfImprove.ExpandModel = "claude-sonnet-5"
		c.SelfImprove.JudgeModel = "claude-opus-5"
	})
	editCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": "app.txt", "content": "improved\n", "overwrite": true},
		}}},
	}
	w.newModel = func(_ context.Context, c *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = c.ModelName()
		}
		m := runtime.NewMockLLM(name, text(`{"winner": "A", "reason": "passes benchmark"}`))
		if name == "claude-sonnet-5" {
			m = runtime.NewMockLLM(name, editCall, text("Updated app.txt"))
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 25}
		return m, nil
	}

	gateOut, gateErr := w.siftEvalCodeCmd(ctx, sift.Node{Worktree: dir}, "test -f app.txt", "exit", time.Minute)
	require.NoError(t, gateErr)
	require.True(t, gateOut.Passed)

	patch, expErr := w.siftExpandNode(ctx, sift.ModeCode, "app-bench", sift.Settings{ExpandModel: "claude-sonnet-5"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0}, "")
	require.NoError(t, expErr)
	require.NotEmpty(t, patch.Branch)
	w.siftRemoveWorktree(patch.Worktree, true)

	var updates int
	res, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target: "app-bench", Mode: sift.ModeCode, AllowPaths: []string{"app.txt"},
		EasyCmd: "test -f app.txt",
		EvalCmd: `grep -q improved app.txt && echo '{"score": 1.0}' || echo '{"score": 0.2}'`,
		Settings: api.SelfImproveSettings{
			MaxCostUSD: 5.0, MaxNodes: 2, MaxComparisons: 1, MaxWallTime: "2m",
		},
	}, func(_ api.SelfImproveRun) { updates++ })
	require.NoError(t, err)
	assert.Equal(t, string(sift.StatusCompleted), res.Status)
	assert.Empty(t, res.StopReason)
	assert.Greater(t, updates, 0)
	require.GreaterOrEqual(t, len(res.Nodes), 2)
	assert.Equal(t, 1, res.BestNodeID)
	assert.InDelta(t, 0.2, res.Nodes[0].Accuracy, 1e-6)
	assert.InDelta(t, 1.0, res.Nodes[1].Accuracy, 1e-6)

	assert.Equal(t, "baseline\n", read(t, dir, "app.txt"))
	_, err = w.ApplySelfImproveNode(ctx, res.RunID, res.BestNodeID)
	require.NoError(t, err)
	assert.Equal(t, "improved\n", read(t, dir, "app.txt"))
}

func TestStartSelfImproveValidationCustomTargetAndSynthBudget(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
		cfg.SelfImprove.Targets = map[string]config.SelfImproveTarget{
			"custom-bench": {
				Mode: sift.ModeCode, AllowPaths: []string{"app.txt"}, EasyCmd: "true",
				EvalCmd: `echo '{"score": 1.0}'`, ScoreFormat: "json", CmdTimeout: "15s",
			},
		}
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)

	_, err = w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{
		Enabled: true, CodingModel: "unpriced-sess-coding", ExpandModel: "unpriced-sess-expand",
		JudgeModel: "unpriced-sess-judge", FrontierJudgeModel: "unpriced-sess-frontier",
		MaxCostUSD: 2.5, MaxNodes: 3,
	})
	require.NoError(t, err)

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{SessionID: sess.ID, Target: "habits"}, nil)
	assert.ErrorIs(t, err, sift.ErrUnpricedModel)

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "bench", Mode: sift.ModeCode, AllowPaths: []string{"app.txt"}}, nil)
	assert.ErrorContains(t, err, "requires eval_cmd")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "bench", Mode: sift.ModeCode, EvalCmd: "echo 1"}, nil)
	assert.ErrorContains(t, err, "requires explicit allow_paths")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target: "custom-bench", Settings: api.SelfImproveSettings{ExpandModel: "unpriced-expand", JudgeModel: "claude-opus-5"},
	}, nil)
	assert.ErrorIs(t, err, sift.ErrUnpricedModel)

	// Budget pre-check refuses habit synthesis before calling model when MaxCostUSD is below synthesis estimate.
	var modelCalled atomic.Bool
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		modelCalled.Store(true)
		return nil, errors.New("boom model")
	}
	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target: "habits", Mode: sift.ModeHarness, Settings: api.SelfImproveSettings{MaxCostUSD: 0.0001},
	}, nil)
	assert.ErrorIs(t, err, sift.ErrBudgetExceeded)
	assert.False(t, modelCalled.Load(), "model must not be invoked when synthesis estimate exceeds budget")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: api.SkillEvalPrefix + "no-such-skill", Mode: sift.ModeHarness}, nil)
	assert.ErrorIs(t, err, api.ErrUnknownEval)

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "habits", Mode: sift.ModeHarness}, nil)
	assert.ErrorContains(t, err, "synthesizing habit consistency cases")

	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "no-such-eval", Mode: sift.ModeHarness}, nil)
	assert.ErrorIs(t, err, api.ErrUnknownEval)

	writeEval(t, w, "broken-eval", "| ID | Prompt |\n|-|-|\n| a | hi |\n")
	_, err = w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "broken-eval", Mode: sift.ModeHarness}, nil)
	assert.ErrorIs(t, err, api.ErrEvalNotRunnable)
}

func TestStartSelfImproveHabitsAccountsSynthesisSpend(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, ".agents/AGENTS.md", "# Base\n", "base agents", false)
	commitIn(t, dir, ".agents/EXPERIENCE.md", "- Use Bazel.\n", "base experience", false)

	w.setSettings(func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
		c.Suggestions.Model = "claude-opus-5"
		c.Sandbox.Shell = "off"
		c.SelfImprove.Enabled = true
		c.SelfImprove.CodingModel = "claude-haiku-4-5"
		c.SelfImprove.ExpandModel = "claude-sonnet-5"
		c.SelfImprove.JudgeModel = "claude-opus-5"
		c.SelfImprove.EasyGateCases = 2
	})

	var expandCalls atomic.Int32
	editCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": ".agents/AGENTS.md", "content": "# Improved\nUse Bazel always.\n", "overwrite": true},
		}}},
	}
	synthJSON := `{"cases": [
		{"id": "H-01", "name": "c1", "prompt": "p1", "output": "ok", "threshold": 0.5},
		{"id": "H-02", "name": "c2", "prompt": "p2", "output": "ok", "threshold": 0.5},
		{"id": "H-03", "name": "c3", "prompt": "p3", "output": "ok", "threshold": 0.5},
		{"id": "H-04", "name": "c4", "prompt": "p4", "output": "ok", "threshold": 0.5}
	]}`
	w.newModel = func(_ context.Context, c *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = c.ModelName()
		}
		var m *runtime.MockLLM
		switch name {
		case "claude-sonnet-5":
			if expandCalls.Add(1) == 1 {
				m = runtime.NewMockLLM(name, text(synthJSON))
				m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 2000, CandidatesTokenCount: 500}
				return m, nil
			}
			m = runtime.NewMockLLM(name, editCall, text("Updated AGENTS.md"))
		case "claude-haiku-4-5":
			m = runtime.NewMockLLM(name, text("ok"), text("ok"), text("ok"), text("ok"), text("ok"), text("ok"))
		default:
			m = runtime.NewMockLLM(name, text(siftPassJudgeReply), text(siftPassJudgeReply), text(siftPassJudgeReply), text(siftPassJudgeReply))
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 50, CandidatesTokenCount: 20}
		return m, nil
	}

	res, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target: "habits", Mode: sift.ModeHarness,
		Settings: api.SelfImproveSettings{
			UseSkillRubrics: true, MaxCostUSD: 5.0, MaxNodes: 2, MaxComparisons: 1, ConsistencyTrials: 1, MaxWallTime: "2m",
		},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, string(sift.StatusCompleted), res.Status)
	require.GreaterOrEqual(t, len(res.Nodes), 2)
	// Synthesis call + expansion call are both charged to ExpandCalls and ExpandUSD.
	assert.GreaterOrEqual(t, res.Cost.ExpandCalls, 2)
	assert.Greater(t, res.Cost.ExpandUSD, 0.0)
	assert.GreaterOrEqual(t, res.Cost.TotalUSD, res.Cost.ExpandUSD)
}

func TestSiftEvalHarnessNamedAndSkillTargets(t *testing.T) {
	t.Run("named eval with failures canceled ctx and errors", func(t *testing.T) {
		w, _ := remoteRepos(t)
		ctx := context.Background()
		commitIn(t, w.Dir(), ".agents/AGENTS.md", "# Base\n", "base agents", false)
		writeEval(t, w, "exact4", "| ID | Prompt | Output | Output type |\n|-|-|-|-|\n"+
			"| c1 | q1 | yes | Exact |\n| c2 | q2 | yes | Exact |\n| c3 | q3 | yes | Exact |\n| c4 | q4 | no | Exact |\n")

		w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
			return runtime.NewMockLLM(ref, text("yes"), text("yes"), text("yes"), text("yes"), text("yes"), text("yes"), text("yes"), text("yes")), nil
		}
		loaded, _, err := w.eval("exact4")
		require.NoError(t, err)

		out, err := w.siftEvalHarnessNode(ctx, sift.Node{ID: 0}, "claude-haiku-4-5", loaded, "", 2)
		require.NoError(t, err)
		assert.True(t, out.Passed)
		assert.Len(t, out.RawScores, 2)
		assert.NotEmpty(t, out.FailureText)

		cctx, cancel := context.WithCancel(ctx)
		cancel()
		outCanceled, err := w.siftEvalHarnessNode(cctx, sift.Node{ID: 0}, "claude-haiku-4-5", loaded, "", 2)
		require.NoError(t, err)
		assert.False(t, outCanceled.Passed)

		wt, err := w.siftCreateWorktree("HEAD")
		require.NoError(t, err)
		defer w.siftRemoveWorktree(wt.Path, true)
		w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
			return nil, errors.New("coding model unavailable")
		}
		_, err = w.siftEvalHarnessNode(ctx, sift.Node{ID: 1, Worktree: wt.Path}, "claude-haiku-4-5", loaded, "", 1)
		assert.ErrorContains(t, err, "coding model unavailable")

		badEval := evals.Eval{Name: "emb", Near: evals.Embedding, Cases: []evals.Case{{ID: "a", Prompt: "p", Output: "o"}}}
		_, err = w.siftEvalHarnessNode(ctx, sift.Node{ID: 0}, "claude-haiku-4-5", badEval, "", 1)
		assert.Error(t, err)
	})

	t.Run("skill target evaluation and error paths", func(t *testing.T) {
		w, _ := remoteRepos(t)
		ctx := context.Background()
		dir := w.Dir()

		noScDir := filepath.Join(dir, ".agents", "skills", "empty-sk")
		require.NoError(t, os.MkdirAll(noScDir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(noScDir, "SKILL.md"), []byte("---\nname: empty-sk\ndescription: Empty\n---\nBody.\n"), 0o644))
		commitIn(t, dir, ".agents/skills/greet-sk/SKILL.md", "---\nname: greet-sk\ndescription: Greets\n---\nSay hello.\n", "add greet skill", false)
		commitIn(t, dir, ".agents/skills/greet-sk/scenarios/basic.md", "---\nprompt: greet me\nexecutes: false\n---\nhello\n", "add greet scenario", false)
		w.reloadSkills()

		w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
			return runtime.NewMockLLM(ref, text(`{"score": 0.95, "reason": "matched"}`)), nil
		}

		_, err := w.siftEvalHarnessNode(ctx, sift.Node{ID: 0}, "claude-haiku-4-5", evals.Eval{}, "no-such-skill", 1)
		assert.ErrorIs(t, err, api.ErrUnknownEval)
		_, err = w.siftEvalHarnessNode(ctx, sift.Node{ID: 0}, "claude-haiku-4-5", evals.Eval{}, "empty-sk", 1)
		assert.ErrorIs(t, err, api.ErrEvalNotRunnable)

		wt, err := w.siftCreateWorktree("HEAD")
		require.NoError(t, err)
		defer w.siftRemoveWorktree(wt.Path, true)
		out, err := w.siftEvalHarnessNode(ctx, sift.Node{ID: 1, Worktree: wt.Path}, "claude-haiku-4-5", evals.Eval{}, "greet-sk", 1)
		require.NoError(t, err)
		assert.True(t, out.Passed)
		assert.Len(t, out.RawScores, 1)
	})
}

func TestSiftStopSelfImprove(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()

	stopped, err := w.StopSelfImprove(ctx, "")
	require.NoError(t, err)
	assert.Equal(t, string(sift.StatusStopped), stopped.Status)
	_, err = w.GetSelfImproveDiff(ctx, "", -1)
	assert.ErrorContains(t, err, "no SIFT runs found")

	var canceled1, canceled2 atomic.Bool
	w.siftMu.Lock()
	w.siftRuns = map[string]context.CancelFunc{
		"si-active-1": func() { canceled1.Store(true) },
		"si-active-2": func() { canceled2.Store(true) },
	}
	w.siftMu.Unlock()
	_, err = w.StopSelfImprove(ctx, "si-active-1")
	require.NoError(t, err)
	assert.True(t, canceled1.Load())
	assert.False(t, canceled2.Load())
	_, err = w.StopSelfImprove(ctx, "")
	require.NoError(t, err)
	assert.True(t, canceled2.Load())

	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return nil, errors.New("no model")
	}
	_, _, err = w.siftAsk(ctx, "claude-opus-5", "sys", "usr")
	assert.ErrorContains(t, err, "no model")
}

func TestSiftListDiffAndApplyErrors(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, ".agents/rules/keep.md", "keep\n", "add keep", false)
	commitIn(t, dir, ".agents/rules/drop.md", "drop\n", "add drop", false)
	commitIn(t, dir, "outside.txt", "orig\n", "add outside", false)

	wtDel, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(wtDel.Path, ".agents", "rules", "drop.md")))
	_, err = gitOutput(ctx, wtDel.Path, "add", "-A")
	require.NoError(t, err)
	_, err = gitOutput(ctx, wtDel.Path, "-c", "user.name=Test", "-c", "user.email=t@t", "commit", "-m", "delete drop")
	require.NoError(t, err)

	wtBad, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	commitIn(t, wtBad.Path, "outside.txt", "hacked\n", "edit outside", false)

	now := time.Now().UTC()
	cp1 := sift.Checkpoint{
		RunID: "si-run-1", Workspace: dir, Target: "habits", Mode: sift.ModeHarness,
		Status: sift.StatusCompleted, AllowPaths: config.DefaultSelfImproveAllowPaths, BestNodeID: 1,
		CreatedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
		Nodes: []sift.Node{
			{ID: 0, ParentID: -1, Summary: "root"},
			{ID: 1, ParentID: 0, Branch: wtDel.Branch, Worktree: wtDel.Path, Summary: "remove obsolete rule"},
			{ID: 2, ParentID: 0, Branch: wtBad.Branch, Worktree: wtBad.Path, Summary: "bad path"},
			{ID: 3, ParentID: 0, Branch: "nonexistent-branch-xyz", Summary: "broken branch"},
		},
	}
	cp2 := sift.Checkpoint{
		RunID: "si-run-2", Workspace: dir, Target: "habits", Mode: sift.ModeHarness,
		Status: sift.StatusCompleted, AllowPaths: config.DefaultSelfImproveAllowPaths, BestNodeID: 0,
		CreatedAt: now, UpdatedAt: now, Nodes: []sift.Node{{ID: 0, ParentID: -1, Summary: "root only"}},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp1))
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp2))

	limited, err := w.ListSelfImproveRuns(ctx, 1)
	require.NoError(t, err)
	require.Len(t, limited, 1)

	gotStop, err := w.StopSelfImprove(ctx, "si-run-1")
	require.NoError(t, err)
	assert.Equal(t, "si-run-1", gotStop.RunID)
	gotLatest, err := w.StopSelfImprove(ctx, "")
	require.NoError(t, err)
	assert.NotEmpty(t, gotLatest.RunID)

	rootDiff, err := w.GetSelfImproveDiff(ctx, "", 0)
	require.NoError(t, err)
	assert.Empty(t, rootDiff.Diff)
	_, err = w.GetSelfImproveDiff(ctx, "si-run-missing", 0)
	assert.Error(t, err)
	_, err = w.GetSelfImproveDiff(ctx, "si-run-1", 99)
	assert.ErrorContains(t, err, "node 99 not found")
	_, err = w.GetSelfImproveDiff(ctx, "si-run-1", 3)
	assert.ErrorContains(t, err, "git diff")

	_, err = w.ApplySelfImproveNode(ctx, "si-run-missing", 1)
	assert.Error(t, err)
	_, err = w.ApplySelfImproveNode(ctx, "si-run-1", 0)
	assert.ErrorContains(t, err, "no candidate branch")
	_, err = w.ApplySelfImproveNode(ctx, "si-run-1", 3)
	assert.ErrorContains(t, err, "diffing")
	_, err = w.ApplySelfImproveNode(ctx, "si-run-1", 2)
	assert.Error(t, err)

	applied, err := w.ApplySelfImproveNode(ctx, "si-run-1", 1)
	require.NoError(t, err)
	assert.Equal(t, []string{".agents/rules/drop.md"}, applied.ChangedFiles)
	assert.NoFileExists(t, filepath.Join(dir, ".agents", "rules", "drop.md"))
}

func TestSiftApplySymlinkRejectionAndGitShowErrors(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, ".agents/rules/keep.md", "keep\n", "add keep", false)

	// 1. Reject git symlink (mode 120000) in worktree before commit and in gitCommitPaths.
	wtSym, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	defer w.siftRemoveWorktree(wtSym.Path, true)
	linkPath := filepath.Join(wtSym.Path, ".agents", "rules", "evil.md")
	require.NoError(t, os.Symlink("/etc/hosts", linkPath))

	_, _, err = w.validateAndCommitCandidate(ctx, wtSym.Path, sift.ModeHarness, config.DefaultSelfImproveAllowPaths, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "120000")

	err = gitCommitPaths(ctx, wtSym.Path, []string{".agents/rules/evil.md"}, "try symlink")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "120000")

	// Commit the symlink directly with raw git so ApplySelfImproveNode rejects mode 120000 via git diff --raw.
	_, err = gitOutput(ctx, wtSym.Path, "-c", "user.name=Test", "-c", "user.email=t@t", "commit", "-m", "force symlink")
	require.NoError(t, err)
	cp := sift.Checkpoint{
		RunID: "si-sym", Workspace: dir, Target: "habits", Mode: sift.ModeHarness,
		Status: sift.StatusCompleted, AllowPaths: config.DefaultSelfImproveAllowPaths, BestNodeID: 1,
		Nodes: []sift.Node{
			{ID: 0, ParentID: -1, Summary: "root"},
			{ID: 1, ParentID: 0, Branch: wtSym.Branch, Worktree: wtSym.Path, Summary: "symlink"},
		},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp))
	_, err = w.ApplySelfImproveNode(ctx, "si-sym", 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "120000")

	// 2. Reject workspace symlink escape in ApplySelfImproveNode via filepath.EvalSymlinks.
	outsideDir := t.TempDir()
	wtEscape, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	defer w.siftRemoveWorktree(wtEscape.Path, true)
	commitIn(t, wtEscape.Path, ".agents/rules/esc/out.md", "pwned\n", "nested rule", false)
	require.NoError(t, os.Symlink(outsideDir, filepath.Join(dir, ".agents", "rules", "esc")))

	cpEsc := sift.Checkpoint{
		RunID: "si-esc", Workspace: dir, Target: "habits", Mode: sift.ModeHarness,
		Status: sift.StatusCompleted, AllowPaths: config.DefaultSelfImproveAllowPaths, BestNodeID: 1,
		Nodes: []sift.Node{{ID: 0, ParentID: -1}, {ID: 1, ParentID: 0, Branch: wtEscape.Branch, Worktree: wtEscape.Path}},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cpEsc))
	_, err = w.ApplySelfImproveNode(ctx, "si-esc", 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "symlink")
	assert.NoFileExists(t, filepath.Join(outsideDir, "out.md"))

	// 3. Non-deletion git show error must NOT delete existing destination file.
	keepPath := filepath.Join(dir, ".agents", "rules", "keep.md")
	err = applyBranchFiles(ctx, dir, wtEscape.Branch, []string{".agents/rules/keep.md"}, map[string]bool{},
		func(context.Context, string, string) ([]byte, error) {
			return nil, errors.New("git show failed")
		})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "git show failed")
	assert.Equal(t, "keep\n", read(t, dir, ".agents/rules/keep.md"))
	assert.FileExists(t, keepPath)

	// 4. resolveSafeApplyPath, gitRejectWorktreeSymlinks, and applyBranchFiles edge cases.
	_, err = resolveSafeApplyPath(filepath.Join(dir, "missing-root"), ".agents/AGENTS.md")
	assert.Error(t, err)
	_, err = resolveSafeApplyPath(dir, "../escape.md")
	assert.Error(t, err)
	newNested, err := resolveSafeApplyPath(dir, ".agents/rules/newdir/new.md")
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(newNested, filepath.Join(".agents", "rules", "newdir", "new.md")))
	require.NoError(t, gitRejectWorktreeSymlinks(dir, []string{".agents/rules/deleted-file.md"}))
	assert.False(t, isWithinDir(dir, filepath.Dir(dir)))
}

func TestSiftExpandAndCodeEvalHelpers(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, "app.txt", "baseline\n", "base app", false)
	w.setSettings(func(c *config.Config) { c.Sandbox.Shell = "off" })

	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "rules", "nested"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "agents"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ".agents", "commands"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "AGENTS.md"), []byte("agents"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "EXPERIENCE.md"), []byte("exp"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "rules", "r1.md"), []byte("rule1"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "rules", "skip.txt"), []byte("ignored"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "agents", "a1.md"), []byte("agent1"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".agents", "commands", "c1.md"), []byte("cmd1"), 0o644))
	snap := w.collectPromptSnapshotFiles()
	assert.Equal(t, "agents", snap[".agents/AGENTS.md"])
	assert.Equal(t, "rule1", snap[".agents/rules/r1.md"])
	assert.NotContains(t, snap, ".agents/rules/skip.txt")

	w.siftRemoveWorktree("", true)

	_, err := w.siftExpandNode(ctx, sift.ModeCode, "bench", sift.Settings{ExpandModel: "m"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0, Branch: "no-such-branch"}, "")
	assert.Error(t, err)

	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return nil, errors.New("expand llm err")
	}
	_, err = w.siftExpandNode(ctx, sift.ModeCode, "bench", sift.Settings{ExpandModel: "m"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0}, "")
	assert.ErrorContains(t, err, "expand llm err")

	w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
		return runtime.NewMockLLM(ref, text("I did nothing")), nil
	}
	_, err = w.siftExpandNode(ctx, sift.ModeCode, "bench", sift.Settings{ExpandModel: "m"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0}, "")
	assert.Error(t, err)

	cmdCall := &genai.Content{
		Role:  genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "run_shell_command", Args: map[string]any{"command": "echo hi"}}}},
	}
	editCall := &genai.Content{
		Role:  genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "create_file", Args: map[string]any{"path": "app.txt", "content": "v2\n", "overwrite": true}}}},
	}
	w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
		return runtime.NewMockLLM(ref, cmdCall, editCall, text("   ")), nil
	}
	patch, err := w.siftExpandNode(ctx, sift.ModeCode, "bench", sift.Settings{ExpandModel: "m"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0}, "some failure")
	require.NoError(t, err)
	assert.Equal(t, "edited app.txt", patch.Summary)
	w.siftRemoveWorktree(patch.Worktree, true)

	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = w.siftExpandNode(cctx, sift.ModeCode, "bench", sift.Settings{ExpandModel: "m"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0}, "")
	assert.Error(t, err)

	badScore, err := w.siftEvalCodeCmd(ctx, sift.Node{Worktree: dir}, "echo not-json", "json", time.Minute)
	require.NoError(t, err)
	assert.False(t, badScore.Passed)

	longFail, err := w.siftEvalCodeCmd(ctx, sift.Node{Worktree: dir}, `python3 -c 'print("x"*3000)' && exit 1`, "exit", time.Minute)
	require.NoError(t, err)
	assert.Len(t, longFail.FailureText, 2500)

	runErrOut, err := w.siftEvalCodeCmd(cctx, sift.Node{Worktree: dir}, "echo hi", "exit", time.Minute)
	require.NoError(t, err)
	assert.False(t, runErrOut.Passed)
}

func TestSiftGitPromptAndSummaryHelpers(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, "app.txt", "baseline\n", "base app", false)

	prompt := buildSiftExpandPrompt(
		sift.ModeHarness, "habits", []string{".agents/**"},
		sift.HabitProfile{Stack: []string{"go"}, Experience: "Use Bazel"},
		sift.SkillRubric{Skills: []string{"go"}, Summary: "### Skill: go\nCheck errors"},
		sift.Node{ID: 1, Accuracy: 0.75}, "case H-01 failed",
	)
	assert.Contains(t, prompt, "Workspace Habit Profile:")
	assert.Contains(t, prompt, "Active Code-Review & Stack Skill Rubrics:")
	assert.Contains(t, prompt, "Parent Evaluation Failures / Traces:")

	_, err := gitOutput(ctx, dir, "not-a-git-subcommand")
	assert.Error(t, err)
	_, err = gitChangedPaths(ctx, t.TempDir())
	assert.Error(t, err)
	_, _, err = w.validateAndCommitCandidate(ctx, t.TempDir(), sift.ModeHarness, config.DefaultSelfImproveAllowPaths, 0)
	assert.Error(t, err)
	var u api.Usage
	var fb strings.Builder
	assert.Zero(t, accumulateSiftTrialResults(nil, true, &u, &fb))
	err = gitCommitPaths(ctx, dir, []string{"does-not-exist.txt"}, "fail")
	assert.Error(t, err)

	// applyBranchFiles remove error on non-empty directory & write error over directory & ENOTDIR stat error.
	nonEmptyDir := filepath.Join(dir, ".agents", "rules", "nonempty")
	require.NoError(t, os.MkdirAll(nonEmptyDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(nonEmptyDir, "child.txt"), []byte("x"), 0o644))
	err = applyBranchFiles(ctx, dir, "HEAD", []string{".agents/rules/nonempty"}, map[string]bool{".agents/rules/nonempty": true}, gitShowFile)
	assert.Error(t, err)
	err = applyBranchFiles(ctx, dir, "HEAD", []string{".agents/rules/nonempty"}, map[string]bool{}, func(context.Context, string, string) ([]byte, error) {
		return []byte("data"), nil
	})
	assert.Error(t, err)
	_, err = resolveSafeApplyPath(dir, "app.txt/sub")
	assert.Error(t, err)

	wtRen, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	defer w.siftRemoveWorktree(wtRen.Path, true)
	require.NoError(t, exec.CommandContext(ctx, "git", "-C", wtRen.Path, "mv", "app.txt", "app_renamed.txt").Run())
	changed, err := gitChangedPaths(ctx, wtRen.Path)
	require.NoError(t, err)
	assert.Contains(t, changed, "app_renamed.txt")

	summaryCases := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty", in: "", want: ""},
		{name: "whitespace only", in: "   \n\t  \n", want: ""},
		{name: "short first line", in: "\n  First line  \nSecond line", want: "First line"},
		{name: "long line truncated", in: strings.Repeat("a", 160), want: strings.Repeat("a", 140) + "..."},
	}
	for _, tc := range summaryCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, firstSummaryLine(tc.in))
		})
	}
}

// TestSiftGetRunAndSynthesisCancelCheckpoint proves SIFTU-01 checkpoint lookup
// and SIFTU-02/SIFTU-03 synthesizing phase + stopped checkpoint persistence on
// cancellation.
func TestSiftGetRunAndSynthesisCancelCheckpoint(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	commitIn(t, w.Dir(), ".agents/AGENTS.md", "# Base\n", "base agents", false)

	w.setSettings(func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
		c.SelfImprove.Enabled = true
		c.SelfImprove.CodingModel = "claude-haiku-4-5"
		c.SelfImprove.ExpandModel = "claude-sonnet-5"
		c.SelfImprove.JudgeModel = "claude-opus-5"
	})

	_, found, err := w.GetSelfImproveRun(ctx, "")
	require.NoError(t, err)
	assert.False(t, found)
	_, found, err = w.GetSelfImproveRun(ctx, "si-missing")
	require.NoError(t, err)
	assert.False(t, found)

	runCtx, cancel := context.WithCancel(ctx)
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		cancel()
		return nil, context.Canceled
	}
	var sawSynth string
	res, err := w.StartSelfImprove(runCtx, api.SelfImproveStartRequest{
		Target: "habits",
		Mode:   sift.ModeHarness,
	}, func(u api.SelfImproveRun) {
		if u.Progress != nil && u.Progress.Phase == sift.ProgressSynthesizing {
			sawSynth = u.RunID
		}
	})
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotEmpty(t, sawSynth)
	assert.Equal(t, sawSynth, res.RunID)
	assert.Equal(t, string(sift.StatusStopped), res.Status)

	loaded, found, err := w.GetSelfImproveRun(ctx, sawSynth)
	require.NoError(t, err)
	require.True(t, found)
	assert.Equal(t, sawSynth, loaded.RunID)
	assert.Equal(t, string(sift.StatusStopped), loaded.Status)
	require.NotNil(t, loaded.Progress)
	assert.Equal(t, sift.ProgressStopped, loaded.Progress.Phase)
}

func TestSiftParallelEvalTrialOrderingAndConcurrency(t *testing.T) {
	trackPeak := func(cur, peak *atomic.Int32) func() {
		n := cur.Add(1)
		for {
			prev := peak.Load()
			if n <= prev || peak.CompareAndSwap(prev, n) {
				break
			}
		}
		return func() { cur.Add(-1) }
	}
	firstPromptLine := func(req *model.LLMRequest) string {
		if req == nil {
			return ""
		}
		for i := len(req.Contents) - 1; i >= 0; i-- {
			for _, p := range req.Contents[i].Parts {
				if p.Text != "" {
					s := strings.TrimSpace(p.Text)
					if idx := strings.IndexByte(s, '\n'); idx >= 0 {
						s = strings.TrimSpace(s[:idx])
					}
					return s
				}
			}
		}
		return ""
	}

	t.Run("runSiftHarnessTrial executes concurrently with deterministic order", func(t *testing.T) {
		w, _ := remoteRepos(t)
		ctx := context.Background()
		writeEval(t, w, "exact6", "| ID | Prompt | Output | Output type |\n|-|-|-|-|\n"+
			"| c1 | token-1 | token-1 | Exact |\n"+
			"| c2 | token-2 | token-2 | Exact |\n"+
			"| c3 | token-3 | token-3 | Exact |\n"+
			"| c4 | token-4 | token-4 | Exact |\n"+
			"| c5 | token-5 | token-5 | Exact |\n"+
			"| c6 | token-6 | mismatch | Exact |\n")
		loaded, _, err := w.eval("exact6")
		require.NoError(t, err)

		var inFlight, peak, entered atomic.Int32
		twoActive := make(chan struct{})
		var once sync.Once
		llm := &routingLLM{
			name: "concurrent-exact",
			onReq: func(req *model.LLMRequest) string {
				done := trackPeak(&inFlight, &peak)
				defer done()
				if entered.Add(1) >= 2 {
					once.Do(func() { close(twoActive) })
				}
				select {
				case <-twoActive:
				case <-time.After(2 * time.Second):
				}
				return firstPromptLine(req)
			},
		}
		require.NoError(t, w.engine.SetModel(ctx, llm))

		results, err := w.runSiftHarnessTrial(ctx, w, loaded, "")
		require.NoError(t, err)
		require.Len(t, results, 6)
		wantIDs := []string{"c1", "c2", "c3", "c4", "c5", "c6"}
		wantStatus := []string{api.EvalPass, api.EvalPass, api.EvalPass, api.EvalPass, api.EvalPass, api.EvalFail}
		for i := range wantIDs {
			assert.Equal(t, wantIDs[i], results[i].Case)
			assert.Equal(t, wantStatus[i], results[i].Status)
		}
		assert.GreaterOrEqual(t, int(peak.Load()), 2, "eval cases should run concurrently")
		assert.LessOrEqual(t, int(peak.Load()), siftEvalCaseConcurrency)
		assert.Empty(t, runSiftEvalTasks(0, nil))
	})

	t.Run("runSiftSkillTrial executes scenarios and covering evals concurrently in order", func(t *testing.T) {
		w, _ := remoteRepos(t)
		ctx := context.Background()
		dir := w.Dir()

		commitIn(t, dir, ".agents/skills/par-sk/SKILL.md", "---\nname: par-sk\ndescription: Parallel test skill\n---\nEcho.\n", "add skill", false)
		commitIn(t, dir, ".agents/skills/par-sk/scenarios/s1.md", "---\nprompt: sc-1\nexecutes: false\n---\nok\n", "s1", false)
		commitIn(t, dir, ".agents/skills/par-sk/scenarios/s2.md", "---\nprompt: sc-2\nexecutes: false\n---\nok\n", "s2", false)
		commitIn(t, dir, ".agents/skills/par-sk/scenarios/s3.md", "---\nprompt: sc-3\nexecutes: false\n---\nok\n", "s3", false)
		writeEval(t, w, "par-cov", "---\nskills: [par-sk]\n---\n| ID | Prompt | Output | Output type |\n|-|-|-|-|\n"+
			"| e1 | ev-1 | ev-1 | Exact |\n"+
			"| e2 | ev-2 | ev-2 | Exact |\n"+
			"| e3 | ev-3 | ev-3 | Exact |\n")
		w.reloadSkills()

		var inFlight, peak, entered atomic.Int32
		twoActive := make(chan struct{})
		var once sync.Once
		llm := &routingLLM{
			name: "concurrent-skill",
			onReq: func(req *model.LLMRequest) string {
				done := trackPeak(&inFlight, &peak)
				defer done()
				if entered.Add(1) >= 2 {
					once.Do(func() { close(twoActive) })
				}
				select {
				case <-twoActive:
				case <-time.After(2 * time.Second):
				}
				return firstPromptLine(req)
			},
		}
		require.NoError(t, w.engine.SetModel(ctx, llm))
		w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
			return runtime.NewMockLLM(ref, text(`{"score": 0.95, "reason": "matched"}`)), nil
		}

		results, err := w.runSiftSkillTrial(ctx, w, "par-sk")
		require.NoError(t, err)
		require.Len(t, results, 6)
		assert.Equal(t, []string{"s1", "s2", "s3", "e1", "e2", "e3"}, []string{
			results[0].Case, results[1].Case, results[2].Case,
			results[3].Case, results[4].Case, results[5].Case,
		})
		for _, r := range results {
			assert.Equal(t, api.EvalPass, r.Status, "case %s: %s", r.Case, r.Reason)
		}
		assert.GreaterOrEqual(t, int(peak.Load()), 2, "skill scenarios and covering cases should run concurrently")
		assert.LessOrEqual(t, int(peak.Load()), siftEvalCaseConcurrency)
	})
}

func TestSiftCandidatePermissionsAndExternalDirs(t *testing.T) {
	ctx := context.Background()
	w, _ := remoteRepos(t)

	extRO := t.TempDir()
	extRW := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(extRO, "ref.txt"), []byte("external-ref-ok"), 0o644))

	// Configure live external directories and an ask rule on writes.
	nextCfg := *w.siftConfig()
	nextCfg.Sandbox.ReadOnlyPaths = []string{extRO}
	nextCfg.Sandbox.AllowedPaths = []string{extRW}
	require.NoError(t, w.ReloadExternalDirs(&nextCfg))

	w.setSettings(func(c *config.Config) {
		c.Permissions.Ask = []string{"write(*)"}
		c.ProjectPermissions.Ask = []string{"edit(*)"}
	})
	w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
		return runtime.NewMockLLM(ref, text("ok")), nil
	}

	wt, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	defer w.siftRemoveWorktree(wt.Path, true)

	candWS, err := w.openSiftCandidateWorkspace(ctx, wt.Path, "test-model", string(api.ModeAcceptEdits))
	require.NoError(t, err)
	defer candWS.Close()

	// Candidate workspace retains external roots and adds w.Dir() as read-only,
	// while stripping interactive ask rules.
	canon := func(p string) string {
		if r, e := filepath.EvalSymlinks(p); e == nil {
			return r
		}
		return p
	}
	candExt := candWS.ExternalRoots()
	extDirs := make([]string, len(candExt))
	for i, r := range candExt {
		extDirs[i] = r.Dir
	}
	assert.Contains(t, extDirs, canon(extRO))
	assert.Contains(t, extDirs, canon(extRW))
	assert.Contains(t, extDirs, canon(w.Dir()))
	assert.NoError(t, candWS.tools.Hooks().Approve(ctx, api.ApprovalRequest{
		Tool: "create_file", Kind: api.ActionWrite, Detail: "test.txt",
	}))

	// siftExpandAgent avoids plan-mode agents.
	commitIn(t, w.Dir(), ".agents/agents/planner-ro.md", "---\nname: planner-ro\ndescription: Read only\npermission_mode: plan\n---\nPlan.\n", "add plan agent", false)
	w.RefreshAgents(ctx)
	prevAgent := w.engine.ActiveAgent()
	require.NoError(t, w.engine.SetActiveAgent(ctx, "planner-ro"))
	assert.Equal(t, "", w.siftExpandAgent())
	if prevAgent != "" {
		_ = w.engine.SetActiveAgent(ctx, prevAgent)
	}

	// siftEvalCodeCmd can read external ReadOnlyPaths and write external AllowedPaths.
	targetOut := filepath.Join(extRW, "out.txt")
	cmd := fmt.Sprintf("cat %q > %q && echo 1.0", filepath.Join(extRO, "ref.txt"), targetOut)
	out, err := w.siftEvalCodeCmd(ctx, sift.Node{ID: 1, Worktree: wt.Path}, cmd, "auto", 15*time.Second)
	require.NoError(t, err)
	assert.True(t, out.Passed, "summary=%s failure=%s", out.Summary, out.FailureText)
	assert.Equal(t, 1.0, out.Score)
	written, err := os.ReadFile(targetOut)
	require.NoError(t, err)
	assert.Equal(t, "external-ref-ok", strings.TrimSpace(string(written)))

	// collectTargetArtifactFiles finds skills stored outside w.Dir() (e.g. ~/.blitz or external dirs).
	extSkillRoot := t.TempDir()
	extSkillDir := filepath.Join(extSkillRoot, "ext-skill")
	require.NoError(t, os.MkdirAll(extSkillDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(extSkillDir, "SKILL.md"), []byte("---\nname: ext-skill\ndescription: External skill\n---\nUse external ref.\n"), 0o644))
	require.NoError(t, w.skills.ReplaceExternalDirs(nil, []string{extSkillRoot}))
	files := w.collectTargetArtifactFiles(w.Dir(), sift.ArtifactTarget{Raw: "skill:ext-skill", Kind: sift.KindSkill, Name: "ext-skill"})
	assert.NotEmpty(t, files)
}

func TestSiftRetainsAdmittedBranchesAfterCleanupAndFriendlyMissingDiff(t *testing.T) {
	ctx := context.Background()
	w, _ := remoteRepos(t)

	wt1, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(wt1.Path, ".agents"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wt1.Path, ".agents", "AGENTS.md"), []byte("# node 1\n"), 0o644))
	require.NoError(t, gitCommitPaths(ctx, wt1.Path, []string{".agents/AGENTS.md"}, "node 1"))

	wt2, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(wt2.Path, ".agents"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wt2.Path, ".agents", "AGENTS.md"), []byte("# node 2\n"), 0o644))
	require.NoError(t, gitCommitPaths(ctx, wt2.Path, []string{".agents/AGENTS.md"}, "node 2"))

	cp := sift.Checkpoint{
		RunID:      "si-retain-branches",
		Workspace:  w.Dir(),
		Target:     "habits",
		Mode:       sift.ModeHarness,
		Status:     sift.StatusCompleted,
		AllowPaths: config.DefaultSelfImproveAllowPaths,
		BestNodeID: 1,
		Nodes: []sift.Node{
			{ID: 0, ParentID: -1, Summary: "root"},
			{ID: 1, ParentID: 0, Branch: wt1.Branch, Worktree: wt1.Path, Summary: "winner"},
			{ID: 2, ParentID: 0, Branch: wt2.Branch, Worktree: wt2.Path, Summary: "runner-up"},
			{ID: 3, ParentID: 0, Branch: "blitz/si-pruned-123", Summary: "pruned"},
		},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp))

	// Removing worktree with deleteBranch=false (as CleanupNode does for admitted nodes)
	// removes disk checkout while preserving diff inspection for runner-up node 2.
	w.siftRemoveWorktree(wt2.Path, false)
	assert.NoDirExists(t, wt2.Path)

	diff2, err := w.GetSelfImproveDiff(ctx, cp.RunID, 2)
	require.NoError(t, err)
	assert.Contains(t, diff2.Diff, "+# node 2")

	// Pruned/missing branch yields a friendly message instead of raw git exit 128.
	_, err = w.GetSelfImproveDiff(ctx, cp.RunID, 3)
	assert.ErrorContains(t, err, "was already cleaned up")

	// Applying node 1 removes non-applied branch wt2.Branch even though wt2.Path was already gone.
	_, err = w.ApplySelfImproveNode(ctx, cp.RunID, 1)
	require.NoError(t, err)
	_, err = w.GetSelfImproveDiff(ctx, cp.RunID, 2)
	assert.ErrorContains(t, err, "was already cleaned up")
}

func TestSiftDiffAndApplyIgnoreSubsequentHeadCommits(t *testing.T) {
	ctx := context.Background()
	w, _ := remoteRepos(t)

	wt, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(wt.Path, ".agents", "agents"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(wt.Path, ".agents", "agents", "my-agent.md"), []byte("---\nname: my-agent\ndescription: Improved\n---\nUpdated.\n"), 0o644))
	require.NoError(t, gitCommitPaths(ctx, wt.Path, []string{".agents/agents/my-agent.md"}, "improve my-agent"))

	// Advance HEAD in the main workspace with an unrelated commit after wt branched.
	commitIn(t, w.Dir(), "unrelated.txt", "newer commit on HEAD\n", "unrelated commit", false)

	cp := sift.Checkpoint{
		RunID:      "si-head-moved",
		Workspace:  w.Dir(),
		Target:     "agent:my-agent",
		Mode:       sift.ModeHarness,
		Status:     sift.StatusCompleted,
		AllowPaths: []string{".agents/agents/my-agent.md"},
		BestNodeID: 1,
		Nodes: []sift.Node{
			{ID: 0, ParentID: -1, Summary: "root"},
			{ID: 1, ParentID: 0, Branch: wt.Branch, Worktree: wt.Path, Summary: "improve my-agent", ChangedFiles: []string{".agents/agents/my-agent.md"}},
		},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp))

	diff, err := w.GetSelfImproveDiff(ctx, cp.RunID, 1)
	require.NoError(t, err)
	assert.Contains(t, diff.Diff, ".agents/agents/my-agent.md")
	assert.NotContains(t, diff.Diff, "unrelated.txt")

	applied, err := w.ApplySelfImproveNode(ctx, cp.RunID, 1)
	require.NoError(t, err)
	assert.Equal(t, []string{".agents/agents/my-agent.md"}, applied.ChangedFiles)
	assert.FileExists(t, filepath.Join(w.Dir(), "unrelated.txt"))
	assert.FileExists(t, filepath.Join(w.Dir(), ".agents", "agents", "my-agent.md"))
}

func TestSiftDeleteSelfImproveRun(t *testing.T) {
	ctx := context.Background()

	t.Run("cleans up worktrees, candidate branches, and checkpoint", func(t *testing.T) {
		w, _ := remoteRepos(t)

		wtActive, err := w.siftCreateWorktree("HEAD")
		require.NoError(t, err)
		wtRemoved, err := w.siftCreateWorktree("HEAD")
		require.NoError(t, err)
		// Simulate CleanupNode removing the worktree checkout while retaining the branch.
		w.siftRemoveWorktree(wtRemoved.Path, false)
		assert.NoDirExists(t, wtRemoved.Path)

		// Also create a sift/<runID>/* branch and a non-SIFT branch that must be preserved.
		runID := "si-delete-full"
		siftBranch := "sift/" + runID + "/cand-1"
		_, err = gitOutput(ctx, w.Dir(), "branch", siftBranch, "HEAD")
		require.NoError(t, err)
		_, err = gitOutput(ctx, w.Dir(), "branch", "feature/keep-me", "HEAD")
		require.NoError(t, err)

		cp := sift.Checkpoint{
			RunID:     runID,
			Workspace: w.Dir(),
			Target:    "habits",
			Mode:      sift.ModeHarness,
			Status:    sift.StatusCompleted,
			Nodes: []sift.Node{
				{ID: 0, ParentID: -1, Summary: "root"},
				{ID: 1, ParentID: 0, Branch: wtActive.Branch, Worktree: wtActive.Path, Summary: "active wt"},
				{ID: 2, ParentID: 0, Branch: wtRemoved.Branch, Worktree: wtRemoved.Path, Summary: "retained branch"},
				{ID: 3, ParentID: 0, Branch: "blitz/si-already-gone", Worktree: "/nonexistent/si-already-gone", Summary: "already gone"},
				{ID: 4, ParentID: 0, Branch: "feature/keep-me", Summary: "non-sift branch should not be deleted"},
			},
		}
		require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp))
		require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), sift.Checkpoint{
			RunID: "si-keep-other", Workspace: w.Dir(), Status: sift.StatusCompleted,
		}))

		require.NoError(t, w.DeleteSelfImproveRun(ctx, runID))

		assert.NoDirExists(t, wtActive.Path)
		assert.NoDirExists(t, filepath.Join(w.siftCheckpointDir(), runID))
		for _, gone := range []string{wtActive.Branch, wtRemoved.Branch, siftBranch} {
			_, revErr := gitOutput(ctx, w.Dir(), "rev-parse", "--verify", "--quiet", gone)
			assert.Error(t, revErr, "expected branch %q to be deleted", gone)
		}
		_, keepErr := gitOutput(ctx, w.Dir(), "rev-parse", "--verify", "--quiet", "feature/keep-me")
		assert.NoError(t, keepErr, "unrelated branch must be preserved")

		runs, err := w.ListSelfImproveRuns(ctx, 10)
		require.NoError(t, err)
		require.Len(t, runs, 1)
		assert.Equal(t, "si-keep-other", runs[0].RunID)
	})

	t.Run("deletes run with corrupt checkpoint json", func(t *testing.T) {
		w, _ := remoteRepos(t)
		runDir := filepath.Join(w.siftCheckpointDir(), "si-corrupt")
		require.NoError(t, os.MkdirAll(runDir, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(runDir, "checkpoint.json"), []byte("{bad"), 0o600))

		require.NoError(t, w.DeleteSelfImproveRun(ctx, "si-corrupt"))
		assert.NoDirExists(t, runDir)
	})

	w, _ := remoteRepos(t)
	errCases := []struct {
		name    string
		runID   string
		wantErr error
	}{
		{name: "missing run", runID: "si-missing", wantErr: os.ErrNotExist},
		{name: "empty run id", runID: "", wantErr: sift.ErrInvalidRunID},
		{name: "dotdot traversal", runID: "..", wantErr: sift.ErrInvalidRunID},
		{name: "slash traversal", runID: "../escape", wantErr: sift.ErrInvalidRunID},
		{name: "backslash traversal", runID: `..\escape`, wantErr: sift.ErrInvalidRunID},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			err := w.DeleteSelfImproveRun(ctx, tc.runID)
			require.Error(t, err)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}
