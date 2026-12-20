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
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/evals"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
)

// buildSiftSkillRubric assembles concise rubric bullets from the active
// code-review skill and matching language/stack skills (Implements: SIFT-07).
func (w *Workspace) buildSiftSkillRubric(changedPaths []string) sift.SkillRubric {
	if w.skills == nil {
		return sift.SkillRubric{}
	}
	want := w.wantedSiftRubricSkills(changedPaths)
	var names []string
	var buf strings.Builder
	for _, name := range want {
		sk, ok := w.skills.Get(name)
		if !ok {
			continue
		}
		names = append(names, name)
		appendBuiltinRubricSkill(&buf, name, sk)
		if buf.Len() >= siftDefaultRubricBytes {
			break
		}
	}
	for _, sk := range w.skills.List() {
		if slices.Contains(names, sk.Name) || strings.HasPrefix(sk.Path, "builtin://") {
			continue
		}
		names = append(names, sk.Name)
		fmt.Fprintf(&buf, "### Workspace Skill: %s\n%s\n", sk.Name, strings.TrimSpace(sk.Description))
		if buf.Len() >= siftDefaultRubricBytes {
			break
		}
	}
	summary := strings.TrimSpace(buf.String())
	if len(summary) > siftDefaultRubricBytes {
		summary = summary[:siftDefaultRubricBytes] + "\n...[truncated]"
	}
	return sift.SkillRubric{Skills: names, Summary: summary}
}

func (w *Workspace) wantedSiftRubricSkills(changedPaths []string) []string {
	want := []string{"code-review", "testing-tdd"}
	addUnique := func(items ...string) {
		for _, item := range items {
			if !slices.Contains(want, item) {
				want = append(want, item)
			}
		}
	}
	for _, lang := range w.detectWorkspaceStack() {
		switch lang {
		case "go", "python":
			addUnique(lang)
		case "typescript":
			addUnique("typescript", "react")
		}
	}
	for _, p := range changedPaths {
		addUnique(skillsForPathExt(strings.ToLower(filepath.Ext(p)))...)
	}
	return want
}

func skillsForPathExt(ext string) []string {
	switch ext {
	case ".go":
		return []string{"go"}
	case ".py":
		return []string{"python"}
	case ".tsx", ".jsx":
		return []string{"typescript", "react"}
	case ".ts", ".js":
		return []string{"typescript"}
	case ".sql":
		return []string{"sql"}
	case ".sh", ".bash", ".zsh":
		return []string{"shell"}
	default:
		return nil
	}
}

func appendBuiltinRubricSkill(buf *strings.Builder, name string, sk *skills.Skill) {
	fmt.Fprintf(buf, "### Skill: %s\n%s\n", name, strings.TrimSpace(sk.Description))
	if name == "code-review" {
		if ref, err := sk.ReadScript("references/checklist.md"); err == nil {
			buf.WriteString(strings.TrimSpace(string(ref)) + "\n")
		}
	}
}

