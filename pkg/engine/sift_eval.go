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

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/worktree"
)

func (w *Workspace) siftCheckpointDir() string {
	return filepath.Join(w.StorageDir(), "sift", w.storeID(), "runs")
}

// StartSelfImprove executes a budget-constrained, disaggregated SIFT tree-search
// run over isolated git worktrees and returns the final checkpoint summary
// (Implements: SIFT-03, SIFT-04, SIFT-05, SIFT-10, SIFT-15).
func (w *Workspace) StartSelfImprove(ctx context.Context, req api.SelfImproveStartRequest, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	cfg := w.settings()
	var sess sift.Settings
	if req.SessionID != "" && w.storage != nil {
		if stored, err := w.storage.SelfImprove(req.SessionID); err == nil {
			sess = stored
		}
	}
	settings := apiToSiftSettings(req.Settings).Resolve(w.siftBase())
	if req.Settings.MaxCostUSD == 0 && sess.MaxCostUSD > 0 {
		settings.MaxCostUSD = sess.MaxCostUSD
	}
	if req.Settings.CodingModel == "" && sess.CodingModel != "" {
		settings.CodingModel = sess.CodingModel
	}
	if req.Settings.ExpandModel == "" && sess.ExpandModel != "" {
		settings.ExpandModel = sess.ExpandModel
	}
	if req.Settings.JudgeModel == "" && sess.JudgeModel != "" {
		settings.JudgeModel = sess.JudgeModel
	}
	if req.Settings.FrontierJudgeModel == "" && sess.FrontierJudgeModel != "" {
		settings.FrontierJudgeModel = sess.FrontierJudgeModel
	}
	if req.Settings.MaxNodes == 0 && sess.MaxNodes > 0 {
		settings.MaxNodes = sess.MaxNodes
	}

	rec, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		SessionID: req.SessionID,
		Target:    req.Target,
		Mode:      req.Mode,
		Overrides: siftAPI(settings, w.siftBase()),
	})
	if err != nil {
		return api.SelfImproveRun{}, err
	}
	settings.CodingModel = rec.CodingModel
	settings.ExpandModel = rec.ExpandModel
	settings.JudgeModel = rec.JudgeModel
	settings.FrontierJudgeModel = rec.FrontierJudgeModel

	_, mode, customTarget := w.resolveSelfImproveTarget(req.Target, req.Mode)
	allowPaths := sift.NormalizeAllowPaths(req.AllowPaths)
	easyCmd := strings.TrimSpace(req.EasyCmd)
	evalCmd := strings.TrimSpace(req.EvalCmd)
	scoreFmt := strings.TrimSpace(req.ScoreFormat)
	cmdTimeout := 5 * time.Minute
	if customTarget != nil {
		if len(allowPaths) == 0 {
			allowPaths = sift.NormalizeAllowPaths(customTarget.AllowPaths)
		}
		if easyCmd == "" {
			easyCmd = strings.TrimSpace(customTarget.EasyCmd)
		}
		if evalCmd == "" {
			evalCmd = strings.TrimSpace(customTarget.EvalCmd)
		}
		if scoreFmt == "" {
			scoreFmt = strings.TrimSpace(customTarget.ScoreFormat)
		}
		if d, derr := time.ParseDuration(strings.TrimSpace(customTarget.CmdTimeout)); derr == nil && d > 0 {
			cmdTimeout = d
		}
	}
	if len(allowPaths) == 0 && mode == sift.ModeHarness {
		allowPaths = sift.NormalizeAllowPaths(cfg.SelfImprove.Resolve().AllowPaths)
	}
	if mode == sift.ModeCode {
		if evalCmd == "" {
			return api.SelfImproveRun{}, errors.New("sift code mode requires eval_cmd (configure [self_improve.targets.<name>] or pass eval <cmd>)")
		}
		if len(allowPaths) == 0 {
			return api.SelfImproveRun{}, errors.New("sift code mode requires explicit allow_paths")
		}
	}

	// Refuse unpriced models up-front unless allow_unpriced is set (SIFT-10).
	if !settings.AllowUnpricedModels() {
		if (!rec.CodingPriced && mode == sift.ModeHarness) || !rec.ExpandPriced || !rec.JudgePriced || (settings.FrontierJudgeModel != "" && !rec.FrontierPriced) {
			return api.SelfImproveRun{}, fmt.Errorf("%w; configure [pricing] or set allow_unpriced = true", sift.ErrUnpricedModel)
		}
	}

	runID := "si-" + newRunID()
	runCtx, cancel := context.WithCancel(ctx)
	w.siftMu.Lock()
	if w.siftRuns == nil {
		w.siftRuns = make(map[string]context.CancelFunc)
	}
	w.siftRuns[runID] = cancel
	w.siftMu.Unlock()
	defer func() {
		cancel()
		w.siftMu.Lock()
		delete(w.siftRuns, runID)
		w.siftMu.Unlock()
	}()

	habitProfile := w.buildHabitProfile()

	// Prepare immutable Harness evaluation definition from the base workspace
	// (never from candidate worktrees; SIFT-11).
	var harnessEval evals.Eval
	var skillTarget string
	var synthesizedCases []evals.Case
	if mode == sift.ModeHarness {
		if sk, ok := strings.CutPrefix(rec.Target, api.SkillEvalPrefix); ok {
			skillTarget = sk
			if _, ok := w.skills.Get(sk); !ok {
				return api.SelfImproveRun{}, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, sk)
			}
		} else if rec.Target == "habits" || rec.Target == "prompts" {
			promptFiles := w.collectPromptSnapshotFiles()
			cases, synUsage, synErr := sift.SynthesizeHabitCases(runCtx, w.siftAsk, settings.ExpandModel, habitProfile, promptFiles, 6)
			if synErr != nil {
				return api.SelfImproveRun{}, fmt.Errorf("synthesizing habit consistency cases: %w", synErr)
			}
			_ = synUsage
			synthesizedCases = cases
			harnessEval = evals.Eval{Name: rec.Target, Near: evals.Judge, Cases: cases}
		} else {
			loaded, _, evalErr := w.eval(rec.Target)
			if evalErr != nil {
				return api.SelfImproveRun{}, evalErr
			}
			if loaded.Problem != "" {
				return api.SelfImproveRun{}, fmt.Errorf("%w: %s", api.ErrEvalNotRunnable, loaded.Problem)
			}
			harnessEval = loaded
		}
	}

	baseCfg := cfg.SelfImprove.Resolve()
	orchCfg := sift.RunConfig{
		RunID:             runID,
		Workspace:         w.Dir(),
		Target:            rec.Target,
		Mode:              mode,
		Settings:          settings,
		AllowPaths:        allowPaths,
		CheckpointDir:     w.siftCheckpointDir(),
		BTAlpha:           baseCfg.BTAlpha,
		BTBeta:            baseCfg.BTBeta,
		BTEta:             baseCfg.BTEta,
		BTLambda:          baseCfg.BTLambda,
		ExpandConcurrency: baseCfg.ExpandConcurrency,
		EvalConcurrency:   baseCfg.EvalConcurrency,
		EstExpandUSD:      max(0.01, rec.EstExpandUSD/float64(max(1, settings.MaxNodes-1))),
		EstJudgeUSD:       max(0.005, rec.EstJudgeUSD/float64(max(1, (settings.MaxNodes-1)*max(1, settings.MaxComparisons)))),
		EstEvalUSD:        max(0.01, rec.EstEvalUSD/float64(max(1, settings.MaxNodes))),
		CodingPriced:      rec.CodingPriced,
		ExpandPriced:      rec.ExpandPriced,
		JudgePriced:       rec.JudgePriced,
		FrontierPriced:    rec.FrontierPriced,
	}

	var easyGateFn func(context.Context, sift.Node) (sift.EvalOutcome, error)
	if mode == sift.ModeCode && easyCmd != "" {
		easyGateFn = func(gctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			return w.siftEvalCodeCmd(gctx, node, easyCmd, "exit", cmdTimeout)
		}
	} else if mode == sift.ModeHarness && len(harnessEval.Cases) >= 4 && baseCfg.EasyGateCases > 0 {
		gateCases := min(baseCfg.EasyGateCases, len(harnessEval.Cases))
		easyEval := harnessEval
		easyEval.Cases = slices.Clone(harnessEval.Cases[:gateCases])
		easyGateFn = func(gctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			out, err := w.siftEvalHarnessNode(gctx, node, settings.CodingModel, easyEval, "", 1)
			if err == nil {
				out.Passed = out.Score > 0
			}
			return out, err
		}
	}
	_ = synthesizedCases

	orch := sift.NewOrchestrator(orchCfg, sift.Callbacks{
		Expand: func(ectx context.Context, parent sift.Node, parentFailures string) (sift.CandidatePatch, error) {
			return w.siftExpandNode(ectx, mode, rec.Target, settings, allowPaths, habitProfile, parent, parentFailures)
		},
		EvaluateEasy: easyGateFn,
		EvaluateFull: func(vctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			if mode == sift.ModeCode {
				return w.siftEvalCodeCmd(vctx, node, evalCmd, scoreFmt, cmdTimeout)
			}
			return w.siftEvalHarnessNode(vctx, node, settings.CodingModel, harnessEval, skillTarget, max(1, settings.ConsistencyTrials))
		},
		Judge: func(jctx context.Context, model string, candA, candB map[string]string) (int, string, api.Usage, error) {
			var rubric sift.SkillRubric
			if settings.UseSkillRubricsEnabled() {
				changed := make([]string, 0, len(candA)+len(candB))
				for k := range candA {
					changed = append(changed, k)
				}
				for k := range candB {
					changed = append(changed, k)
				}
				rubric = w.buildSiftSkillRubric(changed)
			}
			return sift.PairwiseJudge(jctx, w.siftAsk, model, mode, habitProfile, rubric, candA, candB)
		},
		CleanupNode: func(node sift.Node) {
			w.siftRemoveWorktree(node.Worktree, true)
		},
		OnProgress: func(cp sift.Checkpoint) {
			if on != nil {
				on(checkpointToAPI(cp))
			}
		},
	})

	res, err := orch.Run(runCtx)
	apiRun := checkpointToAPI(res.Checkpoint)
	if err != nil {
		return apiRun, err
	}
	return apiRun, nil
}

