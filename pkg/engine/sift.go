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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/harness"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
)

const (
	siftEstExpandTokensIn  = 6000
	siftEstExpandTokensOut = 2000
	siftEstJudgeTokensIn   = 5000
	siftEstJudgeTokensOut  = 300
	siftEstEvalCaseIn      = 3500
	siftEstEvalCaseOut     = 800
	siftDefaultRubricBytes = 4096
)

type siftState struct {
	LastScheduled time.Time `json:"last_scheduled,omitzero"`
	Skipped       string    `json:"skipped,omitempty"`
	LastCost      float64   `json:"last_cost,omitempty"`
	Nudged        time.Time `json:"nudged,omitzero"`
	Snoozed       time.Time `json:"snoozed,omitzero"`
}

func (w *Workspace) siftBase() config.SelfImproveConfig {
	if cfg := w.settings(); cfg != nil {
		return cfg.SelfImprove
	}
	return config.DefaultConfig().SelfImprove
}

func (w *Workspace) siftStatePath() string {
	return filepath.Join(w.StorageDir(), "sift", w.storeID()+".json")
}

func (w *Workspace) siftState() siftState {
	var st siftState
	if data, err := os.ReadFile(w.siftStatePath()); err == nil {
		_ = json.Unmarshal(data, &st)
	}
	return st
}

func (w *Workspace) updateSiftState(change func(*siftState)) {
	harnessStateMu.Lock()
	defer harnessStateMu.Unlock()
	st := w.siftState()
	change(&st)
	data, _ := json.Marshal(st)
	_ = atomicfile.MkdirWrite(w.siftStatePath(), data, 0o700, 0o644)
}

// SessionSelfImprove returns conversation id's SIFT self-improvement settings
// resolved against global [self_improve] config (Implements: SIFT-13).
func (w *Workspace) SessionSelfImprove(_ context.Context, id string) (api.SelfImproveSettings, error) {
	stored, err := w.storage.SelfImprove(id)
	if err != nil {
		return api.SelfImproveSettings{}, sessionErr(id, err)
	}
	return siftAPI(stored, w.siftBase()), nil
}

// SetSessionSelfImprove validates and persists conversation id's /si settings
// (Implements: SIFT-12, SIFT-13).
func (w *Workspace) SetSessionSelfImprove(_ context.Context, id string, s api.SelfImproveSettings) (api.SelfImproveSettings, error) {
	if s.MaxCostUSD < 0 {
		return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: fmt.Errorf("self_improve.max_cost_usd must not be negative (got %.2f)", s.MaxCostUSD)}
	}
	if s.MaxNodes < 0 {
		return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: fmt.Errorf("self_improve.max_nodes must not be negative (got %d)", s.MaxNodes)}
	}
	if s.MaxComparisons < 0 || s.MaxComparisons > config.MaxSelfImproveComparisons {
		return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: fmt.Errorf("self_improve.max_comparisons must be between 0 and %d (got %d)", config.MaxSelfImproveComparisons, s.MaxComparisons)}
	}
	if s.ConsistencyTrials < 0 {
		return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: fmt.Errorf("self_improve.consistency_trials must not be negative (got %d)", s.ConsistencyTrials)}
	}
	if wt := strings.TrimSpace(s.MaxWallTime); wt != "" {
		if d, err := time.ParseDuration(wt); err != nil || d <= 0 {
			return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: fmt.Errorf("self_improve.max_wall_time = %q must be a positive duration", wt)}
		}
	}
	for role, ref := range map[string]string{
		"coding":         s.CodingModel,
		"expand":         s.ExpandModel,
		"judge":          s.JudgeModel,
		"frontier_judge": s.FrontierJudgeModel,
	} {
		if err := validateTierModelRef("self_improve."+role, ref); err != nil {
			return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: err}
		}
	}

	enabled := s.Enabled
	nudge := s.Nudge
	useSkills := s.UseSkillRubrics
	allowUnpriced := s.AllowUnpriced
	stored := sift.Settings{
		Enabled:            &enabled,
		Nudge:              &nudge,
		UseSkillRubrics:    &useSkills,
		CodingModel:        strings.TrimSpace(s.CodingModel),
		ExpandModel:        strings.TrimSpace(s.ExpandModel),
		JudgeModel:         strings.TrimSpace(s.JudgeModel),
		FrontierJudgeModel: strings.TrimSpace(s.FrontierJudgeModel),
		MaxCostUSD:         s.MaxCostUSD,
		AllowUnpriced:      &allowUnpriced,
		MaxNodes:           s.MaxNodes,
		MaxComparisons:     s.MaxComparisons,
		ConsistencyTrials:  s.ConsistencyTrials,
		MaxWallTime:        strings.TrimSpace(s.MaxWallTime),
	}
	if err := w.storage.SetSelfImprove(id, stored); err != nil {
		return api.SelfImproveSettings{}, sessionErr(id, err)
	}
	return siftAPI(stored, w.siftBase()), nil
}

