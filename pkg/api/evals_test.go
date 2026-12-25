// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEvalTotalTokens(t *testing.T) {
	res := EvalResult{InputTokens: 120, OutputTokens: 30, CachedTokens: 50}
	assert.Equal(t, int64(150), res.TotalTokens())

	run := EvalRun{InputTokens: 1000, OutputTokens: 250, CachedTokens: 400}
	assert.Equal(t, int64(1250), run.TotalTokens())
}

type evalComparisonCase struct {
	name         string
	baseline     EvalRun
	candidate    EvalRun
	wantComplete bool
	wantAccepted bool
	wantBaseTok  int64
	wantCandTok  int64
	wantDeltaTok int64
	wantSaving   float64
	wantReason   string
}

func makeTestEvalResult(caseID, agent, status string, score float64, inTok, outTok int64) EvalResult {
	return EvalResult{
		Case:         caseID,
		Agent:        agent,
		Status:       status,
		Score:        score,
		InputTokens:  inTok,
		OutputTokens: outTok,
	}
}

func assertCompareEvalRuns(t *testing.T, tests []evalComparisonCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := CompareEvalRuns(tt.baseline, tt.candidate)
			assert.Equal(t, tt.wantComplete, got.Complete)
			assert.Equal(t, tt.wantAccepted, got.Accepted)
			assert.Equal(t, tt.wantBaseTok, got.BaselineTotalTokens)
			assert.Equal(t, tt.wantCandTok, got.CandidateTotalTokens)
			assert.Equal(t, tt.wantDeltaTok, got.TokenDelta)
			assert.InDelta(t, tt.wantSaving, got.TokenSavingFraction, 1e-9)
			assert.Contains(t, got.Reason, tt.wantReason)
		})
	}
}

func TestCompareEvalRunsAccepted(t *testing.T) {
	assertCompareEvalRuns(t, []evalComparisonCase{
		{
			name: "accepted saving with equal quality",
			baseline: EvalRun{
				Status: EvalPassed,
				Results: []EvalResult{
					makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 600, 200),
					makeTestEvalResult("c2", "blitz", EvalPass, 0.8, 100, 100),
				},
			},
			candidate: EvalRun{
				Status: EvalPassed,
				Results: []EvalResult{
					makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 400, 100),
					makeTestEvalResult("c2", "blitz", EvalPass, 0.9, 150, 100),
				},
			},
			wantComplete: true,
			wantAccepted: true,
			wantBaseTok:  1000,
			wantCandTok:  750,
			wantDeltaTok: -250,
			wantSaving:   0.25,
			wantReason:   "accepted",
		},
		{
			name: "matches shared (Case, Agent) pairs only",
			baseline: EvalRun{
				Status: EvalPassed,
				Results: []EvalResult{
					makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 800, 200),
					makeTestEvalResult("extra", "blitz", EvalPass, 1.0, 5000, 500),
				},
			},
			candidate: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 400, 100)},
			},
			wantComplete: true,
			wantAccepted: true,
			wantBaseTok:  1000,
			wantCandTok:  500,
			wantDeltaTok: -500,
			wantSaving:   0.5,
			wantReason:   "accepted",
		},
	})
}

func TestCompareEvalRunsRejected(t *testing.T) {
	assertCompareEvalRuns(t, []evalComparisonCase{
		{
			name: "quality regression in pass rate rejected",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 800, 200)},
			},
			candidate: EvalRun{
				Status:  EvalFailed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalFail, 1.0, 400, 100)},
			},
			wantComplete: true,
			wantAccepted: false,
			wantBaseTok:  1000,
			wantCandTok:  500,
			wantDeltaTok: -500,
			wantSaving:   0.5,
			wantReason:   "pass rate regressed",
		},
		{
			name: "quality regression in mean score rejected",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 0.95, 800, 200)},
			},
			candidate: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 0.80, 400, 100)},
			},
			wantComplete: true,
			wantAccepted: false,
			wantBaseTok:  1000,
			wantCandTok:  500,
			wantDeltaTok: -500,
			wantSaving:   0.5,
			wantReason:   "mean score regressed",
		},
		{
			name: "token increase rejected",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 400, 100)},
			},
			candidate: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 600, 200)},
			},
			wantComplete: true,
			wantAccepted: false,
			wantBaseTok:  500,
			wantCandTok:  800,
			wantDeltaTok: 300,
			wantSaving:   -0.6,
			wantReason:   "did not reduce tokens",
		},
	})
}

