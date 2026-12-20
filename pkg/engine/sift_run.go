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
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
)

const siftUnpricedErrFmt = "%w; configure [pricing] or set allow_unpriced = true"

func (w *Workspace) siftCheckpointDir() string {
	return filepath.Join(w.StorageDir(), "sift", w.storeID(), "runs")
}

type siftTargetOpts struct {
	allowPaths []string
	easyCmd    string
	evalCmd    string
	scoreFmt   string
	cmdTimeout time.Duration
}

type siftHarnessTarget struct {
	eval        evals.Eval
	skillTarget string
	synUsage    api.Usage
}

// StartSelfImprove executes a budget-constrained, disaggregated SIFT tree-search
// run over isolated git worktrees and returns the final checkpoint summary
// (Implements: SIFT-03, SIFT-04, SIFT-05, SIFT-10, SIFT-15).
func (w *Workspace) StartSelfImprove(ctx context.Context, req api.SelfImproveStartRequest, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	cfg := w.siftConfig()
	settings := w.resolveStartSiftSettings(req)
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
	opts, err := resolveStartTargetOptions(mode, req, customTarget, cfg)
	if err != nil {
		return api.SelfImproveRun{}, err
	}
	if err := validateStartPricing(mode, settings, rec); err != nil {
		return api.SelfImproveRun{}, err
	}

	runID, runCtx, unregister := w.registerSiftRun(ctx)
	defer unregister()

	habitProfile := w.buildHabitProfile()
	ht, err := w.prepareHarnessTarget(runCtx, mode, rec.Target, settings, habitProfile)
	if err != nil {
		return api.SelfImproveRun{}, err
	}

	baseCfg := cfg.SelfImprove.Resolve()
	orchCfg := w.buildSiftRunConfig(runID, mode, rec, settings, opts.allowPaths, baseCfg, ht.synUsage)
	orch := sift.NewOrchestrator(orchCfg, sift.Callbacks{
		Expand: func(ectx context.Context, parent sift.Node, parentFailures string) (sift.CandidatePatch, error) {
			return w.siftExpandNode(ectx, mode, rec.Target, settings, opts.allowPaths, habitProfile, parent, parentFailures)
		},
		EvaluateEasy: w.buildSiftEasyGate(mode, settings, opts, ht.eval, baseCfg.EasyGateCases),
		EvaluateFull: func(vctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			if mode == sift.ModeCode {
				return w.siftEvalCodeCmd(vctx, node, opts.evalCmd, opts.scoreFmt, opts.cmdTimeout)
			}
			return w.siftEvalHarnessNode(vctx, node, settings.CodingModel, ht.eval, ht.skillTarget, max(1, settings.ConsistencyTrials))
		},
		Judge: w.buildSiftJudgeCallback(mode, settings, habitProfile),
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
	return checkpointToAPI(res.Checkpoint), err
}

func resolveStartTargetOptions(mode string, req api.SelfImproveStartRequest, customTarget *config.SelfImproveTarget, cfg *config.Config) (siftTargetOpts, error) {
	opts := siftTargetOpts{
		allowPaths: sift.NormalizeAllowPaths(req.AllowPaths),
		easyCmd:    strings.TrimSpace(req.EasyCmd),
		evalCmd:    strings.TrimSpace(req.EvalCmd),
		scoreFmt:   strings.TrimSpace(req.ScoreFormat),
		cmdTimeout: 5 * time.Minute,
	}
	if customTarget != nil {
		applyCustomTargetDefaults(&opts, customTarget)
	}
	if len(opts.allowPaths) == 0 && mode == sift.ModeHarness {
		opts.allowPaths = sift.NormalizeAllowPaths(cfg.SelfImprove.Resolve().AllowPaths)
	}
	if mode == sift.ModeCode {
		if opts.evalCmd == "" {
			return siftTargetOpts{}, errors.New("sift code mode requires eval_cmd (configure [self_improve.targets.<name>] or pass eval <cmd>)")
		}
		if len(opts.allowPaths) == 0 {
			return siftTargetOpts{}, errors.New("sift code mode requires explicit allow_paths")
		}
	}
	return opts, nil
}

func applyCustomTargetDefaults(opts *siftTargetOpts, customTarget *config.SelfImproveTarget) {
	if len(opts.allowPaths) == 0 {
		opts.allowPaths = sift.NormalizeAllowPaths(customTarget.AllowPaths)
	}
	if opts.easyCmd == "" {
		opts.easyCmd = strings.TrimSpace(customTarget.EasyCmd)
	}
	if opts.evalCmd == "" {
		opts.evalCmd = strings.TrimSpace(customTarget.EvalCmd)
	}
	if opts.scoreFmt == "" {
		opts.scoreFmt = strings.TrimSpace(customTarget.ScoreFormat)
	}
	if d, err := time.ParseDuration(strings.TrimSpace(customTarget.CmdTimeout)); err == nil && d > 0 {
		opts.cmdTimeout = d
	}
}

func validateStartPricing(mode string, settings sift.Settings, rec api.SelfImproveRecommendation) error {
	if settings.AllowUnpricedModels() {
		return nil
	}
	if (!rec.CodingPriced && mode == sift.ModeHarness) || !rec.ExpandPriced || !rec.JudgePriced || (settings.FrontierJudgeModel != "" && !rec.FrontierPriced) {
		return fmt.Errorf(siftUnpricedErrFmt, sift.ErrUnpricedModel)
	}
	return nil
}

func (w *Workspace) registerSiftRun(ctx context.Context) (string, context.Context, func()) {
	runID := "si-" + newRunID()
	runCtx, cancel := context.WithCancel(ctx)
	w.siftMu.Lock()
	if w.siftRuns == nil {
		w.siftRuns = make(map[string]context.CancelFunc)
	}
	w.siftRuns[runID] = cancel
	w.siftMu.Unlock()
	return runID, runCtx, func() {
		cancel()
		w.siftMu.Lock()
		delete(w.siftRuns, runID)
		w.siftMu.Unlock()
	}
}

func (w *Workspace) prepareHarnessTarget(ctx context.Context, mode, target string, settings sift.Settings, habitProfile sift.HabitProfile) (siftHarnessTarget, error) {
	if mode != sift.ModeHarness {
		return siftHarnessTarget{}, nil
	}
	if sk, ok := strings.CutPrefix(target, api.SkillEvalPrefix); ok {
		if w.skills == nil {
			return siftHarnessTarget{}, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, sk)
		}
		if _, ok := w.skills.Get(sk); !ok {
			return siftHarnessTarget{}, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, sk)
		}
		return siftHarnessTarget{skillTarget: sk}, nil
	}
	if target == "habits" || target == "prompts" {
		return w.synthesizeHarnessTarget(ctx, target, settings, habitProfile)
	}
	loaded, _, err := w.eval(target)
	if err != nil {
		return siftHarnessTarget{}, err
	}
	if loaded.Problem != "" {
		return siftHarnessTarget{}, fmt.Errorf("%w: %s", api.ErrEvalNotRunnable, loaded.Problem)
	}
	return siftHarnessTarget{eval: loaded}, nil
}