// StopSelfImprove cancels an active SIFT run (or all active runs when runID
// is empty) and returns the latest persisted checkpoint snapshot (Implements: SIFT-16).
func (w *Workspace) StopSelfImprove(_ context.Context, runID string) (api.SelfImproveRun, error) {
	w.siftMu.Lock()
	if runID == "" {
		for _, cancel := range w.siftRuns {
			cancel()
		}
	} else if cancel, ok := w.siftRuns[runID]; ok {
		cancel()
	}
	w.siftMu.Unlock()

	if runID != "" {
		if cp, err := sift.LoadCheckpoint(w.siftCheckpointDir(), runID); err == nil {
			return checkpointToAPI(cp), nil
		}
	}
	list, err := w.ListSelfImproveRuns(context.Background(), 1)
	if err != nil || len(list) == 0 {
		return api.SelfImproveRun{RunID: runID, Status: string(sift.StatusStopped)}, nil
	}
	return list[0], nil
}

// ListSelfImproveRuns lists saved SIFT checkpoints newest first (Implements: SIFT-16).
func (w *Workspace) ListSelfImproveRuns(_ context.Context, limit int) ([]api.SelfImproveRun, error) {
	cps, err := sift.ListCheckpoints(w.siftCheckpointDir())
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(cps) > limit {
		cps = cps[:limit]
	}
	out := make([]api.SelfImproveRun, len(cps))
	for i, cp := range cps {
		out[i] = checkpointToAPI(cp)
	}
	return out, nil
}

