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

package server

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServerSelfImproveRPCs(t *testing.T) {
	ctx := context.Background()
	c, _ := serveEvery(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	dir := t.TempDir()
	sessRes, err := c.sessions.NewSession(ctx, connect.NewRequest(&pb.NewSessionRequest{Workspace: dir}))
	require.NoError(t, err)
	sessID := sessRes.Msg.Session.Id

	got, err := c.sessions.GetSessionSelfImprove(ctx, connect.NewRequest(&pb.GetSessionSelfImproveRequest{Workspace: dir, SessionId: sessID}))
	require.NoError(t, err)
	assert.False(t, got.Msg.Settings.Enabled)
	assert.InDelta(t, 5.00, got.Msg.Settings.MaxCostUsd, 1e-6)

	setRes, err := c.sessions.SetSessionSelfImprove(ctx, connect.NewRequest(&pb.SetSessionSelfImproveRequest{
		Workspace: dir,
		SessionId: sessID,
		Settings: &pb.SelfImproveSettings{
			Enabled:     true,
			Nudge:       true,
			CodingModel: "claude-haiku-4-5",
			ExpandModel: "claude-sonnet-5",
			JudgeModel:  "claude-opus-5",
			MaxCostUsd:  4.50,
		},
	}))
	require.NoError(t, err)
	assert.True(t, setRes.Msg.Settings.Enabled)
	assert.InDelta(t, 4.50, setRes.Msg.Settings.MaxCostUsd, 1e-6)

	rec, err := c.workspaces.RecommendSelfImprove(ctx, connect.NewRequest(&pb.RecommendSelfImproveRequest{
		Workspace: dir,
		SessionId: sessID,
		Target:    "habits",
	}))
	require.NoError(t, err)
	assert.Equal(t, "habits", rec.Msg.Target)
	assert.Equal(t, "claude-haiku-4-5", rec.Msg.CodingModel)
	assert.Greater(t, rec.Msg.EstTotalUsd, 0.0)

	runs, err := c.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: dir, Limit: 5}))
	require.NoError(t, err)
	assert.Empty(t, runs.Msg.Runs)

	stopRes, err := c.workspaces.StopSelfImprove(ctx, connect.NewRequest(&pb.StopSelfImproveRequest{Workspace: dir, RunId: "none"}))
	require.NoError(t, err)
	assert.Equal(t, "stopped", stopRes.Msg.Run.Status)

	ev := eventMsg(api.Event{SelfImprove: &api.SelfImproveDue{
		Target:     "habits",
		Reason:     "2 patterns",
		Patterns:   2,
		EstCostUSD: 1.25,
		MaxCostUSD: 5.00,
		Command:    "/si run habits",
	}})
	k, ok := ev.Kind.(*pb.TurnEvent_SelfImproveDue)
	require.True(t, ok)
	assert.Equal(t, "/si run habits", k.SelfImproveDue.Command)
}