func (w *Workspace) synthesizeHarnessTarget(ctx context.Context, target string, settings sift.Settings, habitProfile sift.HabitProfile) (siftHarnessTarget, error) {
	estSynUSD, synPriced := w.modelCallEstimateUSD(settings.ExpandModel, siftEstExpandTokensIn, siftEstExpandTokensOut)
	if !synPriced && !settings.AllowUnpricedModels() {
		return siftHarnessTarget{}, fmt.Errorf(siftUnpricedErrFmt, sift.ErrUnpricedModel)
	}
	if settings.MaxCostUSD > 0 && estSynUSD > settings.MaxCostUSD+1e-9 {
		return siftHarnessTarget{}, fmt.Errorf("%w (habit synthesis est $%.4f > cap $%.2f)", sift.ErrBudgetExceeded, estSynUSD, settings.MaxCostUSD)
	}
	promptFiles := w.collectPromptSnapshotFiles()
	cases, synUsage, err := sift.SynthesizeHabitCases(ctx, w.siftAsk, settings.ExpandModel, habitProfile, promptFiles, 6)
	if err != nil {
		return siftHarnessTarget{}, fmt.Errorf("synthesizing habit consistency cases: %w", err)
	}
	return siftHarnessTarget{
		eval:     evals.Eval{Name: target, Near: evals.Judge, Cases: cases},
		synUsage: synUsage,
	}, nil
}