func TestCompareEvalRunsIncomplete(t *testing.T) {
	assertCompareEvalRuns(t, []evalComparisonCase{
		{
			name: "zero measured tokens rejected as incomplete",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 0, 0)},
			},
			candidate: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 200, 50)},
			},
			wantComplete: false,
			wantAccepted: false,
			wantBaseTok:  0,
			wantCandTok:  250,
			wantDeltaTok: 250,
			wantReason:   "incomplete",
		},
		{
			name: "stopped candidate rejected as incomplete",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 800, 200)},
			},
			candidate: EvalRun{
				Status:  EvalStopped,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 200, 50)},
			},
			wantComplete: false,
			wantAccepted: false,
			wantBaseTok:  1000,
			wantCandTok:  250,
			wantDeltaTok: -750,
			wantSaving:   0.75,
			wantReason:   "incomplete",
		},
		{
			name: "no matching pairs rejected as incomplete",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 800, 200)},
			},
			candidate: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c2", "coder", EvalPass, 1.0, 200, 50)},
			},
			wantComplete: false,
			wantAccepted: false,
			wantReason:   "no matching",
		},
	})
}

func TestCompareEvalRunsEdgeCases(t *testing.T) {
	assertCompareEvalRuns(t, []evalComparisonCase{
		{
			name: "falls back to run-level token totals when per-case tokens are zero",
			baseline: EvalRun{
				Status:       EvalPassed,
				InputTokens:  800,
				OutputTokens: 200,
				Results:      []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 0, 0)},
			},
			candidate: EvalRun{
				Status:       EvalPassed,
				InputTokens:  400,
				OutputTokens: 100,
				Results:      []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 0, 0)},
			},
			wantComplete: true,
			wantAccepted: true,
			wantBaseTok:  1000,
			wantCandTok:  500,
			wantDeltaTok: -500,
			wantSaving:   0.5,
			wantReason:   "accepted",
		},
		{
			name: "incomplete baseline run rejected",
			baseline: EvalRun{
				Status:  EvalRunning,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 800, 200)},
			},
			candidate: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 400, 100)},
			},
			wantComplete: false,
			wantAccepted: false,
			wantBaseTok:  1000,
			wantCandTok:  500,
			wantDeltaTok: -500,
			wantSaving:   0.5,
			wantReason:   "baseline run did not complete",
		},
		{
			name: "matched case ending in error rejected as incomplete",
			baseline: EvalRun{
				Status:  EvalPassed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalPass, 1.0, 800, 200)},
			},
			candidate: EvalRun{
				Status:  EvalFailed,
				Results: []EvalResult{makeTestEvalResult("c1", "blitz", EvalError, 0.0, 400, 100)},
			},
			wantComplete: false,
			wantAccepted: false,
			wantBaseTok:  1000,
			wantCandTok:  500,
			wantDeltaTok: -500,
			wantSaving:   0.5,
			wantReason:   "ended in error",
		},
	})
}

func TestEvalIncompleteReasonEmptyResults(t *testing.T) {
	reason := evalIncompleteReason(EvalRun{Status: EvalPassed}, EvalRun{Status: EvalPassed}, false, 100, 100)
	assert.Contains(t, reason, "no results")
}

func TestEvalRunCounts(t *testing.T) {
	tests := []struct {
		name string
		run  EvalRun
		want map[string]int
	}{
		{name: "empty run", run: EvalRun{}, want: map[string]int{}},
		{
			name: "mixed statuses",
			run: EvalRun{
				Results: []EvalResult{
					{Status: EvalPass},
					{Status: EvalPass},
					{Status: EvalFail},
					{Status: EvalWarn},
					{Status: EvalError},
				},
			},
			want: map[string]int{EvalPass: 2, EvalFail: 1, EvalWarn: 1, EvalError: 1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.run.Counts())
		})
	}
}
