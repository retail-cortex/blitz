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
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestOrchestratorDisaggregatedRunAndCheckpoint(t *testing.T) {
	defer goleak.VerifyNone(t)

	cpDir := t.TempDir()
	var seq, cleaned atomic.Int32
	cfg := RunConfig{
		RunID: "si-test-1", Workspace: "/tmp/ws", Target: "habits", Mode: ModeHarness,
		CheckpointDir: cpDir, ExpandConcurrency: 2, EvalConcurrency: 2,
		EstExpandUSD: 0.05, EstJudgeUSD: 0.01, EstEvalUSD: 0.10,
		CodingPriced: true, ExpandPriced: true, JudgePriced: true, Seed: 7,
		Settings: Settings{
			CodingModel: "gpt-5-mini", ExpandModel: "gpt-5", JudgeModel: "gpt-5.4",
			MaxCostUSD: 5.00, MaxNodes: 5, MaxComparisons: 3, ConsistencyTrials: 1, MaxWallTime: "1m",
		},
	}

	orch := NewOrchestrator(cfg, Callbacks{
		Expand: func(_ context.Context, parent Node, _ string) (CandidatePatch, error) {
			n := int(seq.Add(1))
			return CandidatePatch{
				Branch: fmt.Sprintf("blitz/si-%d", n), Worktree: fmt.Sprintf("/tmp/wt-%d", n),
				Summary: fmt.Sprintf("candidate %d from %d", n, parent.ID), ChangedFiles: []string{".agents/AGENTS.md"},
				Files: map[string]string{".agents/AGENTS.md": fmt.Sprintf("v%d", n)},
				Usage: api.Usage{Calls: 1, CostUSD: 0.05, Priced: true},
			}, nil
		},
		EvaluateEasy: func(_ context.Context, node Node) (EvalOutcome, error) {
			return EvalOutcome{Passed: node.Summary != "candidate 1 from 0", Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}}, nil
		},
		Judge: func(_ context.Context, _ string, candA, candB map[string]string) (int, string, api.Usage, error) {
			if candA[".agents/AGENTS.md"] >= candB[".agents/AGENTS.md"] {
				return 1, "better", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
			}
			return 2, "incumbent better", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
		},
		EvaluateFull: func(_ context.Context, node Node) (EvalOutcome, error) {
			score := min(0.40+0.10*float64(node.ID), 0.95)
			return EvalOutcome{Passed: true, Score: score, Usage: api.Usage{Calls: 1, CostUSD: 0.10, Priced: true}}, nil
		},
		CleanupNode: func(_ Node) { cleaned.Add(1) },
	})

	res, err := orch.Run(context.Background())
	require.NoError(t, err)
	assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
	assert.Len(t, res.Checkpoint.Nodes, 5)
	assert.Greater(t, res.Checkpoint.BestNodeID, 0)
	assert.Greater(t, cleaned.Load(), int32(0))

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
		RunID: "si-budget-stop", Workspace: "/tmp/ws", Target: "habits", Mode: ModeHarness,
		ExpandConcurrency: 1, EvalConcurrency: 1,
		EstExpandUSD: 0.50, EstJudgeUSD: 0.10, EstEvalUSD: 0.50,
		CodingPriced: true, ExpandPriced: true, JudgePriced: true,
		Settings: Settings{MaxCostUSD: 1.00, MaxNodes: 20, MaxComparisons: 4, MaxWallTime: "1m"},
	}

	orch := NewOrchestrator(cfg, Callbacks{
		Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
			return CandidatePatch{Files: map[string]string{".agents/AGENTS.md": "x"}, Usage: api.Usage{Calls: 1, CostUSD: 0.60, Priced: true}}, nil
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

func TestOrchestratorReserveBudgetStopReasonUnderCap(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("evalHeap reserve exceeds remaining cap records ErrBudgetExceeded", func(t *testing.T) {
		h := &evalMinHeap{{nodeIdx: 1, priority: 3.0}, {nodeIdx: 2, priority: 1.0}, {nodeIdx: 3, priority: 2.0}}
		assert.True(t, h.Less(1, 0))
		assert.False(t, h.Less(0, 1))

		orch := NewOrchestrator(RunConfig{
			RunID: "si-eval-reserve-under-cap", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.01, EstEvalUSD: 0.60, CodingPriced: true, ExpandPriced: true, Seed: 6,
			Settings: Settings{MaxCostUSD: 1.00, MaxNodes: 3},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "v"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			EvaluateFull: func(_ context.Context, node Node) (EvalOutcome, error) {
				return EvalOutcome{Passed: true, Score: 0.5 + 0.1*float64(node.ID), Usage: api.Usage{Calls: 1, CostUSD: 0.50}}, nil
			},
		})

		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
		assert.Less(t, res.Checkpoint.Cost.TotalUSD, 1.00)
	})

	t.Run("expand reserve exceeds remaining cap records ErrBudgetExceeded", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-expand-reserve-under-cap", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.60, EstEvalUSD: 0.50, CodingPriced: true, ExpandPriced: true, Seed: 9,
			Settings: Settings{MaxCostUSD: 1.00, MaxNodes: 5},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				t.Fatal("expand should not run when committed + estExpandUSD > maxCostUSD")
				return CandidatePatch{}, nil
			},
			EvaluateFull: func(_ context.Context, _ Node) (EvalOutcome, error) {
				return EvalOutcome{Passed: true, Score: 0.5, Usage: api.Usage{Calls: 1, CostUSD: 0.50}}, nil
			},
		})

		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Len(t, res.Checkpoint.Nodes, 1)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
	})
}

