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

package client

import (
	"context"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteSelfImprove(t *testing.T) {
	r := attach(t, func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	s, err := r.NewSession()
	require.NoError(t, err)

	si, err := r.SetSessionSelfImprove(ctx, s.ID, api.SelfImproveSettings{
		Enabled:     true,
		Nudge:       true,
		CodingModel: "claude-haiku-4-5",
		ExpandModel: "claude-sonnet-5",
		JudgeModel:  "claude-opus-5",
		MaxCostUSD:  4.25,
	})
	require.NoError(t, err)
	assert.True(t, si.Enabled)
	assert.InDelta(t, 4.25, si.MaxCostUSD, 1e-6)

	got, err := r.SessionSelfImprove(ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, si, got)

	rec, err := r.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{SessionID: s.ID, Target: "habits"})
	require.NoError(t, err)
	assert.Equal(t, "habits", rec.Target)
	assert.Greater(t, rec.EstTotalUSD, 0.0)

	runs, err := r.ListSelfImproveRuns(ctx, 5)
	require.NoError(t, err)
	assert.Empty(t, runs)

	stopped, err := r.StopSelfImprove(ctx, "none")
	require.NoError(t, err)
	assert.Equal(t, "stopped", stopped.Status)

	_, err = r.GetSelfImproveDiff(ctx, "missing", 1)
	assert.Error(t, err)
	_, err = r.ApplySelfImproveNode(ctx, "missing", 1)
	assert.Error(t, err)

	converted := siftRunFromPB(&pb.SelfImproveRun{
		RunId:       "si-1",
		Workspace:   "/ws",
		Target:      "habits",
		Mode:        "harness",
		Status:      "completed",
		BestNodeId:  1,
		JudgeBestId: 1,
		Nodes: []*pb.SelfImproveNode{{
			Id:           1,
			ParentId:     0,
			Branch:       "blitz/si-1",
			Summary:      "better",
			ChangedFiles: []string{".agents/AGENTS.md"},
			BtScore:      1.8,
			Accuracy:     0.9,
			EvalDone:     true,
		}},
		Cost: &pb.SelfImproveCost{MaxCostUsd: 5.0, TotalUsd: 0.42, ExpandUsd: 0.2, JudgeUsd: 0.1, EvalUsd: 0.12, ExpandCalls: 1, JudgeCalls: 2, EvalCalls: 1},
	})
	assert.Equal(t, "si-1", converted.RunID)
	require.Len(t, converted.Nodes, 1)
	assert.InDelta(t, 0.42, converted.Cost.TotalUSD, 1e-6)
	assert.Equal(t, api.SelfImproveRun{}, siftRunFromPB(nil))

	ev, ok := event(&pb.TurnEvent{Kind: &pb.TurnEvent_SelfImproveDue{SelfImproveDue: &pb.SelfImproveDue{
		Target:     "habits",
		Reason:     "2 patterns",
		Patterns:   2,
		EstCostUsd: 1.25,
		MaxCostUsd: 5.00,
		Command:    "/si run habits",
	}}})
	require.True(t, ok)
	require.NotNil(t, ev.SelfImprove)
	assert.Equal(t, "/si run habits", ev.SelfImprove.Command)
}
