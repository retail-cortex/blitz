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
	"fmt"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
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

type siftRoleRef struct {
	role string
	ref  string
}

func (w *Workspace) siftConfig() *config.Config {
	w.cfgMu.RLock()
	defer w.cfgMu.RUnlock()
	if w.cfg == nil {
		return config.DefaultConfig()
	}
	c := *w.cfg
	if w.mcpLive != nil {
		c.MCP.Servers = w.mcpLive
	}
	return &c
}

func (w *Workspace) siftBase() config.SelfImproveConfig {
	return w.siftConfig().SelfImprove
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
	if err := validateSelfImproveSettings(s); err != nil {
		return api.SelfImproveSettings{}, &api.InvalidSettingError{Err: err}
	}
	stored := apiToSiftSettings(s)
	if err := w.storage.SetSelfImprove(id, stored); err != nil {
		return api.SelfImproveSettings{}, sessionErr(id, err)
	}
	return siftAPI(stored, w.siftBase()), nil
}

func validateSelfImproveSettings(s api.SelfImproveSettings) error {
	if s.MaxCostUSD < 0 {
		return fmt.Errorf("self_improve.max_cost_usd must not be negative (got %.2f)", s.MaxCostUSD)
	}
	if s.MaxNodes < 0 {
		return fmt.Errorf("self_improve.max_nodes must not be negative (got %d)", s.MaxNodes)
	}
	if s.MaxComparisons < 0 || s.MaxComparisons > config.MaxSelfImproveComparisons {
		return fmt.Errorf("self_improve.max_comparisons must be between 0 and %d (got %d)", config.MaxSelfImproveComparisons, s.MaxComparisons)
	}
	if s.ConsistencyTrials < 0 {
		return fmt.Errorf("self_improve.consistency_trials must not be negative (got %d)", s.ConsistencyTrials)
	}
	if wt := strings.TrimSpace(s.MaxWallTime); wt != "" {
		if d, err := time.ParseDuration(wt); err != nil || d <= 0 {
			return fmt.Errorf("self_improve.max_wall_time = %q must be a positive duration", wt)
		}
	}
	for _, r := range []siftRoleRef{
		{"coding", s.CodingModel},
		{"expand", s.ExpandModel},
		{"judge", s.JudgeModel},
		{"frontier_judge", s.FrontierJudgeModel},
	} {
		if err := validateTierModelRef("self_improve."+r.role, r.ref); err != nil {
			return err
		}
	}
	return nil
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
	if rt, err := w.resolveSiftArtifact(target, mode, false); err == nil {
		return rt.target, rt.mode, rt.customTarget
	}
	t := strings.TrimSpace(target)
	if t == "" {
		t = sift.KindHabits
	}
	m := strings.ToLower(strings.TrimSpace(mode))
	if m == "" {
		m = sift.ModeHarness
	}
	return t, m, nil
}