func TestOrchestratorStepReserveBudgetStopReasons(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("easy gate reserve exceeds cap sets ErrBudgetExceeded", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-gate-budget", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.10, EstEvalUSD: 3.00, CodingPriced: true, ExpandPriced: true, Seed: 21,
			Settings: Settings{MaxCostUSD: 0.50, MaxNodes: 2},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Worktree: "/tmp/wt", Usage: api.Usage{Calls: 1, CostUSD: 0.10}}, nil
			},
			EvaluateEasy: func(_ context.Context, _ Node) (EvalOutcome, error) {
				t.Fatal("easy gate should not run over budget")
				return EvalOutcome{}, nil
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
	})

	t.Run("judge and frontier reserve exceed cap sets ErrBudgetExceeded", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-judge-budget", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.10, EstJudgeUSD: 0.80, ExpandPriced: true, JudgePriced: true, FrontierPriced: true, Seed: 22,
			Settings: Settings{MaxCostUSD: 0.50, MaxNodes: 2, MaxComparisons: 1, JudgeModel: "j", FrontierJudgeModel: "fj"},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "v"}, Usage: api.Usage{Calls: 1, CostUSD: 0.10}}, nil
			},
			Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
				t.Fatal("judge should not run over budget")
				return 1, "", api.Usage{}, nil
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
	})

	t.Run("frontier-only reserve exceeds cap sets ErrBudgetExceeded", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-frontier-budget", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.10, EstJudgeUSD: 0.80, ExpandPriced: true, FrontierPriced: true, Seed: 23,
			Settings: Settings{MaxCostUSD: 0.50, MaxNodes: 2, MaxComparisons: 0, FrontierJudgeModel: "fj"},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "v"}, Usage: api.Usage{Calls: 1, CostUSD: 0.10}}, nil
			},
			Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
				t.Fatal("frontier judge should not run over budget")
				return 1, "", api.Usage{}, nil
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
	})
}

