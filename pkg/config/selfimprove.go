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

package config

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Defaults for [self_improve] (.agents/specs/016-sift-self-improvement.md).
const (
	DefaultSelfImproveMaxCostUSD        = 5.00
	DefaultSelfImproveMaxNodes          = 12
	DefaultSelfImproveMaxComparisons    = 6
	MaxSelfImproveComparisons           = 10
	DefaultSelfImproveConsistencyTrials = 1
	DefaultSelfImproveMaxWallTime       = "30m"
	DefaultSelfImproveExpandConcurrency = 2
	DefaultSelfImproveEvalConcurrency   = 2
	DefaultSelfImproveEasyGateCases     = 2
	DefaultSelfImproveBTAlpha           = 1.0
	DefaultSelfImproveBTBeta            = 1.0
	DefaultSelfImproveBTEta             = 1.0
	DefaultSelfImproveBTLambda          = 0.5
)

// DefaultSelfImproveAllowPaths are the default harness and prompt-template
// paths SIFT may edit in Harness/Prompt-Template Mode (Implements: SIFT-04, SIFT-11).
var DefaultSelfImproveAllowPaths = []string{
	".agents/AGENTS.md",
	".agents/EXPERIENCE.md",
	".agents/agents/*.md",
	".agents/commands/*.md",
	".agents/skills/**/SKILL.md",
	".agents/rules/**",
}

// SelfImproveConfig configures opt-in SIFT recursive self-improvement
// ([self_improve]; Implements: SIFT-09). Only the user's own settings may
// set it: repository project files are ignored.
type SelfImproveConfig struct {
	// Enabled turns SIFT self-improvement on globally (default: false).
	Enabled bool `toml:"enabled"`
	// Nudge emits throttled post-turn /si run suggestions with model and
	// budget recommendations when repeated failures or corrections occur
	// while enabled (default: true when nil; Implements: SIFT-14).
	Nudge *bool `toml:"nudge"`
	// CodingModel is the model or tier alias (lightweight|mid|frontier) used
	// to run downstream eval and code tasks.
	CodingModel string `toml:"coding_model"`
	// ExpandModel is the model or tier alias used to diagnose failure traces
	// and author candidate patches.
	ExpandModel string `toml:"expand_model"`
	// JudgeModel is the model or tier alias used for pairwise full-file
	// Bradley-Terry judging.
	JudgeModel string `toml:"judge_model"`
	// FrontierJudgeModel optionally re-ranks the top-5 Bradley-Terry
	// frontier candidates with a stronger model.
	FrontierJudgeModel string `toml:"frontier_judge_model"`
	// MaxCostUSD caps total API spend per SIFT run in USD (default: 5.00;
	// Implements: SIFT-09, SIFT-10).
	MaxCostUSD float64 `toml:"max_cost_usd"`
	// AllowUnpriced permits models without known pricing in budget-capped
	// runs (default: false; Implements: SIFT-10).
	AllowUnpriced bool `toml:"allow_unpriced"`
	// MaxNodes caps the number of candidate archive nodes per run (default: 12).
	MaxNodes int `toml:"max_nodes"`
	// MaxComparisons caps pairwise judge comparisons per new node (default: 6,
	// hard max: 10).
	MaxComparisons int `toml:"max_comparisons"`
	// ConsistencyTrials repeats frontier evaluations N times and penalizes
	// pass-rate variance (default: 1).
	ConsistencyTrials int `toml:"consistency_trials"`
	// MaxWallTime caps wall-clock duration of a SIFT run (default: "30m").
	MaxWallTime string `toml:"max_wall_time"`
	// ExpandConcurrency caps parallel expansion workers (default: 2).
	ExpandConcurrency int `toml:"expand_concurrency"`
	// EvalConcurrency caps parallel full-eval workers (default: 2).
	EvalConcurrency int `toml:"eval_concurrency"`
	// EasyGateCases sets the fast subset size used to filter broken
	// patches before judging (default: 2).
	EasyGateCases int `toml:"easy_gate_cases"`
	// UseSkillRubrics injects the active code-review skill and matching
	// stack skills into pairwise judging and easy-gate audits (default: true
	// when nil; Implements: SIFT-07).
	UseSkillRubrics *bool `toml:"use_skill_rubrics"`
	// BTAlpha weights the Bradley-Terry rank in parent sampling and eval
	// priority (default: 1.0).
	BTAlpha float64 `toml:"bt_alpha"`
	// BTBeta weights the measured accuracy rank in parent sampling and eval
	// priority (default: 1.0).
	BTBeta float64 `toml:"bt_beta"`
	// BTEta weights the visit-count exploration penalty in parent sampling
	// (default: 1.0).
	BTEta float64 `toml:"bt_eta"`
	// BTLambda is the symmetric Bradley-Terry regularization pseudo-count
	// (default: 0.5).
	BTLambda float64 `toml:"bt_lambda"`
	// AllowPaths lists workspace-relative path globs SIFT may modify in
	// Harness/Prompt-Template Mode (default: DefaultSelfImproveAllowPaths).
	AllowPaths []string `toml:"allow_paths"`
	// Targets defines named user-configured Code-Benchmark targets.
	Targets map[string]SelfImproveTarget `toml:"targets"`
	// Schedule runs SIFT periodically when enabled and new failures exist
	// (default: "", off).
	Schedule string `toml:"schedule"`
}