func siftAPI(s sift.Settings, base config.SelfImproveConfig) api.SelfImproveSettings {
	r := s.Resolve(base)
	return api.SelfImproveSettings{
		Enabled:            r.IsEnabled(),
		Nudge:              r.NudgeEnabled(),
		UseSkillRubrics:    r.UseSkillRubricsEnabled(),
		CodingModel:        r.CodingModel,
		ExpandModel:        r.ExpandModel,
		JudgeModel:         r.JudgeModel,
		FrontierJudgeModel: r.FrontierJudgeModel,
		MaxCostUSD:         r.MaxCostUSD,
		AllowUnpriced:      r.AllowUnpricedModels(),
		MaxNodes:           r.MaxNodes,
		MaxComparisons:     r.MaxComparisons,
		ConsistencyTrials:  r.ConsistencyTrials,
		MaxWallTime:        r.MaxWallTime,
	}
}

func apiToSiftSettings(s api.SelfImproveSettings) sift.Settings {
	enabled := s.Enabled
	nudge := s.Nudge
	useSkills := s.UseSkillRubrics
	allowUnpriced := s.AllowUnpriced
	return sift.Settings{
		Enabled:            &enabled,
		Nudge:              &nudge,
		UseSkillRubrics:    &useSkills,
		CodingModel:        strings.TrimSpace(s.CodingModel),
		ExpandModel:        strings.TrimSpace(s.ExpandModel),
		JudgeModel:         strings.TrimSpace(s.JudgeModel),
		FrontierJudgeModel: strings.TrimSpace(s.FrontierJudgeModel),
		MaxCostUSD:         s.MaxCostUSD,
		AllowUnpriced:      &allowUnpriced,
		MaxNodes:           s.MaxNodes,
		MaxComparisons:     s.MaxComparisons,
		ConsistencyTrials:  s.ConsistencyTrials,
		MaxWallTime:        strings.TrimSpace(s.MaxWallTime),
	}
}

// resolveSiftRoleModel resolves a role's model reference (explicit model,
// provider/model, tier alias lightweight|mid|frontier, or defaultTier).
func (w *Workspace) resolveSiftRoleModel(cfg *config.Config, ref, defaultTier string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" || strings.EqualFold(ref, "auto") || strings.EqualFold(ref, "default") {
		ref = defaultTier
	}
	if tiers.ValidTier(strings.ToLower(ref)) {
		if m := runtime.ResolveTierRef(cfg, tiers.Settings{}, runtime.DefaultProvider(cfg), cfg.ModelName(), strings.ToLower(ref), w.listedModelIDs()); m != "" {
			return m
		}
		return cfg.ModelName()
	}
	return ref
}

func (w *Workspace) modelCallEstimateUSD(model string, inTok, outTok int64) (float64, bool) {
	if strings.TrimSpace(model) == "" {
		return 0, false
	}
	price, ok := w.engine.PriceOf(model)
	if !ok {
		return 0, false
	}
	usd := (float64(inTok)*price.InputPerMTok + float64(outTok)*price.OutputPerMTok) / 1e6
	return usd, true
}