func (w *Workspace) buildSiftRunConfig(
	runID, mode string,
	rec api.SelfImproveRecommendation,
	settings sift.Settings,
	allowPaths []string,
	baseCfg config.SelfImproveConfig,
	synUsage api.Usage,
) sift.RunConfig {
	return sift.RunConfig{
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
		InitialUsagePhase: sift.PhaseExpand,
		InitialUsage:      synUsage,
	}
}

func (w *Workspace) buildSiftEasyGate(mode string, settings sift.Settings, opts siftTargetOpts, harnessEval evals.Eval, easyGateCases int) func(context.Context, sift.Node) (sift.EvalOutcome, error) {
	if mode == sift.ModeCode && opts.easyCmd != "" {
		return func(gctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			return w.siftEvalCodeCmd(gctx, node, opts.easyCmd, "exit", opts.cmdTimeout)
		}
	}
	if mode == sift.ModeHarness && len(harnessEval.Cases) >= 4 && easyGateCases > 0 {
		gateCases := min(easyGateCases, len(harnessEval.Cases))
		easyEval := harnessEval
		easyEval.Cases = slices.Clone(harnessEval.Cases[:gateCases])
		return func(gctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			out, err := w.siftEvalHarnessNode(gctx, node, settings.CodingModel, easyEval, "", 1)
			if err == nil {
				out.Passed = out.Score > 0
			}
			return out, err
		}
	}
	return nil
}

func (w *Workspace) buildSiftJudgeCallback(mode string, settings sift.Settings, habitProfile sift.HabitProfile) func(context.Context, string, map[string]string, map[string]string) (int, string, api.Usage, error) {
	return func(jctx context.Context, model string, candA, candB map[string]string) (int, string, api.Usage, error) {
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
	}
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
// instructions/agents, and settles candidate worktrees while preserving the
// applied branch for post-apply diff inspection (Implements: SIFT-15).
func (w *Workspace) ApplySelfImproveNode(ctx context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	cp, nd, err := w.findSiftNode(runID, nodeID)
	if err != nil {
		return api.SelfImproveDiff{}, err
	}
	if nd.Branch == "" {
		return api.SelfImproveDiff{}, fmt.Errorf("node %d has no candidate branch to apply", nodeID)
	}
	changed, deleted, err := collectApplyChanges(ctx, w.Dir(), nd.Branch)
	if err != nil {
		return api.SelfImproveDiff{}, err
	}
	if err := sift.ValidatePatchPaths(cp.Mode, changed, cp.AllowPaths, nil, w.agents.IsBuiltin); err != nil {
		return api.SelfImproveDiff{}, err
	}
	diff, err := gitOutput(ctx, w.Dir(), "diff", "HEAD.."+nd.Branch)
	if err != nil {
		return api.SelfImproveDiff{}, fmt.Errorf("git diff %s: %w", nd.Branch, err)
	}
	if err := applyBranchFiles(ctx, w.Dir(), nd.Branch, changed, deleted, gitShowFile); err != nil {
		return api.SelfImproveDiff{}, err
	}

	if cp.Mode == sift.ModeHarness {
		_, _ = w.ReloadMemory(context.WithoutCancel(ctx))
		w.RefreshAgents(context.WithoutCancel(ctx))
		w.reloadSkills()
	}
	for _, n := range cp.Nodes {
		if n.Worktree != "" {
			w.siftRemoveWorktree(n.Worktree, n.ID != nd.ID)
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