// SelfImproveTarget configures a user-declared Code-Benchmark or custom
// self-improvement target under [self_improve.targets.<name>] (Implements: SIFT-05).
type SelfImproveTarget struct {
	// Mode is "harness" or "code" (default: "code" when eval_cmd is set).
	Mode string `toml:"mode"`
	// AllowPaths lists workspace-relative path globs SIFT may modify for
	// this target.
	AllowPaths []string `toml:"allow_paths"`
	// EasyCmd is an optional fast sandboxed gate command (lint/smoke tests)
	// run before judging.
	EasyCmd string `toml:"easy_cmd"`
	// EvalCmd is the sandboxed benchmark or test suite command used to score
	// candidates.
	EvalCmd string `toml:"eval_cmd"`
	// CmdTimeout caps each EasyCmd or EvalCmd invocation (default: "5m").
	CmdTimeout string `toml:"cmd_timeout"`
	// ScoreFormat specifies how EvalCmd output is parsed: "auto", "json",
	// "ratio", or "exit" (default: "auto").
	ScoreFormat string `toml:"score_format"`
}

// NudgeEnabled reports whether proactive post-turn /si run suggestions are
// enabled (defaults to true when nil; Implements: SIFT-14).
func (c SelfImproveConfig) NudgeEnabled() bool {
	return c.Nudge == nil || *c.Nudge
}

// UseSkillRubricsEnabled reports whether code-review and language skill
// rubrics are enabled for judging and audits (defaults to true when nil).
func (c SelfImproveConfig) UseSkillRubricsEnabled() bool {
	return c.UseSkillRubrics == nil || *c.UseSkillRubrics
}

// Resolve returns c with defaults filled in and strings trimmed (Implements: SIFT-09).
func (c SelfImproveConfig) Resolve() SelfImproveConfig {
	c.CodingModel = strings.TrimSpace(c.CodingModel)
	c.ExpandModel = strings.TrimSpace(c.ExpandModel)
	c.JudgeModel = strings.TrimSpace(c.JudgeModel)
	c.FrontierJudgeModel = strings.TrimSpace(c.FrontierJudgeModel)
	c.MaxWallTime = strings.TrimSpace(c.MaxWallTime)
	c.Schedule = strings.TrimSpace(c.Schedule)
	if c.MaxCostUSD <= 0 {
		c.MaxCostUSD = DefaultSelfImproveMaxCostUSD
	}
	if c.MaxNodes <= 0 {
		c.MaxNodes = DefaultSelfImproveMaxNodes
	}
	if c.MaxComparisons <= 0 {
		c.MaxComparisons = DefaultSelfImproveMaxComparisons
	}
	if c.MaxComparisons > MaxSelfImproveComparisons {
		c.MaxComparisons = MaxSelfImproveComparisons
	}
	if c.ConsistencyTrials <= 0 {
		c.ConsistencyTrials = DefaultSelfImproveConsistencyTrials
	}
	if c.MaxWallTime == "" {
		c.MaxWallTime = DefaultSelfImproveMaxWallTime
	}
	if c.ExpandConcurrency <= 0 {
		c.ExpandConcurrency = DefaultSelfImproveExpandConcurrency
	}
	if c.EvalConcurrency <= 0 {
		c.EvalConcurrency = DefaultSelfImproveEvalConcurrency
	}
	if c.EasyGateCases <= 0 {
		c.EasyGateCases = DefaultSelfImproveEasyGateCases
	}
	if c.BTAlpha <= 0 {
		c.BTAlpha = DefaultSelfImproveBTAlpha
	}
	if c.BTBeta <= 0 {
		c.BTBeta = DefaultSelfImproveBTBeta
	}
	if c.BTEta <= 0 {
		c.BTEta = DefaultSelfImproveBTEta
	}
	if c.BTLambda <= 0 {
		c.BTLambda = DefaultSelfImproveBTLambda
	}
	if len(c.AllowPaths) == 0 {
		c.AllowPaths = slices.Clone(DefaultSelfImproveAllowPaths)
	}
	return c
}