func (w *Workspace) resolveSelfImproveTarget(target, mode string) (resolvedTarget, resolvedMode string, customTarget *config.SelfImproveTarget) {
	cfg := w.settings()
	t := strings.TrimSpace(target)
	if t == "" {
		t = "habits"
	}
	if name, ok := strings.CutPrefix(t, "target:"); ok {
		t = name
	}
	if cfg != nil {
		if tgt, ok := cfg.SelfImprove.Targets[t]; ok {
			m := strings.ToLower(strings.TrimSpace(tgt.Mode))
			if m == "" {
				if strings.TrimSpace(tgt.EvalCmd) != "" {
					m = sift.ModeCode
				} else {
					m = sift.ModeHarness
				}
			}
			return t, m, &tgt
		}
	}
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = sift.ModeHarness
	}
	return t, m, nil
}

func (w *Workspace) evalCaseCountForTarget(target, mode string) int {
	if mode == sift.ModeCode {
		return 1
	}
	if skill, ok := strings.CutPrefix(target, api.SkillEvalPrefix); ok {
		if sc, err := w.SkillScenarios(skill); err == nil && len(sc) > 0 {
			return len(sc)
		}
		return 3
	}
	if target == "habits" || target == "prompts" {
		return 6
	}
	if e, _, err := w.eval(target); err == nil && len(e.Cases) > 0 {
		return len(e.Cases)
	}
	return 5
}

