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

// Package sift implements Recursive Self-Improvement via Fast Tree-search
// (arXiv:2609.19526v1): regularized Bradley-Terry ranking, disaggregated
// asynchronous expansion/evaluation, workspace habit & skill-rubric analysis,
// and hard USD budget enforcement (.agents/specs/016-sift-self-improvement.md).
package sift

import (
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
)

// Target modes for SIFT self-improvement runs (Implements: SIFT-04, SIFT-05, SIFTA-02).
const (
	ModeHarness  = "harness"
	ModeCode     = "code"
	ModeMetaEval = "meta_eval"
)

// Per-session /si setting keys (Implements: SIFT-13).
const (
	KeyEnabled           = "si:enabled"
	KeyNudge             = "si:nudge"
	KeyUseSkillRubrics   = "si:use_skill_rubrics"
	KeyCodingModel       = "si:coding_model"
	KeyExpandModel       = "si:expand_model"
	KeyJudgeModel        = "si:judge_model"
	KeyFrontierJudge     = "si:frontier_judge_model"
	KeyMaxCostUSD        = "si:max_cost_usd"
	KeyAllowUnpriced     = "si:allow_unpriced"
	KeyMaxNodes          = "si:max_nodes"
	KeyMaxComparisons    = "si:max_comparisons"
	KeyConsistencyTrials = "si:consistency_trials"
	KeyMaxWallTime       = "si:max_wall_time"
)

// Preset identifiers for model/budget recommendations (Implements: SIFT-12).
const (
	PresetBudget   = "budget"
	PresetBalanced = "balanced"
	PresetThorough = "thorough"
)

// Settings holds per-session or per-run overrides for SIFT self-improvement
// (Implements: SIFT-13). Unset fields defer to global [self_improve] config.
type Settings struct {
	Enabled            *bool   `json:"enabled,omitempty"`
	Nudge              *bool   `json:"nudge,omitempty"`
	UseSkillRubrics    *bool   `json:"use_skill_rubrics,omitempty"`
	CodingModel        string  `json:"coding_model,omitempty"`
	ExpandModel        string  `json:"expand_model,omitempty"`
	JudgeModel         string  `json:"judge_model,omitempty"`
	FrontierJudgeModel string  `json:"frontier_judge_model,omitempty"`
	MaxCostUSD         float64 `json:"max_cost_usd,omitempty"`
	AllowUnpriced      *bool   `json:"allow_unpriced,omitempty"`
	MaxNodes           int     `json:"max_nodes,omitempty"`
	MaxComparisons     int     `json:"max_comparisons,omitempty"`
	ConsistencyTrials  int     `json:"consistency_trials,omitempty"`
	MaxWallTime        string  `json:"max_wall_time,omitempty"`
}

func boolPtr(v bool) *bool { return &v }