// Problems validates c and returns human-readable errors for invalid values.
func (c SelfImproveConfig) Problems() []string {
	var probs []string
	if c.MaxCostUSD < 0 {
		probs = append(probs, fmt.Sprintf("self_improve.max_cost_usd must not be negative (got %.2f)", c.MaxCostUSD))
	}
	if c.MaxNodes < 0 {
		probs = append(probs, fmt.Sprintf("self_improve.max_nodes must not be negative (got %d)", c.MaxNodes))
	}
	if c.MaxComparisons < 0 || c.MaxComparisons > MaxSelfImproveComparisons {
		probs = append(probs, fmt.Sprintf("self_improve.max_comparisons must be between 0 and %d (got %d)", MaxSelfImproveComparisons, c.MaxComparisons))
	}
	if c.ConsistencyTrials < 0 {
		probs = append(probs, fmt.Sprintf("self_improve.consistency_trials must not be negative (got %d)", c.ConsistencyTrials))
	}
	if c.MaxWallTime != "" {
		if d, err := time.ParseDuration(c.MaxWallTime); err != nil || d <= 0 {
			probs = append(probs, fmt.Sprintf("self_improve.max_wall_time = %q isn't a positive duration such as 30m or 1h", c.MaxWallTime))
		}
	}
	if c.ExpandConcurrency < 0 {
		probs = append(probs, fmt.Sprintf("self_improve.expand_concurrency must not be negative (got %d)", c.ExpandConcurrency))
	}
	if c.EvalConcurrency < 0 {
		probs = append(probs, fmt.Sprintf("self_improve.eval_concurrency must not be negative (got %d)", c.EvalConcurrency))
	}
	if c.EasyGateCases < 0 {
		probs = append(probs, fmt.Sprintf("self_improve.easy_gate_cases must not be negative (got %d)", c.EasyGateCases))
	}
	if c.BTAlpha < 0 || c.BTBeta < 0 || c.BTEta < 0 || c.BTLambda < 0 {
		probs = append(probs, "self_improve Bradley-Terry weights (bt_alpha, bt_beta, bt_eta, bt_lambda) must not be negative")
	}
	for name, tgt := range c.Targets {
		if tgt.CmdTimeout != "" {
			if d, err := time.ParseDuration(tgt.CmdTimeout); err != nil || d <= 0 {
				probs = append(probs, fmt.Sprintf("self_improve.targets.%s.cmd_timeout = %q isn't a positive duration", name, tgt.CmdTimeout))
			}
		}
		switch strings.ToLower(strings.TrimSpace(tgt.Mode)) {
		case "", "harness", "code":
		default:
			probs = append(probs, fmt.Sprintf("self_improve.targets.%s.mode = %q; use harness or code", name, tgt.Mode))
		}
		switch strings.ToLower(strings.TrimSpace(tgt.ScoreFormat)) {
		case "", "auto", "json", "ratio", "exit":
		default:
			probs = append(probs, fmt.Sprintf("self_improve.targets.%s.score_format = %q; use auto, json, ratio, or exit", name, tgt.ScoreFormat))
		}
	}
	slices.Sort(probs)
	return probs
}
