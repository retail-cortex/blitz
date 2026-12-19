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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func TestSessionSelfImproveAndRecommend(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)

	got, err := w.SessionSelfImprove(ctx, sess.ID)
	require.NoError(t, err)
	assert.False(t, got.Enabled)
	assert.True(t, got.Nudge)
	assert.True(t, got.UseSkillRubrics)
	assert.InDelta(t, 5.00, got.MaxCostUSD, 1e-6)
	assert.Equal(t, "claude-haiku-4-5", got.CodingModel)

	updated, err := w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{
		Enabled:           true,
		Nudge:             true,
		UseSkillRubrics:   true,
		CodingModel:       "claude-haiku-4-5",
		ExpandModel:       "claude-sonnet-5",
		JudgeModel:        "claude-opus-5",
		MaxCostUSD:        4.00,
		MaxNodes:          8,
		MaxComparisons:    5,
		ConsistencyTrials: 2,
		MaxWallTime:       "20m",
	})
	require.NoError(t, err)
	assert.True(t, updated.Enabled)
	assert.InDelta(t, 4.00, updated.MaxCostUSD, 1e-6)
	assert.Equal(t, 8, updated.MaxNodes)
	assert.Equal(t, 2, updated.ConsistencyTrials)

	var invalid *api.InvalidSettingError
	_, err = w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{MaxComparisons: 11})
	assert.ErrorAs(t, err, &invalid)
	_, err = w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{MaxWallTime: "bogus"})
	assert.ErrorAs(t, err, &invalid)

	rec, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		SessionID: sess.ID,
		Target:    "habits",
	})
	require.NoError(t, err)
	assert.Equal(t, "habits", rec.Target)
	assert.Equal(t, "harness", rec.Mode)
	assert.True(t, rec.CodingPriced)
	assert.True(t, rec.ExpandPriced)
	assert.True(t, rec.JudgePriced)
	assert.Greater(t, rec.EstTotalUSD, 0.0)
	assert.Len(t, rec.Presets, 3)
	assert.Contains(t, rec.Command, "/si run habits")
}

func TestBuildSiftSkillRubricAndHabitProfile(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.Audit.Enabled = true
	})
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "go.mod"), []byte("module example.com/test\n"), 0o644))
	rubric := w.buildSiftSkillRubric([]string{"pkg/engine/sift.go"})
	assert.Contains(t, rubric.Skills, "code-review")
	assert.Contains(t, rubric.Skills, "go")
	assert.NotEmpty(t, rubric.Summary)

	sess, err := w.NewSession()
	require.NoError(t, err)
	require.NoError(t, w.Storage().AddMessage("user", "fix bug"))
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindPrompt, Detail: "fix bug"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing lock"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing lock"})

	prof := w.buildHabitProfile()
	assert.Contains(t, prof.Stack, "go")
	assert.NotEmpty(t, prof.Findings)
}

func TestOfferSelfImproveNudgeAndSnooze(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.Audit.Enabled = true
		cfg.Harness.ReflectThreshold = 1
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	sess, err := w.NewSession()
	require.NoError(t, err)
	require.NoError(t, w.Storage().AddMessage("user", "run tests"))

	var events []api.Event
	on := func(e api.Event) { events = append(events, e) }
	now := time.Now()

	// Disabled by default -> no nudge.
	w.offerSelfImprove(sess.ID, on, now)
	assert.Empty(t, events)

	// Enable /si in session and record patterned failures.
	_, err = w.SetSessionSelfImprove(ctx, sess.ID, api.SelfImproveSettings{
		Enabled:     true,
		Nudge:       true,
		MaxCostUSD:  5.00,
		CodingModel: "claude-haiku-4-5",
		ExpandModel: "claude-sonnet-5",
		JudgeModel:  "claude-opus-5",
	})
	require.NoError(t, err)
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindPrompt, Detail: "run tests"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "race in map"})
	w.audit.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "race in map"})

	w.offerSelfImprove(sess.ID, on, now)
	require.Len(t, events, 1)
	require.NotNil(t, events[0].SelfImprove)
	assert.Contains(t, events[0].SelfImprove.Reason, "verify_diff")
	assert.InDelta(t, 5.00, events[0].SelfImprove.MaxCostUSD, 1e-6)
	assert.Contains(t, events[0].SelfImprove.Command, "/si run habits")

	// Throttled within 24h.
	w.offerSelfImprove(sess.ID, on, now.Add(time.Hour))
	assert.Len(t, events, 1)

	// Snooze prevents nudges after 24h too.
	w.SnoozeSelfImprove(now.Add(time.Hour))
	w.offerSelfImprove(sess.ID, on, now.Add(48*time.Hour))
	assert.Len(t, events, 1)
}