func TestOrchestratorInitialUsageAccounting(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("initial usage charged to checkpoint cost", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-init-usage", ExpandConcurrency: 1, EvalConcurrency: 1,
			InitialUsagePhase: PhaseExpand,
			InitialUsage:      api.Usage{Calls: 1, CostUSD: 0.25, Priced: true},
			Settings:          Settings{MaxCostUSD: 2.00, MaxNodes: 2},
		}, Callbacks{})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.InDelta(t, 0.25, res.Checkpoint.Cost.ExpandUSD, 1e-6)
		assert.InDelta(t, 0.25, res.Checkpoint.Cost.TotalUSD, 1e-6)
		assert.Equal(t, 1, res.Checkpoint.Cost.ExpandCalls)
	})

	t.Run("initial usage exceeding cap completes with ErrBudgetExceeded", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-init-over", InitialUsage: api.Usage{Calls: 1, CostUSD: 1.50, Priced: true},
			Settings: Settings{MaxCostUSD: 1.00, MaxNodes: 2},
		}, Callbacks{})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
		assert.InDelta(t, 1.50, res.Checkpoint.Cost.TotalUSD, 1e-6)
	})

	t.Run("initial unpriced usage fails with ErrUnpricedModel", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-init-unpriced", InitialUsage: api.Usage{Calls: 1, Unpriced: 1},
			Settings: Settings{MaxCostUSD: 1.00, MaxNodes: 2},
		}, Callbacks{})
		res, err := orch.Run(context.Background())
		require.ErrorIs(t, err, ErrUnpricedModel)
		assert.Equal(t, StatusFailed, res.Checkpoint.Status)
	})
}

func TestOrchestratorFrontierJudgeAndPresets(t *testing.T) {
	defer goleak.VerifyNone(t)

	on := true
	s := (Settings{
		Enabled: &on, CodingModel: "auto", ExpandModel: "default",
		JudgeModel: "gpt-5", FrontierJudgeModel: "gpt-5.4",
		MaxNodes: 4, MaxComparisons: 2, MaxWallTime: "5m",
	}).Resolve(DefaultTestConfig())
	assert.Empty(t, s.CodingModel)
	assert.Empty(t, s.ExpandModel)
	assert.Equal(t, 5*time.Minute, s.WallDuration())
	assert.Len(t, Presets(5.00), 3)

	var frontierCalls atomic.Int32
	orch := NewOrchestrator(RunConfig{
		RunID: "si-frontier", Workspace: "/tmp/ws", Target: "habits", Mode: ModeHarness, Settings: s,
		ExpandConcurrency: 1, EvalConcurrency: 1, EstExpandUSD: 0.01, EstJudgeUSD: 0.01, EstEvalUSD: 0.01,
		CodingPriced: true, ExpandPriced: true, JudgePriced: true, FrontierPriced: true, Seed: 11,
	}, Callbacks{
		Expand: func(_ context.Context, parent Node, _ string) (CandidatePatch, error) {
			return CandidatePatch{Files: map[string]string{".agents/AGENTS.md": fmt.Sprintf("from-%d", parent.ID)}, Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}}, nil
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

func TestOrchestratorDefaultsAndBaselineFailures(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("NewOrchestrator defaults and Budget accessor", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-defaults", Target: "habits", Mode: ModeHarness,
			Settings: Settings{MaxNodes: 0, MaxComparisons: -5},
		}, Callbacks{})
		assert.Equal(t, 2, orch.cfg.ExpandConcurrency)
		assert.Equal(t, 2, orch.cfg.EvalConcurrency)
		assert.Equal(t, 12, orch.cfg.Settings.MaxNodes)
		assert.Equal(t, 0, orch.cfg.Settings.MaxComparisons)

		var progressCalls atomic.Int32
		orch.cb.OnProgress = func(_ Checkpoint) { progressCalls.Add(1) }
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.NotNil(t, orch.Budget())
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Len(t, res.Checkpoint.Nodes, 1)
		assert.True(t, res.Checkpoint.Nodes[0].EvalDone)
		assert.GreaterOrEqual(t, progressCalls.Load(), int32(2))
	})

	t.Run("baseline Reserve failure returns StatusFailed for unpriced", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-base-reserve-fail", CodingPriced: false,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 3},
		}, Callbacks{
			EvaluateFull: func(_ context.Context, _ Node) (EvalOutcome, error) { return EvalOutcome{Passed: true, Score: 1}, nil },
		})
		res, err := orch.Run(context.Background())
		require.ErrorIs(t, err, ErrUnpricedModel)
		assert.Equal(t, StatusFailed, res.Checkpoint.Status)
	})

	t.Run("baseline EvaluateFull error returns StatusFailed", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-base-eval-fail", CodingPriced: true,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 3},
		}, Callbacks{
			EvaluateFull: func(_ context.Context, _ Node) (EvalOutcome, error) { return EvalOutcome{}, errors.New("eval crashed") },
		})
		res, err := orch.Run(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "eval crashed")
		assert.Equal(t, StatusFailed, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, "eval crashed")
	})
}

