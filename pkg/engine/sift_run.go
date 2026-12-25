// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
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
// (Implements: SIFT-03, SIFT-04, SIFT-05, SIFT-10, SIFT-15, SIFTA-01, SIFTA-02, SIFTA-03, SIFTA-06).
func (w *Workspace) StartSelfImprove(ctx context.Context, req api.SelfImproveStartRequest, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	cfg := w.siftConfig()
	settings := w.resolveStartSiftSettings(req)
	rt, err := w.resolveSiftArtifact(req.Target, req.Mode, req.IncludeSkillScripts)
	if err != nil {
		return api.SelfImproveRun{}, err
	}
	if rt.artifact.Kind == sift.KindAgent && w.agents != nil && w.agents.IsBuiltin(rt.artifact.Name) {
		return api.SelfImproveRun{}, fmt.Errorf("sift: agent %q collides with built-in agent; steer it via .agents/rules/ or .agents/AGENTS.md instead", rt.artifact.Name)
	}
	rec, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		SessionID:           req.SessionID,
		Target:              req.Target,
		Mode:                req.Mode,
		IncludeSkillScripts: req.IncludeSkillScripts,
		Overrides:           siftAPI(settings, w.siftBase()),
	})
	if err != nil {
		return api.SelfImproveRun{}, err
	}
	settings.CodingModel = rec.CodingModel
	settings.ExpandModel = rec.ExpandModel
	settings.JudgeModel = rec.JudgeModel
	settings.FrontierJudgeModel = rec.FrontierJudgeModel

	opts, err := resolveStartTargetOptions(rt, req, cfg)
	if err != nil {
		return api.SelfImproveRun{}, err
	}
	if err := validateStartPricing(rt.mode, isDryRunArtifactKind(rt.artifact.Kind), settings, rec); err != nil {
		return api.SelfImproveRun{}, err
	}

	runID, runCtx, unregister := w.registerSiftRun(ctx)
	defer unregister()

	startedAt := time.Now().UTC()
	initialCP := sift.Checkpoint{
		RunID:      runID,
		Workspace:  w.Dir(),
		Target:     rec.Target,
		Mode:       rt.mode,
		Status:     sift.StatusRunning,
		Settings:   settings,
		AllowPaths: slices.Clone(opts.allowPaths),
		Cost:       sift.CostSnapshot{MaxCostUSD: settings.MaxCostUSD},
		Progress: &sift.ProgressEvent{
			Phase:          sift.ProgressSynthesizing,
			ActiveNodes:    0,
			ElapsedSeconds: 0,
		},
		CreatedAt: startedAt,
		UpdatedAt: startedAt,
	}
	_ = sift.SaveCheckpoint(w.siftCheckpointDir(), initialCP)

	synthesized := false
	onSynthesizing := func() {
		synthesized = true
		if on == nil {
			return
		}
		// Emit structured synthesizing phase before case synthesis LLM call (Implements: SIFTU-02).
		on(checkpointToAPI(initialCP))
	}

	habitProfile := w.buildHabitProfile()
	ht, err := w.prepareHarnessTarget(runCtx, rt, opts, settings, habitProfile, onSynthesizing)
	if err != nil {
		status := sift.StatusFailed
		if errors.Is(err, context.Canceled) {
			status = sift.StatusStopped
		}
		// Persist terminal checkpoint if setup/synthesis fails or is cancelled (Implements: SIFTU-03).
		cp := initialCP
		cp.Status = status
		cp.StopReason = err.Error()
		cp.Progress = &sift.ProgressEvent{
			Phase:          sift.ProgressStopped,
			ActiveNodes:    0,
			ElapsedSeconds: max(0, time.Since(startedAt).Seconds()),
		}
		cp.UpdatedAt = time.Now().UTC()
		_ = sift.SaveCheckpoint(w.siftCheckpointDir(), cp)
		if synthesized && errors.Is(err, context.Canceled) {
			return checkpointToAPI(cp), err
		}
		return api.SelfImproveRun{}, err
	}

	baseCfg := cfg.SelfImprove.Resolve()
	orchCfg := w.buildSiftRunConfig(runID, rt.mode, rec, settings, opts.allowPaths, baseCfg, ht.synUsage, startedAt)
	orch := sift.NewOrchestrator(orchCfg, sift.Callbacks{
		Expand: func(ectx context.Context, parent sift.Node, parentFailures string) (sift.CandidatePatch, error) {
			return w.siftExpandNode(ectx, rt.mode, rec.Target, settings, opts.allowPaths, habitProfile, parent, parentFailures)
		},
		EvaluateEasy: w.buildSiftEasyGate(rt, settings, opts, ht.eval, baseCfg.EasyGateCases),
		EvaluateFull: w.buildSiftFullEval(rt, settings, opts, ht, habitProfile),
		Judge:        w.buildSiftJudgeCallback(rt.mode, settings, habitProfile),
		CleanupNode: func(node sift.Node) {
			// Remove the worktree checkout to free disk space, but keep admitted
			// candidate branches until ApplySelfImproveNode so Studio can inspect
			// diffs for any node after the run finishes.
			w.siftRemoveWorktree(node.Worktree, node.ID == 0 || node.FailedGate)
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

func resolveStartTargetOptions(rt resolvedSiftTarget, req api.SelfImproveStartRequest, cfg *config.Config) (siftTargetOpts, error) {
	opts := siftTargetOpts{
		allowPaths: sift.NormalizeAllowPaths(req.AllowPaths),
		easyCmd:    strings.TrimSpace(req.EasyCmd),
		evalCmd:    strings.TrimSpace(req.EvalCmd),
		scoreFmt:   strings.TrimSpace(req.ScoreFormat),
		cmdTimeout: 5 * time.Minute,
	}
	if rt.customTarget != nil {
		applyCustomTargetDefaults(&opts, rt.customTarget)
	}
	// Auto-scope default AllowPaths strictly to the targeted artifact (SIFTA-01, SIFTA-02).
	if len(opts.allowPaths) == 0 && len(rt.defaultAllowPaths) > 0 {
		opts.allowPaths = slices.Clone(rt.defaultAllowPaths)
	}
	if len(opts.allowPaths) == 0 && rt.mode == sift.ModeHarness {
		opts.allowPaths = sift.NormalizeAllowPaths(cfg.SelfImprove.Resolve().AllowPaths)
	}
	if rt.mode == sift.ModeCode {
		if opts.evalCmd == "" && !rt.scriptUsesSkillEval {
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

func validateStartPricing(mode string, rubricEval bool, settings sift.Settings, rec api.SelfImproveRecommendation) error {
	if settings.AllowUnpricedModels() {
		return nil
	}
	needsCoding := mode == sift.ModeHarness && !rubricEval
	if (needsCoding && !rec.CodingPriced) || !rec.ExpandPriced || !rec.JudgePriced || (settings.FrontierJudgeModel != "" && !rec.FrontierPriced) {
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

func (w *Workspace) prepareHarnessTarget(ctx context.Context, rt resolvedSiftTarget, opts siftTargetOpts, settings sift.Settings, habitProfile sift.HabitProfile, onSynthesizing func()) (siftHarnessTarget, error) {
	if rt.mode == sift.ModeMetaEval {
		return siftHarnessTarget{}, nil
	}
	if rt.mode == sift.ModeCode {
		if rt.scriptUsesSkillEval && opts.evalCmd == "" {
			return siftHarnessTarget{skillTarget: rt.artifact.SkillOwner}, nil
		}
		return siftHarnessTarget{}, nil
	}
	switch rt.artifact.Kind {
	case sift.KindWorkflow, sift.KindWorker, sift.KindCommand:
		return siftHarnessTarget{}, nil
	case sift.KindSkill:
		return w.prepareSkillHarnessTarget(ctx, rt.artifact, settings, habitProfile, onSynthesizing)
	case sift.KindAgent:
		return w.prepareAgentHarnessTarget(ctx, rt.artifact, settings, habitProfile, onSynthesizing)
	case sift.KindRule, sift.KindGuardrail:
		return w.synthesizeArtifactTarget(ctx, rt.artifact, settings, habitProfile, onSynthesizing)
	}
	if rt.target == "habits" || rt.target == "prompts" {
		return w.synthesizeHarnessTarget(ctx, rt.target, settings, habitProfile, onSynthesizing)
	}
	loaded, _, err := w.eval(rt.target)
	if err != nil {
		return siftHarnessTarget{}, err
	}
	if loaded.Problem != "" {
		return siftHarnessTarget{}, fmt.Errorf("%w: %s", api.ErrEvalNotRunnable, loaded.Problem)
	}
	return siftHarnessTarget{eval: loaded}, nil
}

func (w *Workspace) prepareSkillHarnessTarget(ctx context.Context, at sift.ArtifactTarget, settings sift.Settings, habitProfile sift.HabitProfile, onSynthesizing func()) (siftHarnessTarget, error) {
	if w.skills == nil {
		return siftHarnessTarget{}, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, at.Name)
	}
	if _, ok := w.skills.Get(at.Name); !ok {
		return siftHarnessTarget{}, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, at.Name)
	}
	if w.skillScenarioCount(at.Name) > 0 || len(w.runnableSkillEvals(at.Name)) > 0 {
		return siftHarnessTarget{skillTarget: at.Name}, nil
	}
	return w.synthesizeArtifactTarget(ctx, at, settings, habitProfile, onSynthesizing)
}

func (w *Workspace) prepareAgentHarnessTarget(ctx context.Context, at sift.ArtifactTarget, settings sift.Settings, habitProfile sift.HabitProfile, onSynthesizing func()) (siftHarnessTarget, error) {
	if covering := w.agentCoveringEvals(at.Name); len(covering) > 0 {
		combined := evals.Eval{Name: at.Raw, Agents: []string{at.Name}, Near: evals.Judge}
		for _, e := range covering {
			combined.Cases = append(combined.Cases, e.Cases...)
			for _, sk := range e.Skills {
				if !slices.Contains(combined.Skills, sk) {
					combined.Skills = append(combined.Skills, sk)
				}
			}
		}
		return siftHarnessTarget{eval: combined}, nil
	}
	return w.synthesizeArtifactTarget(ctx, at, settings, habitProfile, onSynthesizing)
}

func (w *Workspace) synthesizeArtifactTarget(ctx context.Context, at sift.ArtifactTarget, settings sift.Settings, habitProfile sift.HabitProfile, onSynthesizing func()) (siftHarnessTarget, error) {
	if err := w.checkSiftSynthBudget(settings); err != nil {
		return siftHarnessTarget{}, err
	}
	files := w.collectTargetArtifactFiles(w.Dir(), at)
	if len(files) == 0 {
		return siftHarnessTarget{}, fmt.Errorf("sift: target %q has no files to evaluate", at.Raw)
	}
	if onSynthesizing != nil {
		onSynthesizing()
	}
	cases, synUsage, err := sift.SynthesizeArtifactCases(ctx, w.siftAsk, settings.ExpandModel, at.Kind, at.Name, files, habitProfile, 6)
	if err != nil {
		return siftHarnessTarget{}, fmt.Errorf("synthesizing %s consistency cases: %w", at.Kind, err)
	}
	ev := evals.Eval{Name: at.Raw, Near: evals.Judge, Cases: cases}
	if at.Kind == sift.KindAgent {
		ev.Agents = []string{at.Name}
	} else if at.Kind == sift.KindSkill {
		ev.Skills = []string{at.Name}
	}
	return siftHarnessTarget{eval: ev, synUsage: synUsage}, nil
}

func (w *Workspace) checkSiftSynthBudget(settings sift.Settings) error {
	estSynUSD, synPriced := w.modelCallEstimateUSD(settings.ExpandModel, siftEstExpandTokensIn, siftEstExpandTokensOut)
	if !synPriced && !settings.AllowUnpricedModels() {
		return fmt.Errorf(siftUnpricedErrFmt, sift.ErrUnpricedModel)
	}
	if settings.MaxCostUSD > 0 && estSynUSD > settings.MaxCostUSD+1e-9 {
		return fmt.Errorf("%w (case synthesis est $%.4f > cap $%.2f)", sift.ErrBudgetExceeded, estSynUSD, settings.MaxCostUSD)
	}
	return nil
}

func (w *Workspace) synthesizeHarnessTarget(ctx context.Context, target string, settings sift.Settings, habitProfile sift.HabitProfile, onSynthesizing func()) (siftHarnessTarget, error) {
	if err := w.checkSiftSynthBudget(settings); err != nil {
		return siftHarnessTarget{}, err
	}
	promptFiles := w.collectPromptSnapshotFiles()
	if onSynthesizing != nil {
		onSynthesizing()
	}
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
	startedAt time.Time,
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
		StartedAt:         startedAt,
	}
}

func (w *Workspace) buildSiftEasyGate(rt resolvedSiftTarget, settings sift.Settings, opts siftTargetOpts, harnessEval evals.Eval, easyGateCases int) func(context.Context, sift.Node) (sift.EvalOutcome, error) {
	if rt.mode == sift.ModeCode && opts.easyCmd != "" {
		return func(gctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
			return w.siftEvalCodeCmd(gctx, node, opts.easyCmd, "exit", opts.cmdTimeout)
		}
	}
	hasArtifactGate := rt.artifact.Typed && rt.artifact.Kind != sift.KindScript
	hasCaseSubset := rt.mode == sift.ModeHarness && len(harnessEval.Cases) >= 4 && easyGateCases > 0
	if !hasArtifactGate && !hasCaseSubset {
		return nil
	}
	return func(gctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
		if hasArtifactGate {
			gate := w.validateArtifactEasyGate(cmp.Or(node.Worktree, w.Dir()), rt.artifact)
			if !gate.Passed || !hasCaseSubset {
				return gate, nil
			}
		}
		gateCases := min(easyGateCases, len(harnessEval.Cases))
		easyEval := harnessEval
		easyEval.Cases = slices.Clone(harnessEval.Cases[:gateCases])
		out, err := w.siftEvalHarnessNode(gctx, node, settings.CodingModel, easyEval, "", 1)
		if err == nil {
			out.Passed = out.Score > 0
		}
		return out, err
	}
}

func (w *Workspace) buildSiftFullEval(rt resolvedSiftTarget, settings sift.Settings, opts siftTargetOpts, ht siftHarnessTarget, habitProfile sift.HabitProfile) func(context.Context, sift.Node) (sift.EvalOutcome, error) {
	return func(vctx context.Context, node sift.Node) (sift.EvalOutcome, error) {
		switch {
		case rt.mode == sift.ModeMetaEval:
			return w.siftEvalMetaEvalNode(vctx, node, rt.artifact, settings.JudgeModel, habitProfile)
		case rt.mode == sift.ModeCode && opts.evalCmd != "":
			return w.siftEvalCodeCmd(vctx, node, opts.evalCmd, opts.scoreFmt, opts.cmdTimeout)
		case isDryRunArtifactKind(rt.artifact.Kind):
			return w.siftEvalDryRunNode(vctx, node, rt.artifact, settings, habitProfile)
		default:
			return w.siftEvalHarnessNode(vctx, node, settings.CodingModel, ht.eval, ht.skillTarget, max(1, settings.ConsistencyTrials))
		}
	}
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

// GetSelfImproveRun loads a persisted SIFT checkpoint by runID. Returns
// found=false with nil error when no checkpoint exists for runID
// (Implements: SIFTU-01).
func (w *Workspace) GetSelfImproveRun(_ context.Context, runID string) (api.SelfImproveRun, bool, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return api.SelfImproveRun{}, false, nil
	}
	cp, err := sift.LoadCheckpoint(w.siftCheckpointDir(), runID)
	if err != nil {
		if os.IsNotExist(err) {
			return api.SelfImproveRun{}, false, nil
		}
		return api.SelfImproveRun{}, false, err
	}
	return checkpointToAPI(cp), true, nil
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
	if _, revErr := gitOutput(ctx, w.Dir(), "rev-parse", "--verify", "--quiet", nd.Branch+"^{commit}"); revErr != nil {
		return api.SelfImproveDiff{}, fmt.Errorf("git diff unavailable: candidate branch %q for node #%d was already cleaned up", nd.Branch, nd.ID)
	}
	diff, err := gitOutput(ctx, w.Dir(), "diff", "HEAD..."+nd.Branch)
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
	diff, err := gitOutput(ctx, w.Dir(), "diff", "HEAD..."+nd.Branch)
	if err != nil {
		return api.SelfImproveDiff{}, fmt.Errorf("git diff %s: %w", nd.Branch, err)
	}
	if err := applyBranchFiles(ctx, w.Dir(), nd.Branch, changed, deleted, gitShowFile); err != nil {
		return api.SelfImproveDiff{}, err
	}

	if cp.Mode == sift.ModeHarness || cp.Mode == sift.ModeMetaEval {
		_, _ = w.ReloadMemory(context.WithoutCancel(ctx))
		w.RefreshAgents(context.WithoutCancel(ctx))
		w.reloadSkills()
	}
	for _, n := range cp.Nodes {
		if n.Worktree != "" {
			w.siftRemoveWorktree(n.Worktree, n.ID != nd.ID)
		}
		if n.ID != nd.ID && n.Branch != "" {
			_, _ = gitOutput(ctx, w.Dir(), "branch", "-D", n.Branch)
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

// DeleteSelfImproveRun cleans up any git worktrees and candidate branches
// associated with runID and removes its persisted checkpoint directory. It
// returns os.ErrNotExist when the run does not exist and sift.ErrInvalidRunID
// when runID is empty or unsafe.
func (w *Workspace) DeleteSelfImproveRun(ctx context.Context, runID string) error {
	if err := sift.ValidateRunID(runID); err != nil {
		return err
	}
	runDir := filepath.Join(w.siftCheckpointDir(), runID)
	info, err := os.Lstat(runDir)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%w %q: not a checkpoint directory", sift.ErrInvalidRunID, runID)
	}
	cp, err := sift.LoadCheckpoint(w.siftCheckpointDir(), runID)
	if err != nil {
		cp = sift.Checkpoint{}
	}
	w.siftCleanupRun(ctx, runID, cp.Nodes)
	return sift.DeleteCheckpoint(w.StorageDir(), w.storeID(), runID)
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
		if os.IsNotExist(err) {
			return sift.Checkpoint{}, sift.Node{}, fmt.Errorf("SIFT run %q has no checkpoint on disk yet", runID)
		}
		return sift.Checkpoint{}, sift.Node{}, fmt.Errorf("load SIFT run %q: %w", runID, err)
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
	var progress *api.SelfImproveEvent
	if cp.Progress != nil {
		progress = &api.SelfImproveEvent{
			Phase:             cp.Progress.Phase,
			ActiveNodes:       cp.Progress.ActiveNodes,
			ElapsedSeconds:    cp.Progress.ElapsedSeconds,
			LatestNodeSummary: cp.Progress.LatestNodeSummary,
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
		Progress:  progress,
	}
}