// GetSelfImproveDiff returns the unified diff for nodeID in runID against HEAD
// (Implements: SIFT-15, SIFT-16).
func (w *Workspace) GetSelfImproveDiff(ctx context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	cp, nd, err := w.findSiftNode(runID, nodeID)
	if err != nil {
		return api.SelfImproveDiff{}, err
	}
	if nd.Branch == "" {
		return api.SelfImproveDiff{RunID: cp.RunID, NodeID: nd.ID, Summary: nd.Summary}, nil
	}
	diff, err := gitOutput(ctx, w.Dir(), "diff", "HEAD.."+nd.Branch)
	if err != nil {
		return api.SelfImproveDiff{}, fmt.Errorf("git diff %s: %w", nd.Branch, err)
	}
	return api.SelfImproveDiff{
		RunID:        cp.RunID,
		NodeID:       nd.ID,
		Branch:       nd.Branch,
		Summary:      nd.Summary,
		ChangedFiles: slices.Clone(nd.ChangedFiles),
		Diff:         diff,
	}, nil
}

// ApplySelfImproveNode applies nodeID's validated allow-listed changes from its
// isolated branch into the workspace only upon explicit user action, reloads
// instructions/agents, and settles candidate worktrees (Implements: SIFT-15).
func (w *Workspace) ApplySelfImproveNode(ctx context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	cp, nd, err := w.findSiftNode(runID, nodeID)
	if err != nil {
		return api.SelfImproveDiff{}, err
	}
	if nd.Branch == "" {
		return api.SelfImproveDiff{}, fmt.Errorf("node %d has no candidate branch to apply", nodeID)
	}
	namesOut, err := gitOutput(ctx, w.Dir(), "diff", "--name-only", "HEAD.."+nd.Branch)
	if err != nil {
		return api.SelfImproveDiff{}, fmt.Errorf("diffing %s: %w", nd.Branch, err)
	}
	var changed []string
	for line := range strings.SplitSeq(namesOut, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			changed = append(changed, line)
		}
	}
	if err := sift.ValidatePatchPaths(cp.Mode, changed, cp.AllowPaths, nil, w.agents.IsBuiltin); err != nil {
		return api.SelfImproveDiff{}, err
	}
	diff, _ := gitOutput(ctx, w.Dir(), "diff", "HEAD.."+nd.Branch)

	for _, rel := range changed {
		dst := filepath.Join(w.Dir(), filepath.FromSlash(rel))
		content, showErr := gitShowFile(ctx, w.Dir(), nd.Branch+":"+rel)
		if showErr != nil {
			// File was deleted on candidate branch.
			if _, statErr := os.Stat(dst); statErr == nil {
				if rmErr := os.Remove(dst); rmErr != nil {
					return api.SelfImproveDiff{}, rmErr
				}
			}
			continue
		}
		if err := atomicfile.MkdirWrite(dst, content, 0o755, 0o644); err != nil {
			return api.SelfImproveDiff{}, err
		}
	}

	if cp.Mode == sift.ModeHarness {
		_, _ = w.ReloadMemory(context.WithoutCancel(ctx))
		w.RefreshAgents(context.WithoutCancel(ctx))
		w.reloadSkills()
	}
	for _, n := range cp.Nodes {
		if n.Worktree != "" {
			w.siftRemoveWorktree(n.Worktree, true)
		}
	}
	return api.SelfImproveDiff{
		RunID:        cp.RunID,
		NodeID:       nd.ID,
		Branch:       nd.Branch,
		Summary:      nd.Summary,
		ChangedFiles: changed,
		Diff:         diff,
	}, nil
}