func TestOrchestratorExpandAndGateFailures(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("all expansions fail sets StopReason from lastExpandErr", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-all-expand-fail", ExpandConcurrency: 1, EvalConcurrency: 1, ExpandPriced: true, Seed: 1,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 2},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, errors.New("patch generation failed")
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Len(t, res.Checkpoint.Nodes, 1)
		assert.Equal(t, "patch generation failed", res.Checkpoint.StopReason)
	})

	t.Run("all easy gates error sets StopReason from lastGateMsg", func(t *testing.T) {
		var cleaned atomic.Int32
		orch := NewOrchestrator(RunConfig{
			RunID: "si-all-gate-err", ExpandConcurrency: 1, EvalConcurrency: 1, CodingPriced: true, ExpandPriced: true, Seed: 2,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 2},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Worktree: "/tmp/wt", Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			EvaluateEasy: func(_ context.Context, _ Node) (EvalOutcome, error) {
				return EvalOutcome{}, errors.New("smoke timeout")
			},
			CleanupNode: func(_ Node) { cleaned.Add(1) },
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Equal(t, "easy gate error: smoke timeout", res.Checkpoint.StopReason)
		assert.Greater(t, cleaned.Load(), int32(0))
	})

	t.Run("EvaluateEasy unpriced reserve failure cleans up child", func(t *testing.T) {
		var cleaned atomic.Int32
		orch := NewOrchestrator(RunConfig{
			RunID: "si-gate-reserve-fail", ExpandConcurrency: 1, EvalConcurrency: 1,
			CodingPriced: false, ExpandPriced: true, EstEvalUSD: 0.10, Seed: 3,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 2},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Worktree: "/tmp/wt-gate", Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			EvaluateEasy: func(_ context.Context, _ Node) (EvalOutcome, error) { return EvalOutcome{Passed: true}, nil },
			CleanupNode:  func(_ Node) { cleaned.Add(1) },
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Len(t, res.Checkpoint.Nodes, 1)
		assert.Greater(t, cleaned.Load(), int32(0))
	})
}

func TestOrchestratorJudgeAndUnpricedReserveEdgeCases(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("EvaluateFull nil marks children EvalDone with Judge winner 2 and error", func(t *testing.T) {
		var judgeCalls atomic.Int32
		orch := NewOrchestrator(RunConfig{
			RunID: "si-no-eval-judge", ExpandConcurrency: 1, EvalConcurrency: 1,
			ExpandPriced: true, JudgePriced: true, FrontierPriced: true, Seed: 4,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 4, MaxComparisons: 3, JudgeModel: "j", FrontierJudgeModel: "fj"},
		}, Callbacks{
			Expand: func(_ context.Context, parent Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": fmt.Sprintf("from-%d", parent.ID)}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			Judge: func(_ context.Context, model string, _, _ map[string]string) (int, string, api.Usage, error) {
				n := judgeCalls.Add(1)
				if model == "fj" {
					return 2, "B wins frontier", api.Usage{Calls: 1, CostUSD: 0.01}, nil
				}
				if n == 1 {
					return 0, "", api.Usage{Calls: 1, CostUSD: 0.01}, errors.New("transient judge err")
				}
				return 2, "incumbent wins", api.Usage{Calls: 1, CostUSD: 0.01}, nil
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		require.Len(t, res.Checkpoint.Nodes, 4)
		for _, nd := range res.Checkpoint.Nodes {
			assert.True(t, nd.EvalDone)
		}
	})

	t.Run("unpriced judge and expand reserve failures stop cleanly", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-judge-reserve-fail", ExpandConcurrency: 1, EvalConcurrency: 1,
			ExpandPriced: true, JudgePriced: false, FrontierPriced: false, Seed: 5,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 3, MaxComparisons: 2, JudgeModel: "j", FrontierJudgeModel: "fj"},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "x"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
				t.Fatal("judge should not be called when unpriced")
				return 1, "", api.Usage{}, nil
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Len(t, res.Checkpoint.Nodes, 3)

		orch2 := NewOrchestrator(RunConfig{
			RunID: "si-expand-reserve-fail", ExpandConcurrency: 1, EvalConcurrency: 1, ExpandPriced: false, Seed: 15,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 3},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				t.Fatal("expand should not be called when unpriced")
				return CandidatePatch{}, nil
			},
		})
		res2, err := orch2.Run(context.Background())
		require.NoError(t, err)
		assert.Len(t, res2.Checkpoint.Nodes, 1)
	})
}