func (w *Workspace) siftAsk(ctx context.Context, modelRef, system, user string) (string, api.Usage, error) {
	cfg := w.siftConfig()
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

func (w *Workspace) openSiftCandidateWorkspace(ctx context.Context, dir, modelRef, permissionMode string) (*Workspace, error) {
	candCfg := *w.siftConfig()
	liveSandbox := w.settings().Sandbox
	candCfg.Sandbox = liveSandbox
	candCfg.Sandbox.AllowedPaths = slices.Clone(liveSandbox.AllowedPaths)
	candCfg.Sandbox.ReadOnlyPaths = slices.Clone(liveSandbox.ReadOnlyPaths)
	candCfg.Sandbox.BlockedPaths = slices.Clone(liveSandbox.BlockedPaths)
	candCfg.Sandbox.HiddenPaths = slices.Clone(liveSandbox.HiddenPaths)
	candCfg.Sandbox.ShellWritablePaths = slices.Clone(liveSandbox.ShellWritablePaths)
	if dir != "" && dir != w.Dir() && !slices.Contains(candCfg.Sandbox.ReadOnlyPaths, w.Dir()) {
		candCfg.Sandbox.ReadOnlyPaths = append(candCfg.Sandbox.ReadOnlyPaths, w.Dir())
	}
	// Strip interactive ask rules so unattended candidate worktrees never fail
	// or stall waiting on a user prompt while still enforcing deny rules.
	candCfg.Permissions.Ask = nil
	candCfg.ProjectPermissions.Ask = nil
	candCfg.Tools.WorkspaceDir = dir
	candCfg.Blitz.DefaultModel = modelRef
	candCfg.Blitz.PermissionMode = cmp.Or(permissionMode, string(api.ModeAcceptEdits))
	candCfg.Audit.Enabled = false
	candCfg.Search.Enabled = false
	candCfg.Workers.Enabled = false
	candCfg.MCP.Servers = nil
	candCfg.Hooks = config.HooksConfig{}
	candCfg.LSP = nil

	llm, err := w.newModel(ctx, &candCfg, modelRef)
	if err != nil {
		return nil, err
	}
	return Open(ctx, &candCfg, Options{Model: llm, NewModel: w.newModel, Workers: w.workerStore})
}

func (w *Workspace) siftExpandAgent() string {
	ag := ""
	if w.engine != nil {
		ag = w.engine.ActiveAgent()
	}
	if ag != "" && w.agents != nil {
		if spec, ok := w.agents.Get(ag); ok && strings.EqualFold(strings.TrimSpace(spec.PermissionMode), string(api.ModePlan)) {
			return ""
		}
	}
	return ag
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
	wt, err := w.siftCreateWorktree(cmp.Or(parent.Branch, "HEAD"))
	if err != nil {
		return sift.CandidatePatch{}, err
	}
	cleanupOnErr := true
	defer func() {
		if cleanupOnErr {
			w.siftRemoveWorktree(wt.Path, true)
		}
	}()

	candWS, err := w.openSiftCandidateWorkspace(ctx, wt.Path, settings.ExpandModel, string(api.ModeAcceptEdits))
	if err != nil {
		return sift.CandidatePatch{}, err
	}
	defer candWS.Close()

	var rubric sift.SkillRubric
	if settings.UseSkillRubricsEnabled() {
		rubric = w.buildSiftSkillRubric(parent.ChangedFiles)
	}
	prompt := buildSiftExpandPrompt(mode, target, allowPaths, habitProfile, rubric, parent, parentFailures)
	output, usage, refusals, turnErr := candWS.unattendedWithEdits(ctx, "si expand", w.siftExpandAgent(), api.Turn{
		Text:     "SIFT self-improvement expansion",
		Prompt:   prompt,
		MaxTurns: 18,
		Timeout:  6 * time.Minute,
	})
	if turnErr != nil && !errors.Is(turnErr, api.ErrMaxTurns) {
		return sift.CandidatePatch{Usage: usage}, turnErr
	}

	changed, files, err := w.validateAndCommitCandidate(ctx, wt.Path, mode, allowPaths, parent.ID)
	if err != nil {
		if len(refusals) > 0 {
			return sift.CandidatePatch{Usage: usage}, fmt.Errorf("%w (refused tools: %s)", err, strings.Join(refusals, ", "))
		}
		return sift.CandidatePatch{Usage: usage}, err
	}
	summary := cmp.Or(strings.TrimSpace(firstSummaryLine(output)), fmt.Sprintf("edited %s", strings.Join(changed, ", ")))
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

func (w *Workspace) validateAndCommitCandidate(ctx context.Context, wtPath, mode string, allowPaths []string, parentID int) ([]string, map[string]string, error) {
	changed, err := gitChangedPaths(ctx, wtPath)
	if err != nil {
		return nil, nil, err
	}
	if err := sift.ValidatePatchPaths(mode, changed, allowPaths, nil, w.agents.IsBuiltin); err != nil {
		return nil, nil, err
	}
	if err := gitRejectWorktreeSymlinks(wtPath, changed); err != nil {
		return nil, nil, err
	}
	if err := gitCommitPaths(ctx, wtPath, changed, fmt.Sprintf("sift: candidate from node %d", parentID)); err != nil {
		return nil, nil, err
	}
	files := make(map[string]string, len(changed))
	for _, rel := range changed {
		if data, rerr := os.ReadFile(filepath.Join(wtPath, filepath.FromSlash(rel))); rerr == nil {
			files[rel] = string(data)
		}
	}
	return changed, files, nil
}

func (w *Workspace) siftEvalCodeCmd(ctx context.Context, node sift.Node, command, scoreFmt string, timeout time.Duration) (sift.EvalOutcome, error) {
	dir := cmp.Or(node.Worktree, w.Dir())
	sbCfg := w.settings().Sandbox
	sbCfg.AllowedPaths = slices.Clone(sbCfg.AllowedPaths)
	sbCfg.ReadOnlyPaths = slices.Clone(sbCfg.ReadOnlyPaths)
	sbCfg.BlockedPaths = slices.Clone(sbCfg.BlockedPaths)
	sbCfg.HiddenPaths = slices.Clone(sbCfg.HiddenPaths)
	sbCfg.ShellWritablePaths = slices.Clone(sbCfg.ShellWritablePaths)
	if dir != w.Dir() && !slices.Contains(sbCfg.ReadOnlyPaths, w.Dir()) {
		sbCfg.ReadOnlyPaths = append(sbCfg.ReadOnlyPaths, w.Dir())
	}
	sb, err := tools.BuildOSSandboxForDir(dir, sbCfg, sbCfg.BlockedPaths)
	if err != nil {
		return sift.EvalOutcome{}, err
	}
	env := &tools.ExecEnv{
		Sandbox:  sb,
		ScrubEnv: sbCfg.ScrubEnv,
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
	evalWS := w
	if node.Worktree != "" {
		opened, err := w.openSiftCandidateWorkspace(ctx, node.Worktree, codingModel, "")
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
		results, err := w.runSiftHarnessTrial(ctx, evalWS, e, skillTarget)
		if err != nil {
			return sift.EvalOutcome{}, err
		}
		score := accumulateSiftTrialResults(results, t == 0, &totalUsage, &failBuf)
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

const siftEvalCaseConcurrency = 4

// runSiftEvalTasks executes fn(i) for i in [0, n) using a bounded worker pool
// and stores each outcome at its pre-allocated index so result ordering stays
// deterministic.
func runSiftEvalTasks(n int, fn func(int) api.EvalResult) []api.EvalResult {
	results := make([]api.EvalResult, n)
	if n == 0 {
		return results
	}
	workers := min(siftEvalCaseConcurrency, n)
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				results[idx] = fn(idx)
			}
		}()
	}
	wg.Wait()
	return results
}

func (w *Workspace) runSiftHarnessTrial(ctx context.Context, evalWS *Workspace, e evals.Eval, skillTarget string) ([]api.EvalResult, error) {
	if skillTarget != "" {
		return w.runSiftSkillTrial(ctx, evalWS, skillTarget)
	}
	scorerFn, err := evalWS.evalScorer(ctx, e)
	if err != nil {
		return nil, err
	}
	agents := e.Agents
	if len(agents) == 0 {
		agents = []string{evalWS.engine.ActiveAgent()}
	}
	note := evalWS.evalSkillNote(e.Skills)
	type caseTask struct {
		c  evals.Case
		ag string
	}
	tasks := make([]caseTask, 0, len(e.Cases)*len(agents))
	for _, c := range e.Cases {
		for _, ag := range agents {
			tasks = append(tasks, caseTask{c: c, ag: ag})
		}
	}
	return runSiftEvalTasks(len(tasks), func(i int) api.EvalResult {
		return evalWS.runEvalCase(ctx, e, tasks[i].c, tasks[i].ag, note, scorerFn)
	}), nil
}

func (w *Workspace) runSiftSkillTrial(ctx context.Context, evalWS *Workspace, skillTarget string) ([]api.EvalResult, error) {
	sk, ok := w.skills.Get(skillTarget)
	if !ok {
		return nil, fmt.Errorf("%w: skill %q", api.ErrUnknownEval, skillTarget)
	}
	if csk, ok := evalWS.skills.Get(skillTarget); ok {
		sk = csk
	}
	list := skills.Scenarios(sk)
	covering := evalWS.runnableSkillEvals(skillTarget)
	if len(list) == 0 && len(covering) == 0 {
		return nil, fmt.Errorf("%w: skill %q has no scenarios or covering evals", api.ErrEvalNotRunnable, skillTarget)
	}
	agent, _ := evalWS.skillAgent(sk, "")
	tasks := make([]func() api.EvalResult, 0, len(list))
	if len(list) > 0 {
		scorerFn, err := evalWS.evalScorer(ctx, evals.Eval{Near: evals.Judge})
		if err != nil {
			return nil, err
		}
		for _, sc := range list {
			tasks = append(tasks, func() api.EvalResult {
				return evalWS.runScenario(ctx, sk, sc, agent, scorerFn)
			})
		}
	}
	for _, ce := range covering {
		scorerFn, err := evalWS.evalScorer(ctx, ce)
		if err != nil {
			return nil, err
		}
		agents := ce.Agents
		if len(agents) == 0 {
			agents = []string{agent}
		}
		note := evalWS.evalSkillNote(ce.Skills)
		for _, c := range ce.Cases {
			for _, ag := range agents {
				tasks = append(tasks, func() api.EvalResult {
					return evalWS.runEvalCase(ctx, ce, c, ag, note, scorerFn)
				})
			}
		}
	}
	return runSiftEvalTasks(len(tasks), func(i int) api.EvalResult {
		return tasks[i]()
	}), nil
}

func accumulateSiftTrialResults(results []api.EvalResult, collectFailures bool, totalUsage *api.Usage, failBuf *strings.Builder) float64 {
	passed := 0
	for _, r := range results {
		totalUsage.Calls += max(1, r.Calls)
		totalUsage.Input += r.InputTokens
		totalUsage.Output += r.OutputTokens
		totalUsage.Cached += r.CachedTokens
		totalUsage.CostUSD += r.CostUSD
		if r.Status == api.EvalPass {
			passed++
		} else if collectFailures && failBuf.Len() < 2000 {
			fmt.Fprintf(failBuf, "- %s (%s): %s\n", r.Case, r.Status, r.Reason)
		}
	}
	totalUsage.Priced = true
	if len(results) == 0 {
		return 0
	}
	return float64(passed) / float64(len(results))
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
	var mu sync.Mutex
	var refusals []string
	decide := func(_ context.Context, req api.ApprovalRequest) (api.Decision, error) {
		if req.Kind == api.ActionWrite || req.Kind == api.ActionDelete {
			return api.DecisionOnce, nil
		}
		mu.Lock()
		refusals = append(refusals, req.Tool)
		mu.Unlock()
		return api.DecisionDeny, nil
	}
	res, err := w.run(tools.Unattended(ctx, decide), rec.ID, turn{Turn: t, agent: agent}, func(api.Event) {}, st, runtime.WithAgent(agent))
	mu.Lock()
	defer mu.Unlock()
	return res.Output, w.engine.Usage(rec.ID), slices.Clone(refusals), err
}

func buildSiftExpandPrompt(mode, target string, allowPaths []string, profile sift.HabitProfile, rubric sift.SkillRubric, parent sift.Node, failures string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are performing a focused SIFT self-improvement step (mode=%s, target=%s, parent node=%d, accuracy=%.3f).\n",
		mode, target, parent.ID, parent.Accuracy)
	b.WriteString("Shell, network, and MCP tools are disabled in this expansion step; use file read/search/edit tools directly.\n")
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
	if mode == sift.ModeMetaEval {
		// Meta-Eval expansion instructions (Implements: SIFTA-02).
		b.WriteString("\nImprove the eval suite or skill scenarios strictly within the allow-list to increase instruction/edge-case coverage, discriminative power against known failure modes, non-redundancy, and unambiguous expected outputs. Do NOT make tests trivially passable and do NOT modify the agent, skill, or code under test. End with a 1-sentence summary of your edit.")
	} else {
		b.WriteString("\nMake one minimal, high-leverage improvement targeting the root cause or template inconsistency. Do not touch eval suites, skill scenarios, specs, or files outside the allow-list. End with a 1-sentence summary of your edit.")
	}
	return b.String()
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