func (w *Workspace) evalCaseCountForTarget(target, mode string) int {
	if mode == sift.ModeCode || mode == sift.ModeMetaEval {
		return 1
	}
	if at, err := sift.ParseArtifactTarget(target, false); err == nil && at.Typed {
		switch at.Kind {
		case sift.KindSkill:
			total := w.skillScenarioCount(at.Name)
			for _, e := range w.runnableSkillEvals(at.Name) {
				total += len(e.Cases)
			}
			if total > 0 {
				return total
			}
			return 3
		case sift.KindAgent:
			total := 0
			for _, e := range w.agentCoveringEvals(at.Name) {
				total += len(e.Cases)
			}
			if total > 0 {
				return total
			}
			return 5
		case sift.KindRule, sift.KindGuardrail:
			return 6
		case sift.KindWorkflow, sift.KindWorker, sift.KindCommand, sift.KindEval, sift.KindScenarios:
			return 1
		}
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
// policy and pricing, resolves typed artifact target metadata, and computes
// pre-flight phase USD estimates (Implements: SIFT-12, SIFTA-01, SIFTA-02, SIFTA-04).
func (w *Workspace) RecommendSelfImprove(_ context.Context, req api.SelfImproveRecommendRequest) (api.SelfImproveRecommendation, error) {
	cfg := w.siftConfig()
	resolved := w.resolveRecommendSettings(req)
	rt, err := w.resolveSiftArtifact(req.Target, req.Mode, req.IncludeSkillScripts)
	if err != nil {
		return api.SelfImproveRecommendation{}, err
	}
	target, mode := rt.target, rt.mode

	codingModel := w.resolveSiftRoleModel(cfg, resolved.CodingModel, tiers.Lightweight)
	expandModel := w.resolveSiftRoleModel(cfg, resolved.ExpandModel, tiers.Mid)
	judgeModel := w.resolveSiftRoleModel(cfg, resolved.JudgeModel, tiers.Frontier)
	frontierJudge := ""
	if resolved.FrontierJudgeModel != "" {
		frontierJudge = w.resolveSiftRoleModel(cfg, resolved.FrontierJudgeModel, tiers.Frontier)
	}

	roles := []siftRoleRef{
		{"coding", codingModel},
		{"expand", expandModel},
		{"judge", judgeModel},
		{"frontier_judge", frontierJudge},
	}
	warnings := append(siftRolePolicyWarnings(cfg, roles), rt.warnings...)
	if rt.requiresEvalCmd {
		warnings = append(warnings, fmt.Sprintf("target %q requires eval_cmd to evaluate candidates", target))
	}

	cases := w.evalCaseCountForTarget(target, mode)
	trials := max(1, resolved.ConsistencyTrials)
	rubricEval := mode == sift.ModeMetaEval || isDryRunArtifactKind(rt.artifact.Kind)
	pricing, priceWarnings := w.siftPhasePricing(mode, rubricEval, codingModel, expandModel, judgeModel, frontierJudge, cases, trials)
	warnings = append(warnings, priceWarnings...)

	estimateFor := func(nodes, comps int) (exp, jdg, ev float64) {
		children := max(0, nodes-1)
		return pricing.expUnit * float64(children), pricing.jdgUnit * float64(children*comps), pricing.evalNodeUnit * float64(nodes)
	}
	estExp, estJdg, estEv := estimateFor(resolved.MaxNodes, resolved.MaxComparisons)
	estTotal := estExp + estJdg + estEv
	if estTotal > resolved.MaxCostUSD {
		warnings = append(warnings, fmt.Sprintf("estimated cost ($%.2f) exceeds max_cost_usd ($%.2f); SIFT will stop at the $%.2f cap", estTotal, resolved.MaxCostUSD, resolved.MaxCostUSD))
	}

	return api.SelfImproveRecommendation{
		Target:             target,
		Mode:               mode,
		CodingModel:        codingModel,
		ExpandModel:        expandModel,
		JudgeModel:         judgeModel,
		FrontierJudgeModel: frontierJudge,
		CodingPriced:       pricing.codPriced,
		ExpandPriced:       pricing.expPriced,
		JudgePriced:        pricing.jdgPriced,
		FrontierPriced:     pricing.frontPriced,
		EstExpandUSD:       estExp,
		EstJudgeUSD:        estJdg,
		EstEvalUSD:         estEv,
		EstTotalUSD:        estTotal,
		MaxCostUSD:         resolved.MaxCostUSD,
		MaxNodes:           resolved.MaxNodes,
		MaxComparisons:     resolved.MaxComparisons,
		ConsistencyTrials:  trials,
		Warnings:           warnings,
		Presets:            buildSiftPresets(resolved.MaxCostUSD, estimateFor),
		Command:            fmt.Sprintf("/si run %s budget %.2f nodes %d coding %s expand %s judge %s", target, resolved.MaxCostUSD, resolved.MaxNodes, codingModel, expandModel, judgeModel),
		ArtifactKind:       rt.artifact.Kind,
		DefaultAllowPaths:  rt.defaultAllowPaths,
		EvalSource:         rt.evalSource,
		RequiresEvalCmd:    rt.requiresEvalCmd,
	}, nil
}

func (w *Workspace) resolveRecommendSettings(req api.SelfImproveRecommendRequest) sift.Settings {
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
	return resolved
}

func siftRolePolicyWarnings(cfg *config.Config, roles []siftRoleRef) []string {
	var warnings []string
	defaultProv := runtime.DefaultProvider(cfg)
	for _, r := range roles {
		if r.ref == "" {
			continue
		}
		prov, name := runtime.ParseModelRef(r.ref, defaultProv)
		if _, patterns := cfg.Org.Policy.OwnProvider(prov); len(patterns) > 0 && !config.ModelAllowed(name, patterns) {
			warnings = append(warnings, fmt.Sprintf("%s model %q is disallowed by organization policy", r.role, r.ref))
		}
	}
	return warnings
}

type siftPhasePriceInfo struct {
	expUnit      float64
	jdgUnit      float64
	evalNodeUnit float64
	codPriced    bool
	expPriced    bool
	jdgPriced    bool
	frontPriced  bool
}

func (w *Workspace) siftPhasePricing(mode string, rubricEval bool, codingModel, expandModel, judgeModel, frontierJudge string, cases, trials int) (siftPhasePriceInfo, []string) {
	expUnit, expPriced := w.modelCallEstimateUSD(expandModel, siftEstExpandTokensIn, siftEstExpandTokensOut)
	jdgUnit, jdgPriced := w.modelCallEstimateUSD(judgeModel, siftEstJudgeTokensIn, siftEstJudgeTokensOut)
	codCaseUnit, codPriced := w.modelCallEstimateUSD(codingModel, siftEstEvalCaseIn, siftEstEvalCaseOut)
	frontPriced := true
	if frontierJudge != "" {
		_, frontPriced = w.modelCallEstimateUSD(frontierJudge, siftEstJudgeTokensIn, siftEstJudgeTokensOut)
	}
	var warnings []string
	if !codPriced && mode == sift.ModeHarness && !rubricEval {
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
	switch {
	case mode == sift.ModeCode:
		evalNodeUnit = 0
		codPriced = true
	case rubricEval:
		evalNodeUnit = jdgUnit
		codPriced = true
	}
	return siftPhasePriceInfo{
		expUnit:      expUnit,
		jdgUnit:      jdgUnit,
		evalNodeUnit: evalNodeUnit,
		codPriced:    codPriced,
		expPriced:    expPriced,
		jdgPriced:    jdgPriced,
		frontPriced:  frontPriced,
	}, warnings
}

func buildSiftPresets(maxCostUSD float64, estimateFor func(nodes, comps int) (float64, float64, float64)) []api.SelfImprovePreset {
	raw := sift.Presets(maxCostUSD)
	presets := make([]api.SelfImprovePreset, 0, len(raw))
	for _, p := range raw {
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
	return presets
}

func (w *Workspace) resolveStartSiftSettings(req api.SelfImproveStartRequest) sift.Settings {
	var sess sift.Settings
	if req.SessionID != "" && w.storage != nil {
		if stored, err := w.storage.SelfImprove(req.SessionID); err == nil {
			sess = stored
		}
	}
	settings := apiToSiftSettings(req.Settings).Resolve(w.siftBase())
	settings.MaxCostUSD = inheritPositive(req.Settings.MaxCostUSD, sess.MaxCostUSD, settings.MaxCostUSD)
	settings.CodingModel = inheritString(req.Settings.CodingModel, sess.CodingModel, settings.CodingModel)
	settings.ExpandModel = inheritString(req.Settings.ExpandModel, sess.ExpandModel, settings.ExpandModel)
	settings.JudgeModel = inheritString(req.Settings.JudgeModel, sess.JudgeModel, settings.JudgeModel)
	settings.FrontierJudgeModel = inheritString(req.Settings.FrontierJudgeModel, sess.FrontierJudgeModel, settings.FrontierJudgeModel)
	settings.MaxNodes = inheritPositive(req.Settings.MaxNodes, sess.MaxNodes, settings.MaxNodes)
	return settings
}

func inheritString(reqVal, sessVal, resolvedVal string) string {
	if reqVal == "" && sessVal != "" {
		return sessVal
	}
	return resolvedVal
}

func inheritPositive[T ~int | ~float64](reqVal, sessVal, resolvedVal T) T {
	if reqVal == 0 && sessVal > 0 {
		return sessVal
	}
	return resolvedVal
}