func (w *Workspace) findSiftNode(runID string, nodeID int) (sift.Checkpoint, sift.Node, error) {
	if runID == "" {
		cps, err := sift.ListCheckpoints(w.siftCheckpointDir())
		if err != nil || len(cps) == 0 {
			return sift.Checkpoint{}, sift.Node{}, errors.New("no SIFT runs found")
		}
		runID = cps[0].RunID
	}
	cp, err := sift.LoadCheckpoint(w.siftCheckpointDir(), runID)
	if err != nil {
		return sift.Checkpoint{}, sift.Node{}, err
	}
	if nodeID < 0 {
		nodeID = cp.BestNodeID
	}
	for _, nd := range cp.Nodes {
		if nd.ID == nodeID {
			return cp, nd, nil
		}
	}
	return sift.Checkpoint{}, sift.Node{}, fmt.Errorf("node %d not found in run %s", nodeID, runID)
}

func (w *Workspace) siftAsk(ctx context.Context, modelRef, system, user string) (string, api.Usage, error) {
	cfg := w.settings()
	llm, err := w.newModel(ctx, cfg, modelRef)
	if err != nil {
		return "", api.Usage{}, err
	}
	reply, served, usage, err := runtime.Ask(ctx, llm, system, user)
	return reply, w.engine.EstimateUsage(served, usage), err
}