// RecommendSelfImprove resolves per-role models, checks organization model
// policy and pricing, and computes pre-flight phase USD estimates
// (Implements: SIFT-12).
func (w *Workspace) RecommendSelfImprove(_ context.Context, req api.SelfImproveRecommendRequest) (api.SelfImproveRecommendation, error) {
	cfg := w.settings()
	var sess sift.Settings
	if req.SessionID != "" && w.storage != nil {
		if stored, err := w.storage.SelfImprove(req.SessionID); err == nil {
			sess = stored
		}
	}
	resolved := sess.Resolve(w.siftBase())
	ov := req.Overrides
	if ov.CodingModel != "" {
		resolved.CodingModel = ov.CodingModel
	}
	if ov.ExpandModel != "" {
		resolved.ExpandModel = ov.ExpandModel
	}
	if ov.JudgeModel != "" {
		resolved.JudgeModel = ov.JudgeModel
	}
	if ov.FrontierJudgeModel != "" {
		resolved.FrontierJudgeModel = ov.FrontierJudgeModel
	}
	if ov.MaxCostUSD > 0 {
		resolved.MaxCostUSD = ov.MaxCostUSD
	}
	if ov.MaxNodes > 0 {
		resolved.MaxNodes = ov.MaxNodes
	}
	if ov.MaxComparisons > 0 {
		resolved.MaxComparisons = min(ov.MaxComparisons, config.MaxSelfImproveComparisons)
	}
	if ov.ConsistencyTrials > 0 {
		resolved.ConsistencyTrials = ov.ConsistencyTrials
	}

	target, mode, _ := w.resolveSelfImproveTarget(req.Target, req.Mode)
	codingModel := w.resolveSiftRoleModel(cfg, resolved.CodingModel, tiers.Lightweight)
	expandModel := w.resolveSiftRoleModel(cfg, resolved.ExpandModel, tiers.Mid)
	judgeModel := w.resolveSiftRoleModel(cfg, resolved.JudgeModel, tiers.Frontier)
	frontierJudge := ""
	if resolved.FrontierJudgeModel != "" {
		frontierJudge = w.resolveSiftRoleModel(cfg, resolved.FrontierJudgeModel, tiers.Frontier)
	}

	var warnings []string
	for role, m := range map[string]string{"coding": codingModel, "expand": expandModel, "judge": judgeModel, "frontier_judge": frontierJudge} {
		if m == "" {
			continue
		}
		prov, name := runtime.ParseModelRef(m, runtime.DefaultProvider(cfg))
		if _, patterns := cfg.Org.Policy.OwnProvider(prov); len(patterns) > 0 && !config.ModelAllowed(name, patterns) {
			warnings = append(warnings, fmt.Sprintf("%s model %q is disallowed by organization policy", role, m))
		}
	}

	cases := w.evalCaseCountForTarget(target, mode)
	trials := max(1, resolved.ConsistencyTrials)
	expUnit, expPriced := w.modelCallEstimateUSD(expandModel, siftEstExpandTokensIn, siftEstExpandTokensOut)
	jdgUnit, jdgPriced := w.modelCallEstimateUSD(judgeModel, siftEstJudgeTokensIn, siftEstJudgeTokensOut)
	codCaseUnit, codPriced := w.modelCallEstimateUSD(codingModel, siftEstEvalCaseIn, siftEstEvalCaseOut)
	frontPriced := true
	if frontierJudge != "" {
		_, frontPriced = w.modelCallEstimateUSD(frontierJudge, siftEstJudgeTokensIn, siftEstJudgeTokensOut)
	}
	if !codPriced {
		warnings = append(warnings, fmt.Sprintf("coding model %q has no price; configure [pricing] or allow_unpriced", codingModel))
	}
	if !expPriced {
		warnings = append(warnings, fmt.Sprintf("expand model %q has no price; configure [pricing] or allow_unpriced", expandModel))
	}
	if !jdgPriced {
		warnings = append(warnings, fmt.Sprintf("judge model %q has no price; configure [pricing] or allow_unpriced", judgeModel))
	}
	if frontierJudge != "" && !frontPriced {
		warnings = append(warnings, fmt.Sprintf("frontier_judge model %q has no price", frontierJudge))
	}

	evalNodeUnit := codCaseUnit * float64(cases*trials)
	if mode == sift.ModeCode {
		// Code-Benchmark commands run locally in sandbox without coding-model calls.
		evalNodeUnit = 0
		codPriced = true
	}

	estimateFor := func(nodes, comps int) (exp, jdg, ev float64) {
		children := max(0, nodes-1)
		exp = expUnit * float64(children)
		jdg = jdgUnit * float64(children*comps)
		ev = evalNodeUnit * float64(nodes)
		return exp, jdg, ev
	}
	estExp, estJdg, estEv := estimateFor(resolved.MaxNodes, resolved.MaxComparisons)
	estTotal := estExp + estJdg + estEv
	if estTotal > resolved.MaxCostUSD {
		warnings = append(warnings, fmt.Sprintf("estimated cost ($%.2f) exceeds max_cost_usd ($%.2f); SIFT will stop at the $%.2f cap", estTotal, resolved.MaxCostUSD, resolved.MaxCostUSD))
	}

	var presets []api.SelfImprovePreset
	for _, p := range sift.Presets(resolved.MaxCostUSD) {
		pe, pj, pev := estimateFor(p.MaxNodes, p.MaxComparisons)
		presets = append(presets, api.SelfImprovePreset{
			Name:              p.Name,
			MaxNodes:          p.MaxNodes,
			MaxComparisons:    p.MaxComparisons,
			ConsistencyTrials: p.ConsistencyTrials,
			MaxCostUSD:        p.MaxCostUSD,
			EstCostUSD:        pe + pj + pev,
		})
	}

	cmd := fmt.Sprintf("/si run %s budget %.2f nodes %d coding %s expand %s judge %s",
		target, resolved.MaxCostUSD, resolved.MaxNodes, codingModel, expandModel, judgeModel)

	return api.SelfImproveRecommendation{
		Target:             target,
		Mode:               mode,
		CodingModel:        codingModel,
		ExpandModel:        expandModel,
		JudgeModel:         judgeModel,
		FrontierJudgeModel: frontierJudge,
		CodingPriced:       codPriced,
		ExpandPriced:       expPriced,
		JudgePriced:        jdgPriced,
		FrontierPriced:     frontPriced,
		EstExpandUSD:       estExp,
		EstJudgeUSD:        estJdg,
		EstEvalUSD:         estEv,
		EstTotalUSD:        estTotal,
		MaxCostUSD:         resolved.MaxCostUSD,
		MaxNodes:           resolved.MaxNodes,
		MaxComparisons:     resolved.MaxComparisons,
		ConsistencyTrials:  trials,
		Warnings:           warnings,
		Presets:            presets,
		Command:            cmd,
	}, nil
}