func TestBlitzCommandSIAndSchedule(t *testing.T) {
	w, _ := openTestWith(t, func(cfg *config.Config) {
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	assert.False(t, w.SelfImproveDue(time.Now()))

	res, err := w.RunBlitzCommand(ctx, "si status", nil, false, nil)
	require.NoError(t, err)
	assert.NotNil(t, res.Result)

	recRes, err := w.RunBlitzCommand(ctx, "si recommend", map[string]any{"target": "habits", "budget": 3.0}, false, nil)
	require.NoError(t, err)
	rec, ok := recRes.Result.(api.SelfImproveRecommendation)
	require.True(t, ok)
	assert.InDelta(t, 3.0, rec.MaxCostUSD, 1e-6)
}

func TestSelfImproveDiffAndHumanGatedApply(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()

	commitIn(t, dir, ".agents/AGENTS.md", "# Base Instructions\n", "base agents", false)

	wt, err := w.siftCreateWorktree("HEAD")
	require.NoError(t, err)
	commitIn(t, wt.Path, ".agents/AGENTS.md", "# Improved Instructions\nAlways run tests.\n", "candidate edit", false)

	cp := sift.Checkpoint{
		RunID:      "si-e2e-1",
		Workspace:  dir,
		Target:     "habits",
		Mode:       sift.ModeHarness,
		Status:     sift.StatusCompleted,
		AllowPaths: config.DefaultSelfImproveAllowPaths,
		BestNodeID: 1,
		Nodes: []sift.Node{
			{ID: 0, ParentID: -1, Summary: "root"},
			{ID: 1, ParentID: 0, Branch: wt.Branch, Worktree: wt.Path, Summary: "add test-first rule", ChangedFiles: []string{".agents/AGENTS.md"}, Accuracy: 0.9, BTScore: 1.5, EvalDone: true},
		},
	}
	require.NoError(t, sift.SaveCheckpoint(w.siftCheckpointDir(), cp))

	runs, err := w.ListSelfImproveRuns(ctx, 5)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, "si-e2e-1", runs[0].RunID)

	diff, err := w.GetSelfImproveDiff(ctx, "si-e2e-1", -1)
	require.NoError(t, err)
	assert.Equal(t, 1, diff.NodeID)
	assert.Contains(t, diff.Diff, "Always run tests.")
	// Working tree must remain untouched before /si apply.
	assert.Equal(t, "# Base Instructions\n", read(t, dir, ".agents/AGENTS.md"))

	applied, err := w.ApplySelfImproveNode(ctx, "si-e2e-1", 1)
	require.NoError(t, err)
	assert.Equal(t, []string{".agents/AGENTS.md"}, applied.ChangedFiles)
	assert.Equal(t, "# Improved Instructions\nAlways run tests.\n", read(t, dir, ".agents/AGENTS.md"))
}

func TestStartSelfImproveCodeModeE2E(t *testing.T) {
	w, _ := remoteRepos(t)
	ctx := context.Background()
	dir := w.Dir()
	commitIn(t, dir, "app.txt", "baseline\n", "base app", false)

	w.setSettings(func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
		c.Sandbox.Shell = "off"
		c.SelfImprove.Enabled = true
		c.SelfImprove.CodingModel = "claude-haiku-4-5"
		c.SelfImprove.ExpandModel = "claude-sonnet-5"
		c.SelfImprove.JudgeModel = "claude-opus-5"
	})
	editCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": "app.txt", "content": "improved\n", "overwrite": true},
		}}},
	}
	w.newModel = func(_ context.Context, c *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = c.ModelName()
		}
		var m *runtime.MockLLM
		if name == "claude-sonnet-5" {
			m = runtime.NewMockLLM(name, editCall, text("Updated app.txt"))
		} else {
			m = runtime.NewMockLLM(name, text(`{"winner": "A", "reason": "passes benchmark"}`))
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 25}
		return m, nil
	}

	gateOut, gateErr := w.siftEvalCodeCmd(ctx, sift.Node{Worktree: dir}, "test -f app.txt", "exit", time.Minute)
	require.NoError(t, gateErr)
	require.True(t, gateOut.Passed, "direct gate failed: %s | %s", gateOut.Summary, gateOut.FailureText)

	patch, expErr := w.siftExpandNode(ctx, sift.ModeCode, "app-bench", sift.Settings{ExpandModel: "claude-sonnet-5"}, []string{"app.txt"}, sift.HabitProfile{}, sift.Node{ID: 0}, "")
	require.NoError(t, expErr, "siftExpandNode failed")
	require.NotEmpty(t, patch.Branch)
	w.siftRemoveWorktree(patch.Worktree, true)

	var updates int
	res, err := w.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target:     "app-bench",
		Mode:       sift.ModeCode,
		AllowPaths: []string{"app.txt"},
		EasyCmd:    "test -f app.txt",
		EvalCmd:    `grep -q improved app.txt && echo '{"score": 1.0}' || echo '{"score": 0.2}'`,
		Settings: api.SelfImproveSettings{
			MaxCostUSD:     5.0,
			MaxNodes:       2,
			MaxComparisons: 1,
			MaxWallTime:    "2m",
		},
	}, func(_ api.SelfImproveRun) {
		updates++
	})
	require.NoError(t, err)
	assert.Equal(t, string(sift.StatusCompleted), res.Status)
	assert.Empty(t, res.StopReason, "stop reason: %s", res.StopReason)
	assert.Greater(t, updates, 0)
	require.GreaterOrEqual(t, len(res.Nodes), 2)
	assert.Equal(t, 1, res.BestNodeID)
	assert.InDelta(t, 0.2, res.Nodes[0].Accuracy, 1e-6)
	assert.InDelta(t, 1.0, res.Nodes[1].Accuracy, 1e-6)

	// Working tree stays clean until user explicitly runs ApplySelfImproveNode.
	assert.Equal(t, "baseline\n", read(t, dir, "app.txt"))
	_, err = w.ApplySelfImproveNode(ctx, res.RunID, res.BestNodeID)
	require.NoError(t, err)
	assert.Equal(t, "improved\n", read(t, dir, "app.txt"))
}