func (w *Workspace) collectPromptSnapshotFiles() map[string]string {
	out := map[string]string{}
	for _, rel := range []string{".agents/AGENTS.md", ".agents/EXPERIENCE.md"} {
		if data, err := os.ReadFile(filepath.Join(w.Dir(), filepath.FromSlash(rel))); err == nil {
			out[rel] = string(data)
		}
	}
	for _, sub := range []string{".agents/rules", ".agents/agents", ".agents/commands"} {
		dir := filepath.Join(w.Dir(), filepath.FromSlash(sub))
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			if data, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil {
				out[sub+"/"+e.Name()] = string(data)
			}
		}
	}
	return out
}

func (w *Workspace) siftExpandNode(
	ctx context.Context,
	mode, target string,
	settings sift.Settings,
	allowPaths []string,
	habitProfile sift.HabitProfile,
	parent sift.Node,
	parentFailures string,
) (sift.CandidatePatch, error) {
	parentRef := cmp.Or(parent.Branch, "HEAD")
	wt, err := w.siftCreateWorktree(parentRef)
	if err != nil {
		return sift.CandidatePatch{}, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			w.siftRemoveWorktree(wt.Path, true)
		}
	}()

	candCfg := *w.settings()
	candCfg.Tools.WorkspaceDir = wt.Path
	candCfg.Blitz.DefaultModel = settings.ExpandModel
	candCfg.Blitz.PermissionMode = "accept-edits"
	candCfg.Audit.Enabled = false
	candCfg.Search.Enabled = false
	candCfg.Workers.Enabled = false
	candCfg.MCP.Servers = nil
	candCfg.Hooks = config.HooksConfig{}
	candCfg.LSP = nil

	expandLLM, err := w.newModel(ctx, &candCfg, settings.ExpandModel)
	if err != nil {
		return sift.CandidatePatch{}, err
	}
	candWS, err := Open(ctx, &candCfg, Options{Model: expandLLM, NewModel: w.newModel, Workers: w.workerStore})
	if err != nil {
		return sift.CandidatePatch{}, err
	}
	defer candWS.Close()

	var rubric sift.SkillRubric
	if settings.UseSkillRubricsEnabled() {
		rubric = w.buildSiftSkillRubric(parent.ChangedFiles)
	}
	prompt := buildSiftExpandPrompt(mode, target, allowPaths, habitProfile, rubric, parent, parentFailures)
	output, usage, _, turnErr := candWS.unattendedWithEdits(ctx, "si expand", w.engine.ActiveAgent(), api.Turn{
		Text:     "SIFT self-improvement expansion",
		Prompt:   prompt,
		MaxTurns: 18,
		Timeout:  6 * time.Minute,
	})
	if turnErr != nil && !errors.Is(turnErr, api.ErrMaxTurns) {
		return sift.CandidatePatch{Usage: usage}, turnErr
	}

	changed, err := gitChangedPaths(ctx, wt.Path)
	if err != nil {
		return sift.CandidatePatch{Usage: usage}, err
	}
	if err := sift.ValidatePatchPaths(mode, changed, allowPaths, nil, w.agents.IsBuiltin); err != nil {
		return sift.CandidatePatch{Usage: usage}, err
	}
	if err := gitCommitPaths(ctx, wt.Path, changed, fmt.Sprintf("sift: candidate from node %d", parent.ID)); err != nil {
		return sift.CandidatePatch{Usage: usage}, err
	}
	files := make(map[string]string, len(changed))
	for _, rel := range changed {
		if data, rerr := os.ReadFile(filepath.Join(wt.Path, filepath.FromSlash(rel))); rerr == nil {
			files[rel] = string(data)
		}
	}
	summary := strings.TrimSpace(firstSummaryLine(output))
	if summary == "" {
		summary = fmt.Sprintf("edited %s", strings.Join(changed, ", "))
	}
	cleanupOnErr = false
	return sift.CandidatePatch{
		Branch:       wt.Branch,
		Worktree:     wt.Path,
		Summary:      summary,
		ChangedFiles: changed,
		Files:        files,
		Usage:        usage,
	}, nil
}