// detectWorkspaceStack inspects root for language/build markers without deep walks.
func (w *Workspace) detectWorkspaceStack() []string {
	dir := w.Dir()
	checks := []struct {
		file  string
		label string
	}{
		{"go.mod", "go"},
		{"MODULE.bazel", "bazel"},
		{"BUILD.bazel", "bazel"},
		{"package.json", "typescript"},
		{"tsconfig.json", "typescript"},
		{"pyproject.toml", "python"},
		{"requirements.txt", "python"},
		{"Cargo.toml", "rust"},
	}
	var stack []string
	for _, c := range checks {
		if _, err := os.Stat(filepath.Join(dir, c.file)); err == nil && !slices.Contains(stack, c.label) {
			stack = append(stack, c.label)
		}
	}
	return stack
}

// buildHabitProfile deterministically gathers workspace stack, remember
// preferences, .agents/EXPERIENCE.md, and patterned HarnessEvidence including
// repeated /tiers verify code-review findings (Implements: SIFT-06, SIFT-08).
func (w *Workspace) buildHabitProfile() sift.HabitProfile {
	var prefs []string
	if notes, err := memory.Notes(memory.NotesDir(w.Dir())); err == nil {
		for _, n := range notes {
			if n.Kind == memory.NotePreference || n.Kind == memory.NoteCorrection {
				prefs = append(prefs, fmt.Sprintf("[%s] %s", n.Kind, n.Text))
			}
		}
	}
	var exp string
	if data, err := os.ReadFile(filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md")); err == nil {
		exp = string(data)
	}
	return sift.BuildHabitProfile(sift.HabitInputs{
		Stack:       w.detectWorkspaceStack(),
		Preferences: prefs,
		Experience:  exp,
		Evidence:    w.HarnessEvidence(w.reflectSince()),
	})
}

