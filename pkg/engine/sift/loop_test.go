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

package sift

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestOrchestratorDisaggregatedRunAndCheckpoint(t *testing.T) {
	defer goleak.VerifyNone(t)

	cpDir := t.TempDir()
	var seq atomic.Int32
	var cleaned atomic.Int32

	cfg := RunConfig{
		RunID:             "si-test-1",
		Workspace:         "/tmp/ws",
		Target:            "habits",
		Mode:              ModeHarness,
		CheckpointDir:     cpDir,
		ExpandConcurrency: 2,
		EvalConcurrency:   2,
		EstExpandUSD:      0.05,
		EstJudgeUSD:       0.01,
		EstEvalUSD:        0.10,
		CodingPriced:      true,
		ExpandPriced:      true,
		JudgePriced:       true,
		Seed:              7,
		Settings: Settings{
			CodingModel:       "gpt-5-mini",
			ExpandModel:       "gpt-5",
			JudgeModel:        "gpt-5.4",
			MaxCostUSD:        5.00,
			MaxNodes:          5,
			MaxComparisons:    3,
			ConsistencyTrials: 1,
			MaxWallTime:       "1m",
		},
	}

	orch := NewOrchestrator(cfg, Callbacks{
		Expand: func(_ context.Context, parent Node, _ string) (CandidatePatch, error) {
			n := int(seq.Add(1))
			return CandidatePatch{
				Branch:       fmt.Sprintf("blitz/si-%d", n),
				Worktree:     fmt.Sprintf("/tmp/wt-%d", n),
				Summary:      fmt.Sprintf("candidate %d from %d", n, parent.ID),
				ChangedFiles: []string{".agents/AGENTS.md"},
				Files:        map[string]string{".agents/AGENTS.md": fmt.Sprintf("v%d", n)},
				Usage:        api.Usage{Calls: 1, CostUSD: 0.05, Priced: true},
			}, nil
		},
		EvaluateEasy: func(_ context.Context, node Node) (EvalOutcome, error) {
			// Node 1 fails the easy gate; subsequent nodes pass.
			passed := node.Summary != "candidate 1 from 0"
			return EvalOutcome{Passed: passed, Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}}, nil
		},
		Judge: func(_ context.Context, _ string, candA, candB map[string]string) (int, string, api.Usage, error) {
			// Prefer lexicographically higher content so later candidates win.
			if candA[".agents/AGENTS.md"] >= candB[".agents/AGENTS.md"] {
				return 1, "better", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
			}
			return 2, "incumbent better", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
		},
		EvaluateFull: func(_ context.Context, node Node) (EvalOutcome, error) {
			score := 0.40 + 0.10*float64(node.ID)
			if node.ID == 0 {
				score = 0.40
			}
			return EvalOutcome{
				Passed: true,
				Score:  min(score, 0.95),
				Usage:  api.Usage{Calls: 1, CostUSD: 0.10, Priced: true},
			}, nil
		},
		CleanupNode: func(_ Node) {
			cleaned.Add(1)
		},
	})

	res, err := orch.Run(context.Background())
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
	assert.Len(t, res.Checkpoint.Nodes, 5)
	assert.Greater(t, res.Checkpoint.BestNodeID, 0)
	assert.Greater(t, cleaned.Load(), int32(0), "discarded and non-winning worktrees must be cleaned up")

	loaded, err := LoadCheckpoint(cpDir, "si-test-1")
	require.NoError(t, err)
	assert.Equal(t, res.Checkpoint.BestNodeID, loaded.BestNodeID)
	list, err := ListCheckpoints(cpDir)
	require.NoError(t, err)
	assert.Len(t, list, 1)
}

func TestOrchestratorStopsAtBudgetCap(t *testing.T) {
	defer goleak.VerifyNone(t)

	cfg := RunConfig{
		RunID:             "si-budget-stop",
		Workspace:         "/tmp/ws",
		Target:            "habits",
		Mode:              ModeHarness,
		ExpandConcurrency: 1,
		EvalConcurrency:   1,
		EstExpandUSD:      0.50,
		EstJudgeUSD:       0.10,
		EstEvalUSD:        0.50,
		CodingPriced:      true,
		ExpandPriced:      true,
		JudgePriced:       true,
		Settings: Settings{
			MaxCostUSD:     1.00,
			MaxNodes:       20,
			MaxComparisons: 4,
			MaxWallTime:    "1m",
		},
	}

	orch := NewOrchestrator(cfg, Callbacks{
		Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
			return CandidatePatch{
				Files: map[string]string{".agents/AGENTS.md": "x"},
				Usage: api.Usage{Calls: 1, CostUSD: 0.60, Priced: true},
			}, nil
		},
		EvaluateFull: func(_ context.Context, _ Node) (EvalOutcome, error) {
			return EvalOutcome{Passed: true, Score: 0.5, Usage: api.Usage{Calls: 1, CostUSD: 0.50, Priced: true}}, nil
		},
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	res, err := orch.Run(ctx)
	require.NoError(t, err)
	assert.Less(t, len(res.Checkpoint.Nodes), 20)
	assert.Contains(t, res.Checkpoint.StopReason, "budget cap")
}

func TestOrchestratorFrontierJudgeAndPresets(t *testing.T) {
	defer goleak.VerifyNone(t)

	on := true
	s := (Settings{
		Enabled:            &on,
		CodingModel:        "auto",
		ExpandModel:        "default",
		JudgeModel:         "gpt-5",
		FrontierJudgeModel: "gpt-5.4",
		MaxNodes:           4,
		MaxComparisons:     2,
		MaxWallTime:        "5m",
	}).Resolve(DefaultTestConfig())
	assert.Empty(t, s.CodingModel)
	assert.Empty(t, s.ExpandModel)
	assert.Equal(t, 5*time.Minute, s.WallDuration())
	assert.Len(t, Presets(5.00), 3)

	var frontierCalls atomic.Int32
	orch := NewOrchestrator(RunConfig{
		RunID:             "si-frontier",
		Workspace:         "/tmp/ws",
		Target:            "habits",
		Mode:              ModeHarness,
		Settings:          s,
		ExpandConcurrency: 1,
		EvalConcurrency:   1,
		EstExpandUSD:      0.01,
		EstJudgeUSD:       0.01,
		EstEvalUSD:        0.01,
		CodingPriced:      true,
		ExpandPriced:      true,
		JudgePriced:       true,
		FrontierPriced:    true,
		Seed:              11,
	}, Callbacks{
		Expand: func(_ context.Context, parent Node, _ string) (CandidatePatch, error) {
			return CandidatePatch{
				Files: map[string]string{".agents/AGENTS.md": fmt.Sprintf("from-%d", parent.ID)},
				Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true},
			}, nil
		},
		Judge: func(_ context.Context, model string, _, _ map[string]string) (int, string, api.Usage, error) {
			if model == "gpt-5.4" {
				frontierCalls.Add(1)
			}
			return 1, "ok", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
		},
		EvaluateFull: func(_ context.Context, _ Node) (EvalOutcome, error) {
			return EvalOutcome{Passed: true, Score: 0.8, Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}}, nil
		},
	})
	res, err := orch.Run(context.Background())
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
	assert.Greater(t, frontierCalls.Load(), int32(0))
}

func DefaultTestConfig() config.SelfImproveConfig {
	return config.SelfImproveConfig{MaxCostUSD: 5.0, MaxNodes: 12, MaxComparisons: 6, ConsistencyTrials: 1, MaxWallTime: "30m"}
}