func TestOrchestratorWallTimeoutAndUnpricedRecord(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("ErrWallTimeout sets StatusCompleted", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-wall-timeout", ExpandConcurrency: 1, EvalConcurrency: 1, ExpandPriced: true, Seed: 10,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 10, MaxWallTime: "15ms"},
		}, Callbacks{
			Expand: func(ctx context.Context, _ Node, _ string) (CandidatePatch, error) {
				select {
				case <-ctx.Done():
					return CandidatePatch{}, ctx.Err()
				case <-time.After(500 * time.Millisecond):
					return CandidatePatch{}, nil
				}
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, "wall-clock")
	})

	t.Run("ErrUnpricedModel from Record sets StatusFailed", func(t *testing.T) {
		orch := NewOrchestrator(RunConfig{
			RunID: "si-unpriced-record", ExpandConcurrency: 1, EvalConcurrency: 1, ExpandPriced: true, Seed: 11,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 5},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "v"}, Usage: api.Usage{Calls: 1, Unpriced: 1}}, nil
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusFailed, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, "unpriced")
	})
}

func TestOrchestratorCancelDrain(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var cleaned, expandSeq atomic.Int32
	var bothStarted sync.WaitGroup
	bothStarted.Add(2)
	var evalOnce, expand2Once sync.Once
	expandRelease, evalRelease := make(chan struct{}), make(chan struct{})

	orch := NewOrchestrator(RunConfig{
		RunID: "si-cancel-drain", ExpandConcurrency: 1, EvalConcurrency: 1, CodingPriced: true, ExpandPriced: true, Seed: 12,
		Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 5},
	}, Callbacks{
		Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
			if expandSeq.Add(1) == 2 {
				expand2Once.Do(func() { bothStarted.Done() })
				<-expandRelease
				return CandidatePatch{Branch: "b2", Worktree: "/tmp/wt-drain", Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			}
			return CandidatePatch{Branch: "b1", Worktree: "/tmp/wt-1", Files: map[string]string{"a.md": "1"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
		},
		EvaluateFull: func(_ context.Context, node Node) (EvalOutcome, error) {
			if node.ID == 0 {
				return EvalOutcome{Passed: true, Score: 0.4, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			}
			evalOnce.Do(func() { bothStarted.Done() })
			<-evalRelease
			return EvalOutcome{Passed: true, Score: 0.9, RawScores: []float64{0.9}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
		},
		CleanupNode: func(_ Node) { cleaned.Add(1) },
	})

	go func() {
		bothStarted.Wait()
		cancel()
		time.Sleep(10 * time.Millisecond)
		close(expandRelease)
		close(evalRelease)
	}()

	res, err := orch.Run(ctx)
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, res.Checkpoint.Status)
	assert.Contains(t, res.Checkpoint.StopReason, "canceled")
	assert.Greater(t, cleaned.Load(), int32(0))
	require.GreaterOrEqual(t, len(res.Checkpoint.Nodes), 2)
	assert.True(t, res.Checkpoint.Nodes[1].EvalDone)
}

func TestOrchestratorCancelInsideJudge(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var calls atomic.Int32
	orch := NewOrchestrator(RunConfig{
		RunID: "si-judge-cancel", ExpandConcurrency: 1, EvalConcurrency: 1, ExpandPriced: true, JudgePriced: true, Seed: 13,
		Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 4, MaxComparisons: 3, JudgeModel: "j"},
	}, Callbacks{
		Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
			return CandidatePatch{Files: map[string]string{"a.md": "x"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
		},
		Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
			if calls.Add(1) == 2 {
				cancel()
			}
			return 1, "ok", api.Usage{Calls: 1, CostUSD: 0.01}, nil
		},
	})
	res, err := orch.Run(ctx)
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, res.Checkpoint.Status)

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	var fCalls atomic.Int32
	orch2 := NewOrchestrator(RunConfig{
		RunID: "si-frontier-cancel", ExpandConcurrency: 1, EvalConcurrency: 1, ExpandPriced: true, FrontierPriced: true, Seed: 14,
		Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 3, MaxComparisons: 0, FrontierJudgeModel: "fj"},
	}, Callbacks{
		Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
			return CandidatePatch{Files: map[string]string{"a.md": "x"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
		},
		Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
			if fCalls.Add(1) == 1 {
				cancel2()
			}
			return 1, "ok", api.Usage{Calls: 1, CostUSD: 0.01}, nil
		},
	})
	res2, err := orch2.Run(ctx2)
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, res2.Checkpoint.Status)
}