func (w *Workspace) siftEvalCodeCmd(ctx context.Context, node sift.Node, command, scoreFmt string, timeout time.Duration) (sift.EvalOutcome, error) {
	dir := cmp.Or(node.Worktree, w.Dir())
	cfg := w.settings()
	writable := append(tools.DefaultShellWritableDirs(), dir)
	sb, err := tools.NewOSSandbox(tools.OSSandboxSpec{
		Mode:         tools.ShellSandboxMode(cmp.Or(cfg.Sandbox.Shell, string(tools.SandboxAuto))),
		WritableDirs: writable,
		AllowNetwork: false,
	})
	if err != nil {
		return sift.EvalOutcome{}, err
	}
	env := &tools.ExecEnv{
		Sandbox:  sb,
		ScrubEnv: cfg.Sandbox.ScrubEnv,
		Dir:      dir,
	}
	out, exitCode, runErr := env.RunSandboxed(ctx, dir, command, timeout)
	if runErr != nil {
		return sift.EvalOutcome{Passed: false, Score: 0, Summary: runErr.Error(), FailureText: out}, nil
	}
	score, sum, parseErr := sift.ParseBenchmarkScore(scoreFmt, out, exitCode)
	if parseErr != nil {
		return sift.EvalOutcome{Passed: false, Score: 0, Summary: parseErr.Error(), FailureText: out}, nil
	}
	var failText string
	if exitCode != 0 || score < 1.0 {
		failText = out
		if len(failText) > 2500 {
			failText = failText[len(failText)-2500:]
		}
	}
	return sift.EvalOutcome{
		Passed:      exitCode == 0 || score > 0,
		Score:       score,
		RawScores:   []float64{score},
		Summary:     sum,
		FailureText: failText,
	}, nil
}

func (w *Workspace) siftEvalHarnessNode(ctx context.Context, node sift.Node, codingModel string, e evals.Eval, skillTarget string, trials int) (sift.EvalOutcome, error) {
	evalDir := cmp.Or(node.Worktree, w.Dir())
	var evalWS *Workspace
	if node.Worktree == "" {
		evalWS = w
	} else {
		candCfg := *w.settings()
		candCfg.Tools.WorkspaceDir = evalDir
		candCfg.Blitz.DefaultModel = codingModel
		candCfg.Audit.Enabled = false
		candCfg.Search.Enabled = false
		candCfg.Workers.Enabled = false
		candCfg.MCP.Servers = nil
		candCfg.Hooks = config.HooksConfig{}
		candCfg.LSP = nil
		codingLLM, cerr := w.newModel(ctx, &candCfg, codingModel)
		if cerr != nil {
			return sift.EvalOutcome{}, cerr
		}
		opened, err := Open(ctx, &candCfg, Options{Model: codingLLM, NewModel: w.newModel, Workers: w.workerStore})
		if err != nil {
			return sift.EvalOutcome{}, err
		}
		defer opened.Close()
		evalWS = opened
	}

	var totalUsage api.Usage
	var trialScores []float64
	var failBuf strings.Builder

	for t := range trials {
		if ctx.Err() != nil {
			break
		}
		var run api.EvalRun
		if skillTarget != "" {
			sk, ok := w.skills.Get(skillTarget)
			if !ok {
				return sift.EvalOutcome{}, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, skillTarget)
			}
			// Load skill from base workspace if built-in, else candidate worktree's version.
			if csk, ok := evalWS.skills.Get(skillTarget); ok {
				sk = csk
			}
			list := skills.Scenarios(sk)
			if len(list) == 0 {
				return sift.EvalOutcome{}, fmt.Errorf("%w: skill %q has no scenarios", api.ErrEvalNotRunnable, skillTarget)
			}
			scorerFn, err := evalWS.evalScorer(ctx, evals.Eval{Near: evals.Judge})
			if err != nil {
				return sift.EvalOutcome{}, err
			}
			agent, _ := evalWS.skillAgent(sk, "")
			for _, sc := range list {
				r := evalWS.runScenario(ctx, sk, sc, agent, scorerFn)
				run.Results = append(run.Results, r)
			}
		} else {
			scorerFn, err := evalWS.evalScorer(ctx, e)
			if err != nil {
				return sift.EvalOutcome{}, err
			}
			agents := e.Agents
			if len(agents) == 0 {
				agents = []string{evalWS.engine.ActiveAgent()}
			}
			note := evalWS.evalSkillNote(e.Skills)
			for _, c := range e.Cases {
				for _, ag := range agents {
					r := evalWS.runEvalCase(ctx, e, c, ag, note, scorerFn)
					run.Results = append(run.Results, r)
				}
			}
		}

		passed := 0
		for _, r := range run.Results {
			totalUsage.Calls += max(1, r.Calls)
			totalUsage.Input += r.InputTokens
			totalUsage.Output += r.OutputTokens
			totalUsage.Cached += r.CachedTokens
			totalUsage.CostUSD += r.CostUSD
			if r.Status == api.EvalPass {
				passed++
			} else if t == 0 && failBuf.Len() < 2000 {
				fmt.Fprintf(&failBuf, "- %s (%s): %s\n", r.Case, r.Status, r.Reason)
			}
		}
		totalUsage.Priced = true
		score := 0.0
		if len(run.Results) > 0 {
			score = float64(passed) / float64(len(run.Results))
		}
		trialScores = append(trialScores, score)
	}
	cons := sift.ConsistencyScore(trialScores)
	return sift.EvalOutcome{
		Passed:      len(trialScores) > 0,
		Score:       cons,
		RawScores:   trialScores,
		Summary:     fmt.Sprintf("consistency=%.3f over %d trial(s)", cons, len(trialScores)),
		FailureText: failBuf.String(),
		Usage:       totalUsage,
	}, nil
}