// buildSiftSkillRubric assembles concise rubric bullets from the active
// code-review skill and matching language/stack skills (Implements: SIFT-07).
func (w *Workspace) buildSiftSkillRubric(changedPaths []string) sift.SkillRubric {
	if w.skills == nil {
		return sift.SkillRubric{}
	}
	want := []string{"code-review", "testing-tdd"}
	for _, lang := range w.detectWorkspaceStack() {
		switch lang {
		case "go":
			want = append(want, "go")
		case "python":
			want = append(want, "python")
		case "typescript":
			want = append(want, "typescript", "react")
		}
	}
	for _, p := range changedPaths {
		low := strings.ToLower(p)
		switch {
		case strings.HasSuffix(low, ".go") && !slices.Contains(want, "go"):
			want = append(want, "go")
		case strings.HasSuffix(low, ".py") && !slices.Contains(want, "python"):
			want = append(want, "python")
		case (strings.HasSuffix(low, ".tsx") || strings.HasSuffix(low, ".jsx")) && !slices.Contains(want, "react"):
			want = append(want, "typescript", "react")
		case (strings.HasSuffix(low, ".ts") || strings.HasSuffix(low, ".js")) && !slices.Contains(want, "typescript"):
			want = append(want, "typescript")
		case strings.HasSuffix(low, ".sql") && !slices.Contains(want, "sql"):
			want = append(want, "sql")
		}
	}

	var names []string
	var buf strings.Builder
	for _, name := range want {
		sk, ok := w.skills.Get(name)
		if !ok {
			continue
		}
		names = append(names, name)
		fmt.Fprintf(&buf, "### Skill: %s\n%s\n", name, strings.TrimSpace(sk.Description))
		if name == "code-review" {
			if ref, err := sk.ReadScript("references/checklist.md"); err == nil {
				buf.WriteString(strings.TrimSpace(string(ref)) + "\n")
			}
		}
		if buf.Len() >= siftDefaultRubricBytes {
			break
		}
	}
	// Include any custom workspace skills tagged for review or style.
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

// offerSelfImprove emits a throttled, zero-spend post-turn /si run nudge with
// recommended models and budget when /si is enabled with nudges on and
// repeated failures, corrections, or verifyDiff findings occur (Implements: SIFT-14).
func (w *Workspace) offerSelfImprove(sessionID string, on func(api.Event), now time.Time) {
	if on == nil || sessionID == "" {
		return
	}
	si, err := w.SessionSelfImprove(context.Background(), sessionID)
	if err != nil || !si.Enabled || !si.Nudge {
		return
	}
	st := w.siftState()
	if now.Before(st.Snoozed) || now.Sub(st.Nudged) < reflectNudgeEvery {
		return
	}
	w.evidenceMu.Lock()
	recent := now.Sub(w.siftChecked) < reflectRecheck
	if !recent {
		w.siftChecked = now
	}
	w.evidenceMu.Unlock()
	if recent {
		return
	}
	ev := w.HarnessEvidence(w.reflectSince())
	threshold := max(1, w.cfg.Harness.ReflectThreshold)
	if ev.NoAudit || ev.Score() < threshold {
		return
	}
	target := "habits"
	reason := fmt.Sprintf("%d recurring patterns (score %d)", ev.Patterns(), ev.Score())
	for _, it := range ev.Items {
		if it.Patterned() && it.Kind == harness.Review {
			reason = fmt.Sprintf("%d recurring patterns including %dx verify_diff review findings", ev.Patterns(), it.Count)
			break
		}
	}
	rec, err := w.RecommendSelfImprove(context.Background(), api.SelfImproveRecommendRequest{
		SessionID: sessionID,
		Target:    target,
	})
	if err != nil {
		return
	}
	say := false
	w.updateSiftState(func(s *siftState) {
		if say = now.Sub(s.Nudged) >= reflectNudgeEvery && !now.Before(s.Snoozed); say {
			s.Nudged = now
		}
	})
	if say {
		on(api.Event{SelfImprove: &api.SelfImproveDue{
			Target:      rec.Target,
			Reason:      reason,
			Patterns:    ev.Patterns(),
			CodingModel: rec.CodingModel,
			ExpandModel: rec.ExpandModel,
			JudgeModel:  rec.JudgeModel,
			EstCostUSD:  rec.EstTotalUSD,
			MaxCostUSD:  rec.MaxCostUSD,
			Command:     rec.Command,
		}})
	}
}

// SnoozeSelfImprove holds off post-turn /si nudges for a week (Implements: SIFT-14).
func (w *Workspace) SnoozeSelfImprove(now time.Time) {
	w.updateSiftState(func(st *siftState) { st.Snoozed = now.Add(reflectSnooze) })
}

// SelfImproveDue reports whether user-configured [self_improve] schedule is due.
func (w *Workspace) SelfImproveDue(now time.Time) bool {
	cfg := w.siftBase()
	if !cfg.Enabled {
		return false
	}
	s := strings.TrimSpace(cfg.Schedule)
	if s == "" || strings.EqualFold(s, "off") {
		return false
	}
	sched, err := workers.ParseSchedule(s, "")
	if err != nil {
		why := "self_improve.schedule can't be read: " + err.Error()
		if w.siftState().Skipped != why {
			w.updateSiftState(func(st *siftState) { st.Skipped = why })
		}
		return false
	}
	st := w.siftState()
	if st.LastScheduled.IsZero() {
		w.updateSiftState(func(s *siftState) { s.LastScheduled = now })
		return false
	}
	return !sched.Next(st.LastScheduled).After(now)
}

// ScheduledSelfImprove executes a budget-capped SIFT run if enabled and new
// patterned failures exist since the previous scheduled run (Implements: SIFT-03, SIFT-09).
func (w *Workspace) ScheduledSelfImprove(ctx context.Context) error {
	start := time.Now()
	ev := w.HarnessEvidence(w.reflectSince())
	last := w.siftState().LastScheduled
	skip := ""
	switch {
	case !w.siftBase().Enabled:
		skip = "self_improve is disabled"
	case ev.NoAudit:
		skip = "the audit log is off"
	case !slices.ContainsFunc(ev.Items, func(it harness.Item) bool { return it.Patterned() && it.Last.After(last) }):
		skip = "nothing new to improve since the last scheduled SIFT run"
	}
	if skip != "" {
		w.updateSiftState(func(st *siftState) { st.LastScheduled, st.Skipped = start, skip })
		return nil
	}
	res, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{Target: "habits", Mode: sift.ModeHarness}, nil)
	w.updateSiftState(func(st *siftState) {
		st.LastScheduled, st.LastCost, st.Skipped = start, res.Cost.TotalUSD, ""
		if err != nil {
			st.Skipped = "it stopped: " + err.Error()
		}
	})
	return err
}