// TestOrchestratorProgressPhasesAndBaselineCancel proves SIFTU-02 structured
// phase emissions and SIFTU-03 clean stopped-checkpoint persistence on baseline
// cancellation.
func TestOrchestratorProgressPhasesAndBaselineCancel(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("emits structured phases through completion", func(t *testing.T) {
		var phases []string
		orch := NewOrchestrator(RunConfig{
			RunID: "si-phases", CheckpointDir: t.TempDir(),
			ExpandConcurrency: 1, EvalConcurrency: 1,
			CodingPriced: true, ExpandPriced: true, JudgePriced: true, Seed: 21,
			StartedAt: time.Now().UTC().Add(-time.Second),
			Settings:  Settings{MaxCostUSD: 5.0, MaxNodes: 2, MaxComparisons: 1, JudgeModel: "j"},
		}, Callbacks{
			EvaluateEasy: func(_ context.Context, _ Node) (EvalOutcome, error) {
				return EvalOutcome{Passed: true, Score: 1}, nil
			},
			EvaluateFull: func(_ context.Context, nd Node) (EvalOutcome, error) {
				score := 0.4
				if nd.ID > 0 {
					score = 0.9
				}
				return EvalOutcome{Passed: true, Score: score, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Summary: "candidate-1", Files: map[string]string{"a.md": "v1"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01}}, nil
			},
			Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
				return 1, "better", api.Usage{Calls: 1, CostUSD: 0.01}, nil
			},
			OnProgress: func(cp Checkpoint) {
				if cp.Progress != nil {
					phases = append(phases, cp.Progress.Phase)
				}
			},
		})
		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		require.NotNil(t, res.Checkpoint.Progress)
		assert.Equal(t, ProgressCompleted, res.Checkpoint.Progress.Phase)
		assert.Greater(t, res.Checkpoint.Progress.ElapsedSeconds, 0.0)
		assert.Equal(t, "candidate-1", res.Checkpoint.Progress.LatestNodeSummary)
		for _, want := range []string{ProgressEvaluating, ProgressCheckpointed, ProgressExpanding, ProgressEasyGate, ProgressJudging, ProgressCompleted} {
			assert.Contains(t, phases, want)
		}
	})

	t.Run("cancel during baseline persists stopped checkpoint", func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		orch := NewOrchestrator(RunConfig{
			RunID: "si-base-cancel", CheckpointDir: dir,
			CodingPriced: true, ExpandPriced: true, JudgePriced: true, Seed: 22,
			Settings: Settings{MaxCostUSD: 5.0, MaxNodes: 2},
		}, Callbacks{
			EvaluateFull: func(ectx context.Context, _ Node) (EvalOutcome, error) {
				cancel()
				return EvalOutcome{}, ectx.Err()
			},
		})
		res, err := orch.Run(ctx)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Equal(t, StatusStopped, res.Checkpoint.Status)
		require.NotNil(t, res.Checkpoint.Progress)
		assert.Equal(t, ProgressStopped, res.Checkpoint.Progress.Phase)
		loaded, lerr := LoadCheckpoint(dir, "si-base-cancel")
		require.NoError(t, lerr)
		assert.Equal(t, StatusStopped, loaded.Status)
	})
}