// unattendedWithEdits runs an unattended turn permitting workspace file edits
// inside an isolated git worktree while still denying shell/network/MCP.
func (w *Workspace) unattendedWithEdits(ctx context.Context, label, agent string, t api.Turn) (string, api.Usage, []string, error) {
	st, err := session.NewStorage(w.cfg.Session.StorageDir)
	if err != nil {
		return "", api.Usage{}, nil, err
	}
	st.SetWorkspace(w.Dir())
	rec, err := st.CreateSession(session.NewSessionID(), label, agent)
	if err != nil {
		st.Release()
		return "", api.Usage{}, nil, err
	}
	rec.Origin = session.OriginEval
	defer func() {
		st.Release()
		_ = st.Delete(rec.ID)
	}()
	var refusals []string
	decide := func(_ context.Context, req api.ApprovalRequest) (api.Decision, error) {
		if req.Kind == api.ActionWrite {
			return api.DecisionOnce, nil
		}
		refusals = append(refusals, req.Tool)
		return api.DecisionDeny, nil
	}
	res, err := w.run(tools.Unattended(ctx, decide), rec.ID, turn{Turn: t, agent: agent}, func(api.Event) {}, st, runtime.WithAgent(agent))
	return res.Output, w.engine.Usage(rec.ID), refusals, err
}

func (w *Workspace) siftCreateWorktree(ref string) (worktree.Worktree, error) {
	w.siftWorktreeMu.Lock()
	defer w.siftWorktreeMu.Unlock()
	return worktree.Create(w.Dir(), worktree.NewName("si-"), ref)
}

func (w *Workspace) siftRemoveWorktree(wtPath string, deleteBranch bool) {
	if wtPath == "" {
		return
	}
	w.siftWorktreeMu.Lock()
	defer w.siftWorktreeMu.Unlock()
	name := filepath.Base(wtPath)
	_ = worktree.SettleWithOptions(w.Dir(), name, worktree.SettleOptions{
		Force:             true,
		DeleteBranch:      deleteBranch,
		ForceDeleteBranch: deleteBranch,
	})
}

