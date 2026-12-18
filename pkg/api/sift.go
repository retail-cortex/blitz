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

package api

import "time"

// SelfImproveSettings are a conversation's resolved SIFT self-improvement
// settings (.agents/specs/016 SIFT-12, SIFT-13).
type SelfImproveSettings struct {
	Enabled            bool
	Nudge              bool
	UseSkillRubrics    bool
	CodingModel        string
	ExpandModel        string
	JudgeModel         string
	FrontierJudgeModel string
	MaxCostUSD         float64
	AllowUnpriced      bool
	MaxNodes           int
	MaxComparisons     int
	ConsistencyTrials  int
	MaxWallTime        string
}

// SelfImproveRecommendRequest asks the engine for model resolution and USD
// cost projections for a target (.agents/specs/016 SIFT-12).
type SelfImproveRecommendRequest struct {
	SessionID string
	Target    string
	Mode      string
	Overrides SelfImproveSettings
}

// SelfImprovePreset describes a budget/depth preset scaled to the target.
type SelfImprovePreset struct {
	Name              string
	MaxNodes          int
	MaxComparisons    int
	ConsistencyTrials int
	MaxCostUSD        float64
	EstCostUSD        float64
}

// SelfImproveRecommendation holds resolved role models, pricing status, and
// phase cost estimates before launching a SIFT run (Implements: SIFT-12).
type SelfImproveRecommendation struct {
	Target             string
	Mode               string
	CodingModel        string
	ExpandModel        string
	JudgeModel         string
	FrontierJudgeModel string
	CodingPriced       bool
	ExpandPriced       bool
	JudgePriced        bool
	FrontierPriced     bool
	EstExpandUSD       float64
	EstJudgeUSD        float64
	EstEvalUSD         float64
	EstTotalUSD        float64
	MaxCostUSD         float64
	MaxNodes           int
	MaxComparisons     int
	ConsistencyTrials  int
	Warnings           []string
	Presets            []SelfImprovePreset
	Command            string
}

// SelfImproveStartRequest starts a disaggregated SIFT run in background
// worktrees (Implements: SIFT-03, SIFT-04, SIFT-05).
type SelfImproveStartRequest struct {
	SessionID   string
	Target      string
	Mode        string
	Settings    SelfImproveSettings
	AllowPaths  []string
	EasyCmd     string
	EvalCmd     string
	ScoreFormat string
}

// SelfImproveNode describes one candidate node in a SIFT search archive.
type SelfImproveNode struct {
	ID            int
	ParentID      int
	Branch        string
	Summary       string
	ChangedFiles  []string
	BTScore       float64
	Accuracy      float64
	RawAccuracies []float64
	EvalDone      bool
	FailedGate    bool
	Visits        int
	BTRank        int
	AccRank       int
}

// SelfImproveCost summarizes spend across SIFT's three cost phases.
type SelfImproveCost struct {
	MaxCostUSD    float64
	TotalUSD      float64
	ReservedUSD   float64
	ExpandUSD     float64
	JudgeUSD      float64
	EvalUSD       float64
	ExpandCalls   int
	JudgeCalls    int
	EvalCalls     int
	UnpricedCalls int
}

// SelfImproveRun is a snapshot of an active or completed SIFT run.
type SelfImproveRun struct {
	RunID       string
	Workspace   string
	Target      string
	Mode        string
	Status      string
	StopReason  string
	Settings    SelfImproveSettings
	AllowPaths  []string
	BestNodeID  int
	JudgeBestID int
	Nodes       []SelfImproveNode
	Cost        SelfImproveCost
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// SelfImproveDiff is the reviewable unified diff for a candidate node.
type SelfImproveDiff struct {
	RunID        string
	NodeID       int
	Branch       string
	Summary      string
	ChangedFiles []string
	Diff         string
}

// SelfImproveDue is emitted at the end of a turn when /si is enabled with
// nudges on and repeated failures/corrections/review findings warrant a
// non-spending recommendation (Implements: SIFT-14).
type SelfImproveDue struct {
	Target      string
	Reason      string
	Patterns    int
	CodingModel string
	ExpandModel string
	JudgeModel  string
	EstCostUSD  float64
	MaxCostUSD  float64
	Command     string
}