func recordMaxConcurrency(cur *atomic.Int32, peak *atomic.Int32) func() {
	n := cur.Add(1)
	for {
		prev := peak.Load()
		if n <= prev || peak.CompareAndSwap(prev, n) {
			break
		}
	}
	return func() { cur.Add(-1) }
}

func TestOrchestratorConcurrentJudging(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("bounded concurrent incumbent and frontier judging", func(t *testing.T) {
		var seq atomic.Int32
		var inFlight, peakAll, incInFlight, peakInc, frInFlight, peakFr atomic.Int32
		var incOnce, frOnce sync.Once
		twoInc := make(chan struct{})
		twoFr := make(chan struct{})

		orch := NewOrchestrator(RunConfig{
			RunID: "si-concurrent-judge", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.01, EstJudgeUSD: 0.01, EstEvalUSD: 0.01,
			CodingPriced: true, ExpandPriced: true, JudgePriced: true, FrontierPriced: true, Seed: 31,
			Settings: Settings{
				MaxCostUSD: 10.0, MaxNodes: 6, MaxComparisons: 5,
				JudgeModel: "j", FrontierJudgeModel: "fj", MaxWallTime: "1m",
			},
		}, Callbacks{
			Expand: func(_ context.Context, parent Node, _ string) (CandidatePatch, error) {
				n := int(seq.Add(1))
				return CandidatePatch{
					Summary: fmt.Sprintf("cand-%d", n),
					Files:   map[string]string{"a.md": fmt.Sprintf("v%d-from-%d", n, parent.ID)},
					Usage:   api.Usage{Calls: 1, CostUSD: 0.01, Priced: true},
				}, nil
			},
			Judge: func(_ context.Context, model string, candA, candB map[string]string) (int, string, api.Usage, error) {
				doneAll := recordMaxConcurrency(&inFlight, &peakAll)
				defer doneAll()
				if model == "fj" {
					doneFr := recordMaxConcurrency(&frInFlight, &peakFr)
					defer doneFr()
					if frInFlight.Load() >= 2 {
						frOnce.Do(func() { close(twoFr) })
					}
					select {
					case <-twoFr:
					case <-time.After(2 * time.Second):
					}
				} else {
					doneInc := recordMaxConcurrency(&incInFlight, &peakInc)
					defer doneInc()
					if incInFlight.Load() >= 2 {
						incOnce.Do(func() { close(twoInc) })
					}
					select {
					case <-twoInc:
					case <-time.After(50 * time.Millisecond):
					}
				}
				if candA["a.md"] >= candB["a.md"] {
					return 1, "A wins", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
				}
				return 2, "B wins", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
			},
		})

		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Len(t, res.Checkpoint.Nodes, 6)
		// 1+2+3+4+5 = 15 incumbent comparisons + C(5,2) = 10 frontier pairs = 25 total.
		assert.Equal(t, 25, res.Checkpoint.Cost.JudgeCalls)
		assert.Zero(t, res.Checkpoint.Cost.ReservedUSD)
		assert.GreaterOrEqual(t, int(peakInc.Load()), 2, "incumbent comparisons should run concurrently")
		assert.LessOrEqual(t, int(peakInc.Load()), maxJudgeConcurrency)
		assert.GreaterOrEqual(t, int(peakFr.Load()), 2, "frontier pairs should run concurrently")
		assert.LessOrEqual(t, int(peakFr.Load()), maxJudgeConcurrency)
		assert.LessOrEqual(t, int(peakAll.Load()), maxJudgeConcurrency)

		var totalWins float64
		for _, row := range res.Checkpoint.Wins {
			for _, w := range row {
				totalWins += w
			}
		}
		assert.InDelta(t, 25.0, totalWins, 1e-6)
	})

	t.Run("cancel while frontier judge jobs are queued releases reserved tokens", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var judgeCalls atomic.Int32
		orch := NewOrchestrator(RunConfig{
			RunID: "si-frontier-queued-cancel", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.01, EstJudgeUSD: 0.01, ExpandPriced: true, FrontierPriced: true, Seed: 32,
			Settings: Settings{MaxCostUSD: 10.0, MaxNodes: 6, MaxComparisons: 0, FrontierJudgeModel: "fj"},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "x"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}}, nil
			},
			Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
				if judgeCalls.Add(1) == 1 {
					cancel()
				}
				time.Sleep(15 * time.Millisecond)
				return 1, "ok", api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}, nil
			},
		})

		res, err := orch.Run(ctx)
		require.NoError(t, err)
		assert.Equal(t, StatusStopped, res.Checkpoint.Status)
		assert.Zero(t, res.Checkpoint.Cost.ReservedUSD)
		assert.Less(t, int(judgeCalls.Load()), 10, "queued judge jobs should skip after cancellation")
	})

	t.Run("frontier judge reserves sequentially up to budget cap", func(t *testing.T) {
		var judgeCalls atomic.Int32
		orch := NewOrchestrator(RunConfig{
			RunID: "si-frontier-partial-cap", ExpandConcurrency: 1, EvalConcurrency: 1,
			EstExpandUSD: 0.01, EstJudgeUSD: 0.10, ExpandPriced: true, FrontierPriced: true, Seed: 33,
			Settings: Settings{MaxCostUSD: 0.25, MaxNodes: 5, MaxComparisons: 0, FrontierJudgeModel: "fj"},
		}, Callbacks{
			Expand: func(_ context.Context, _ Node, _ string) (CandidatePatch, error) {
				return CandidatePatch{Files: map[string]string{"a.md": "x"}, Usage: api.Usage{Calls: 1, CostUSD: 0.01, Priced: true}}, nil
			},
			Judge: func(_ context.Context, _ string, _, _ map[string]string) (int, string, api.Usage, error) {
				judgeCalls.Add(1)
				return 1, "ok", api.Usage{Calls: 1, CostUSD: 0.05, Priced: true}, nil
			},
		})

		res, err := orch.Run(context.Background())
		require.NoError(t, err)
		assert.Equal(t, StatusCompleted, res.Checkpoint.Status)
		assert.Contains(t, res.Checkpoint.StopReason, ErrBudgetExceeded.Error())
		assert.Equal(t, int32(2), judgeCalls.Load())
		assert.Zero(t, res.Checkpoint.Cost.ReservedUSD)
	})
}