func buildSiftExpandPrompt(mode, target string, allowPaths []string, profile sift.HabitProfile, rubric sift.SkillRubric, parent sift.Node, failures string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are performing a focused SIFT self-improvement step (mode=%s, target=%s, parent node=%d, accuracy=%.3f).\n",
		mode, target, parent.ID, parent.Accuracy)
	b.WriteString("Editable paths (ONLY edit files matching these globs):\n")
	for _, g := range allowPaths {
		b.WriteString("- " + g + "\n")
	}
	if !profile.IsEmpty() {
		b.WriteString("\nWorkspace Habit Profile:\n" + profile.Render(2500) + "\n")
	}
	if rubric.Summary != "" {
		b.WriteString("\nActive Code-Review & Stack Skill Rubrics:\n" + rubric.Summary + "\n")
	}
	if strings.TrimSpace(failures) != "" {
		b.WriteString("\nParent Evaluation Failures / Traces:\n" + failures + "\n")
	}
	b.WriteString("\nMake one minimal, high-leverage improvement targeting the root cause or template inconsistency. Do not touch eval suites, specs, or files outside the allow-list. End with a 1-sentence summary of your edit.")
	return b.String()
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func gitShowFile(ctx context.Context, dir, spec string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "show", spec)
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd.Output()
}

func gitChangedPaths(ctx context.Context, dir string) ([]string, error) {
	out, err := gitOutput(ctx, dir, "status", "--porcelain", "-uall")
	if err != nil {
		return nil, err
	}
	var changed []string
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) < 4 {
			continue
		}
		p := strings.TrimSpace(line[3:])
		if _, after, ok := strings.Cut(p, " -> "); ok {
			p = after
		}
		p = strings.Trim(p, `"`)
		if p != "" {
			changed = append(changed, filepath.ToSlash(p))
		}
	}
	return changed, nil
}

func gitCommitPaths(ctx context.Context, dir string, paths []string, msg string) error {
	args := append([]string{"add", "--"}, paths...)
	if _, err := gitOutput(ctx, dir, args...); err != nil {
		return err
	}
	_, err := gitOutput(ctx, dir, "-c", "user.name=Blitz SIFT", "-c", "user.email=sift@blitz.local", "commit", "-m", msg)
	return err
}

func firstSummaryLine(s string) string {
	for line := range strings.SplitSeq(strings.TrimSpace(s), "\n") {
		if t := strings.TrimSpace(line); t != "" {
			if len(t) > 140 {
				return t[:140] + "..."
			}
			return t
		}
	}
	return ""
}

func checkpointToAPI(cp sift.Checkpoint) api.SelfImproveRun {
	nodes := make([]api.SelfImproveNode, len(cp.Nodes))
	for i, n := range cp.Nodes {
		nodes[i] = api.SelfImproveNode{
			ID:            n.ID,
			ParentID:      n.ParentID,
			Branch:        n.Branch,
			Summary:       n.Summary,
			ChangedFiles:  slices.Clone(n.ChangedFiles),
			BTScore:       n.BTScore,
			Accuracy:      n.Accuracy,
			RawAccuracies: slices.Clone(n.RawAccuracies),
			EvalDone:      n.EvalDone,
			FailedGate:    n.FailedGate,
			Visits:        n.Visits,
			BTRank:        n.BTRank,
			AccRank:       n.AccRank,
		}
	}
	return api.SelfImproveRun{
		RunID:       cp.RunID,
		Workspace:   cp.Workspace,
		Target:      cp.Target,
		Mode:        cp.Mode,
		Status:      string(cp.Status),
		StopReason:  cp.StopReason,
		Settings:    siftAPI(cp.Settings, config.DefaultConfig().SelfImprove),
		AllowPaths:  slices.Clone(cp.AllowPaths),
		BestNodeID:  cp.BestNodeID,
		JudgeBestID: cp.JudgeBestID,
		Nodes:       nodes,
		Cost: api.SelfImproveCost{
			MaxCostUSD:    cp.Cost.MaxCostUSD,
			TotalUSD:      cp.Cost.TotalUSD,
			ReservedUSD:   cp.Cost.ReservedUSD,
			ExpandUSD:     cp.Cost.ExpandUSD,
			JudgeUSD:      cp.Cost.JudgeUSD,
			EvalUSD:       cp.Cost.EvalUSD,
			ExpandCalls:   cp.Cost.ExpandCalls,
			JudgeCalls:    cp.Cost.JudgeCalls,
			EvalCalls:     cp.Cost.EvalCalls,
			UnpricedCalls: cp.Cost.UnpricedCalls,
		},
		CreatedAt: cp.CreatedAt,
		UpdatedAt: cp.UpdatedAt,
	}
}
