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

package tui

import (
	"context"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type siBackend struct {
	api.Backend
	session bool
	s       api.SelfImproveSettings
	runs    []api.SelfImproveRun
	sets    int
	applied int
}

func (b *siBackend) ActiveSession() (api.SessionInfo, bool) {
	return api.SessionInfo{ID: "s1"}, b.session
}

func (b *siBackend) SessionSelfImprove(context.Context, string) (api.SelfImproveSettings, error) {
	return b.s, nil
}

func (b *siBackend) SetSessionSelfImprove(_ context.Context, _ string, s api.SelfImproveSettings) (api.SelfImproveSettings, error) {
	b.sets++
	b.s = s
	return s, nil
}

func (b *siBackend) RecommendSelfImprove(_ context.Context, req api.SelfImproveRecommendRequest) (api.SelfImproveRecommendation, error) {
	return api.SelfImproveRecommendation{
		Target:            req.Target,
		Mode:              "harness",
		CodingModel:       "gpt-5-mini",
		ExpandModel:       "gpt-5",
		JudgeModel:        "gpt-5.4",
		EstExpandUSD:      0.40,
		EstJudgeUSD:       0.20,
		EstEvalUSD:        0.60,
		EstTotalUSD:       1.20,
		MaxCostUSD:        5.00,
		MaxNodes:          12,
		MaxComparisons:    6,
		ConsistencyTrials: 1,
		Command:           "/si run habits budget 5.00",
	}, nil
}

func (b *siBackend) ListSelfImproveRuns(context.Context, int) ([]api.SelfImproveRun, error) {
	if b.runs != nil {
		return b.runs, nil
	}
	return nil, nil
}

func (b *siBackend) StartSelfImprove(_ context.Context, req api.SelfImproveStartRequest, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	run := api.SelfImproveRun{
		RunID:      "si-run-1",
		Target:     req.Target,
		Mode:       "harness",
		Status:     "completed",
		BestNodeID: 1,
		Nodes:      []api.SelfImproveNode{{ID: 0, Summary: "root", Accuracy: 0.4}, {ID: 1, ParentID: 0, Summary: "fix", Accuracy: 0.8, BTScore: 1.5}},
		Cost:       api.SelfImproveCost{TotalUSD: 0.25, MaxCostUSD: 5.0},
	}
	if on != nil {
		on(run)
	}
	return run, nil
}

func (b *siBackend) StopSelfImprove(_ context.Context, runID string) (api.SelfImproveRun, error) {
	return api.SelfImproveRun{RunID: runID, Status: "stopped"}, nil
}

func (b *siBackend) GetSelfImproveDiff(_ context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	if nodeID == 9 {
		return api.SelfImproveDiff{RunID: runID, NodeID: 9}, nil
	}
	return api.SelfImproveDiff{RunID: "si-run-1", NodeID: nodeID, Branch: "blitz/si-1", Summary: "fix", Diff: "+rule"}, nil
}

func (b *siBackend) ApplySelfImproveNode(_ context.Context, _ string, nodeID int) (api.SelfImproveDiff, error) {
	b.applied = nodeID
	return api.SelfImproveDiff{RunID: "si-1", NodeID: nodeID, ChangedFiles: []string{".agents/AGENTS.md"}}, nil
}

type siBackendWithRuns struct {
	*siBackend
}

func TestParseSISettingsAndRunArgs(t *testing.T) {
	base := api.SelfImproveSettings{
		Nudge:             true,
		UseSkillRubrics:   true,
		MaxCostUSD:        5.0,
		MaxNodes:          12,
		MaxComparisons:    6,
		ConsistencyTrials: 1,
		MaxWallTime:       "30m",
	}

	got, changed, valid := parseSISettings([]string{"on", "budget", "3.50", "coding", "gpt-5-mini", "expand", "gpt-5", "judge", "gpt-5.4", "nudge", "off", "trials", "2"}, base)
	require.True(t, valid)
	require.True(t, changed)
	assert.True(t, got.Enabled)
	assert.False(t, got.Nudge)
	assert.InDelta(t, 3.50, got.MaxCostUSD, 1e-6)
	assert.Equal(t, "gpt-5-mini", got.CodingModel)
	assert.Equal(t, "gpt-5", got.ExpandModel)
	assert.Equal(t, "gpt-5.4", got.JudgeModel)
	assert.Equal(t, 2, got.ConsistencyTrials)

	_, _, valid = parseSISettings([]string{"budget", "-1"}, base)
	assert.False(t, valid)
	_, _, valid = parseSISettings([]string{"targets", "11"}, base)
	assert.False(t, valid)

	runReq, ok := parseSIRunArgs([]string{"poly", "budget", "4.0", "allow", "pkg/*.go,cmd/*.go", "eval", "go test ./..."})
	require.True(t, ok)
	assert.Equal(t, "poly", runReq.Target)
	assert.Equal(t, "code", runReq.Mode)
	assert.InDelta(t, 4.0, runReq.Settings.MaxCostUSD, 1e-6)
	assert.Equal(t, []string{"pkg/*.go", "cmd/*.go"}, runReq.AllowPaths)
	assert.Equal(t, "go test ./...", runReq.EvalCmd)
}

func TestCmdSI(t *testing.T) {
	ctx := context.Background()
	b := &siBackend{
		session: true,
		s: api.SelfImproveSettings{
			Nudge:             true,
			UseSkillRubrics:   true,
			MaxCostUSD:        5.0,
			MaxNodes:          12,
			MaxComparisons:    6,
			ConsistencyTrials: 1,
			MaxWallTime:       "30m",
		},
	}
	app := &App{Workspace: b}

	out := captureStdout(t, func() { cmdSI(ctx, []string{"on", "budget", "4.5"}, app) })
	assert.Contains(t, out, "budget $4.50")
	assert.Equal(t, 1, b.sets)

	out = captureStdout(t, func() { cmdSI(ctx, []string{"recommend", "habits"}, app) })
	assert.Contains(t, out, "$1.20")
	assert.Contains(t, out, "gpt-5.4")

	out = captureStdout(t, func() { cmdSI(ctx, []string{"results"}, app) })
	assert.Contains(t, out, "No SIFT runs")

	out = captureStdout(t, func() { cmdSI(ctx, []string{"apply", "3"}, app) })
	assert.Equal(t, 3, b.applied)
	assert.Contains(t, out, "Applied node #3")

	out = captureStdout(t, func() { cmdSI(ctx, []string{"apply"}, app) })
	assert.Contains(t, out, "Specify a candidate node ID")

	out = captureStdout(t, func() { cmdSI(ctx, []string{"run", "habits", "trials", "2", "targets", "4"}, app) })
	assert.Contains(t, out, "Starting SIFT")
	assert.Contains(t, out, "si-run-1")

	out = captureStdout(t, func() { cmdSI(ctx, []string{"stop", "si-run-1"}, app) })
	assert.Contains(t, out, "Stopped SIFT run si-run-1")

	out = captureStdout(t, func() { cmdSI(ctx, []string{"diff", "1"}, app) })
	assert.Contains(t, out, "+rule")
	out = captureStdout(t, func() { cmdSI(ctx, []string{"diff", "9"}, app) })
	assert.Contains(t, out, "no file diff")

	b.runs = []api.SelfImproveRun{{
		RunID:      "si-run-1",
		Target:     "habits",
		Mode:       "harness",
		Status:     "completed",
		BestNodeID: 1,
		Cost:       api.SelfImproveCost{TotalUSD: 0.25, MaxCostUSD: 5.0},
		Nodes:      []api.SelfImproveNode{{ID: 0, Summary: "root", Accuracy: 0.4}, {ID: 1, ParentID: 0, Summary: "fix", Accuracy: 0.8, BTScore: 1.5}},
	}}
	out = captureStdout(t, func() { cmdSI(ctx, []string{"results", "si-run-1"}, app) })
	assert.Contains(t, out, "si-run-1")
	assert.Contains(t, out, "node #1")

	out = captureStdout(t, func() {
		cmdSI(ctx, []string{"skills", "off", "frontier-judge", "gpt-5.4", "nodes", "6", "timeout", "10m"}, app)
	})
	assert.Contains(t, out, "skills off")
}