func cloneBool(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// Clone returns a deep copy of s so pointer fields cannot alias across callers.
func (s Settings) Clone() Settings {
	s.Enabled = cloneBool(s.Enabled)
	s.Nudge = cloneBool(s.Nudge)
	s.UseSkillRubrics = cloneBool(s.UseSkillRubrics)
	s.AllowUnpriced = cloneBool(s.AllowUnpriced)
	return s
}

// Resolve overlays s onto base ([self_improve] config) and fills defaults
// (Implements: SIFT-09, SIFT-13).
func (s Settings) Resolve(base config.SelfImproveConfig) Settings {
	b := base.Resolve()
	out := Settings{
		Enabled:            boolPtr(b.Enabled),
		Nudge:              boolPtr(b.NudgeEnabled()),
		UseSkillRubrics:    boolPtr(b.UseSkillRubricsEnabled()),
		CodingModel:        b.CodingModel,
		ExpandModel:        b.ExpandModel,
		JudgeModel:         b.JudgeModel,
		FrontierJudgeModel: b.FrontierJudgeModel,
		MaxCostUSD:         b.MaxCostUSD,
		AllowUnpriced:      boolPtr(b.AllowUnpriced),
		MaxNodes:           b.MaxNodes,
		MaxComparisons:     b.MaxComparisons,
		ConsistencyTrials:  b.ConsistencyTrials,
		MaxWallTime:        b.MaxWallTime,
	}
	if s.Enabled != nil {
		out.Enabled = boolPtr(*s.Enabled)
	}
	if s.Nudge != nil {
		out.Nudge = boolPtr(*s.Nudge)
	}
	if s.UseSkillRubrics != nil {
		out.UseSkillRubrics = boolPtr(*s.UseSkillRubrics)
	}
	if v := strings.TrimSpace(s.CodingModel); v != "" {
		out.CodingModel = cleanModelOverride(v)
	}
	if v := strings.TrimSpace(s.ExpandModel); v != "" {
		out.ExpandModel = cleanModelOverride(v)
	}
	if v := strings.TrimSpace(s.JudgeModel); v != "" {
		out.JudgeModel = cleanModelOverride(v)
	}
	if v := strings.TrimSpace(s.FrontierJudgeModel); v != "" {
		out.FrontierJudgeModel = cleanModelOverride(v)
	}
	if s.MaxCostUSD > 0 {
		out.MaxCostUSD = s.MaxCostUSD
	}
	if s.AllowUnpriced != nil {
		out.AllowUnpriced = boolPtr(*s.AllowUnpriced)
	}
	if s.MaxNodes > 0 {
		out.MaxNodes = s.MaxNodes
	}
	if s.MaxComparisons > 0 {
		out.MaxComparisons = min(s.MaxComparisons, config.MaxSelfImproveComparisons)
	}
	if s.ConsistencyTrials > 0 {
		out.ConsistencyTrials = s.ConsistencyTrials
	}
	if v := strings.TrimSpace(s.MaxWallTime); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			out.MaxWallTime = v
		}
	}
	return out
}

func cleanModelOverride(v string) string {
	if strings.EqualFold(v, "auto") || strings.EqualFold(v, "default") {
		return ""
	}
	return v
}

// IsEnabled reports whether /si is enabled in s.
func (s Settings) IsEnabled() bool { return s.Enabled != nil && *s.Enabled }

// NudgeEnabled reports whether proactive post-turn nudges are enabled.
func (s Settings) NudgeEnabled() bool { return s.Nudge == nil || *s.Nudge }

// UseSkillRubricsEnabled reports whether code-review and stack skill rubrics
// are enabled.
func (s Settings) UseSkillRubricsEnabled() bool {
	return s.UseSkillRubrics == nil || *s.UseSkillRubrics
}

// AllowUnpricedModels reports whether unpriced models are allowed.
func (s Settings) AllowUnpricedModels() bool {
	return s.AllowUnpriced != nil && *s.AllowUnpriced
}

// WallDuration returns the parsed MaxWallTime or the default 30m duration.
func (s Settings) WallDuration() time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s.MaxWallTime)); err == nil && d > 0 {
		return d
	}
	return 30 * time.Minute
}

// Preset describes a recommended node/comparison/budget configuration.
type Preset struct {
	Name              string
	MaxNodes          int
	MaxComparisons    int
	ConsistencyTrials int
	MaxCostUSD        float64
}

// Presets returns the three standard recommendation profiles scaled to budget.
func Presets(maxCostUSD float64) []Preset {
	if maxCostUSD <= 0 {
		maxCostUSD = config.DefaultSelfImproveMaxCostUSD
	}
	return []Preset{
		{Name: PresetBudget, MaxNodes: 6, MaxComparisons: 4, ConsistencyTrials: 1, MaxCostUSD: min(maxCostUSD, 1.50)},
		{Name: PresetBalanced, MaxNodes: 12, MaxComparisons: 6, ConsistencyTrials: 1, MaxCostUSD: maxCostUSD},
		{Name: PresetThorough, MaxNodes: 20, MaxComparisons: 8, ConsistencyTrials: 2, MaxCostUSD: maxCostUSD},
	}
}

// NormalizeAllowPaths returns trimmed, non-empty path globs.
func NormalizeAllowPaths(globs []string) []string {
	var out []string
	for _, g := range globs {
		g = strings.TrimSpace(g)
		if g != "" && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}
