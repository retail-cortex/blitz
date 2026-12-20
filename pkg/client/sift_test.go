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
	"iter"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/service/servicetest"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
	"google.golang.org/protobuf/types/known/timestamppb"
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
	assert.Equal(t, "habits", rec.ArtifactKind)
	assert.NotEmpty(t, rec.DefaultAllowPaths)
	assert.NotEmpty(t, rec.EvalSource)
	assert.False(t, rec.RequiresEvalCmd)
	assert.Greater(t, rec.EstTotalUSD, 0.0)

	// SIFTA-04: Remote client preserves artifact introspection metadata.
	evalRec, err := r.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{SessionID: s.ID, Target: "eval:basics"})
	require.NoError(t, err)
	assert.Equal(t, "eval", evalRec.ArtifactKind)
	assert.Equal(t, "meta_eval", evalRec.Mode)
	assert.Equal(t, []string{".agents/evals/basics.md"}, evalRec.DefaultAllowPaths)
	assert.Contains(t, evalRec.EvalSource, "meta-eval")
	assert.False(t, evalRec.RequiresEvalCmd)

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

func TestRemoteSelfImproveErrors(t *testing.T) {
	r := attach(t, func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
	})
	ctx := context.Background()
	s, err := r.NewSession()
	require.NoError(t, err)

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	cases := []struct {
		name string
		call func() error
	}{
		{
			name: "SessionSelfImprove missing session",
			call: func() error {
				_, err := r.SessionSelfImprove(ctx, "no-such-session")
				return err
			},
		},
		{
			name: "SetSessionSelfImprove invalid setting",
			call: func() error {
				_, err := r.SetSessionSelfImprove(ctx, s.ID, api.SelfImproveSettings{MaxComparisons: 99})
				return err
			},
		},
		{
			name: "RecommendSelfImprove canceled context",
			call: func() error {
				_, err := r.RecommendSelfImprove(canceledCtx, api.SelfImproveRecommendRequest{SessionID: s.ID, Target: "habits"})
				return err
			},
		},
		{
			name: "StartSelfImprove canceled context stream open error",
			call: func() error {
				_, err := r.StartSelfImprove(canceledCtx, api.SelfImproveStartRequest{Target: "habits"}, nil)
				return err
			},
		},
		{
			name: "StartSelfImprove server stream error missing eval_cmd",
			call: func() error {
				_, err := r.StartSelfImprove(ctx, api.SelfImproveStartRequest{
					Target: "bench",
					Mode:   "code",
				}, nil)
				return err
			},
		},
		{
			name: "StopSelfImprove canceled context",
			call: func() error {
				_, err := r.StopSelfImprove(canceledCtx, "r1")
				return err
			},
		},
		{
			name: "ListSelfImproveRuns canceled context",
			call: func() error {
				_, err := r.ListSelfImproveRuns(canceledCtx, 5)
				return err
			},
		},
		{
			name: "GetSelfImproveDiff missing run",
			call: func() error {
				_, err := r.GetSelfImproveDiff(ctx, "missing", 1)
				return err
			},
		},
		{
			name: "ApplySelfImproveNode missing run",
			call: func() error {
				_, err := r.ApplySelfImproveNode(ctx, "missing", 1)
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.call())
		})
	}
}

func TestRemoteStartSelfImproveE2E(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MODENV_PREFIX", "")

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Blitz Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Blitz Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
	}
	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("baseline\n"), 0o644))
	runGit("add", "app.txt")
	runGit("commit", "-m", "initial")

	editCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": "app.txt", "content": "improved\n", "overwrite": true},
		}}},
	}
	s := servicetest.New(func(ctx context.Context, wsDir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = wsDir
		cfg.Session.StorageDir = t.TempDir()
		cfg.Images.Dir = t.TempDir()
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.Sandbox.Shell = "off"
		cfg.SelfImprove.Enabled = true
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("claude-opus-5"),
			NewModel: func(_ context.Context, c *config.Config, ref string) (model.LLM, error) {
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
			},
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	ctx := context.Background()
	r, err := AttachHTTP(ctx, http.DefaultClient, srv.URL, dir, nil)
	require.NoError(t, err)

	var updates []api.SelfImproveRun
	res, err := r.StartSelfImprove(ctx, api.SelfImproveStartRequest{
		Target:     "app-bench",
		Mode:       "code",
		AllowPaths: []string{"app.txt"},
		EasyCmd:    "test -f app.txt",
		EvalCmd:    `grep -q improved app.txt && echo '{"score": 1.0}' || echo '{"score": 0.2}'`,
		Settings: api.SelfImproveSettings{
			MaxCostUSD:     5.0,
			MaxNodes:       2,
			MaxComparisons: 1,
			MaxWallTime:    "2m",
		},
	}, func(update api.SelfImproveRun) {
		updates = append(updates, update)
	})
	require.NoError(t, err)
	assert.Equal(t, "completed", res.Status)
	assert.NotEmpty(t, updates)
	require.GreaterOrEqual(t, len(res.Nodes), 2)
	assert.Equal(t, 1, res.BestNodeID)

	runs, err := r.ListSelfImproveRuns(ctx, 5)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	assert.Equal(t, res.RunID, runs[0].RunID)

	diff, err := r.GetSelfImproveDiff(ctx, res.RunID, res.BestNodeID)
	require.NoError(t, err)
	assert.Equal(t, res.RunID, diff.RunID)
	assert.Equal(t, 1, diff.NodeID)
	assert.Contains(t, diff.Diff, "improved")

	applied, err := r.ApplySelfImproveNode(ctx, res.RunID, res.BestNodeID)
	require.NoError(t, err)
	assert.Equal(t, res.RunID, applied.RunID)
	assert.Equal(t, []string{"app.txt"}, applied.ChangedFiles)
	raw, err := os.ReadFile(filepath.Join(dir, "app.txt"))
	require.NoError(t, err)
	assert.Equal(t, "improved\n", string(raw))
}

func TestSiftPBConversions(t *testing.T) {
	created := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	updated := created.Add(2 * time.Minute)
	settings := api.SelfImproveSettings{
		Enabled:            true,
		Nudge:              true,
		UseSkillRubrics:    true,
		CodingModel:        "claude-haiku-4-5",
		ExpandModel:        "claude-sonnet-5",
		JudgeModel:         "claude-opus-5",
		FrontierJudgeModel: "claude-opus-5",
		MaxCostUSD:         6.5,
		AllowUnpriced:      true,
		MaxNodes:           10,
		MaxComparisons:     4,
		ConsistencyTrials:  2,
		MaxWallTime:        "15m",
	}
	assert.Equal(t, settings, siftSettingsFromPB(siftSettingsToPB(settings)))
	assert.Equal(t, api.SelfImproveSettings{}, siftSettingsFromPB(nil))
	assert.Equal(t, api.SelfImproveDiff{}, siftDiffFromPB(nil))

	got := siftRunFromPB(&pb.SelfImproveRun{
		RunId:       "si-conv",
		Workspace:   "/ws",
		Target:      "habits",
		Mode:        "harness",
		Status:      "completed",
		StopReason:  "nodes",
		Settings:    siftSettingsToPB(settings),
		AllowPaths:  []string{".agents/AGENTS.md"},
		BestNodeId:  1,
		JudgeBestId: 1,
		Nodes: []*pb.SelfImproveNode{{
			Id:            1,
			ParentId:      0,
			Branch:        "blitz/si-conv",
			Summary:       "summary",
			ChangedFiles:  []string{".agents/AGENTS.md"},
			BtScore:       1.5,
			Accuracy:      0.95,
			RawAccuracies: []float64{0.9, 1.0},
			EvalDone:      true,
			FailedGate:    false,
			Visits:        2,
			BtRank:        1,
			AccRank:       1,
		}},
		Cost: &pb.SelfImproveCost{
			MaxCostUsd:    6.5,
			TotalUsd:      0.5,
			ReservedUsd:   0.05,
			ExpandUsd:     0.2,
			JudgeUsd:      0.15,
			EvalUsd:       0.15,
			ExpandCalls:   1,
			JudgeCalls:    2,
			EvalCalls:     3,
			UnpricedCalls: 1,
		},
		CreatedAt:  timestamppb.New(created),
		UpdatedAt:  timestamppb.New(updated),
		Active:     true,
		Background: true,
		Progress: &pb.SelfImproveEvent{
			Phase:             "judging",
			ActiveNodes:       2,
			ElapsedSeconds:    12.5,
			LatestNodeSummary: "summary",
		},
	})
	assert.Equal(t, "si-conv", got.RunID)
	assert.Equal(t, settings, got.Settings)
	assert.Equal(t, created, got.CreatedAt)
	assert.Equal(t, updated, got.UpdatedAt)
	assert.True(t, got.Active)
	assert.True(t, got.Background)
	require.NotNil(t, got.Progress)
	assert.Equal(t, "judging", got.Progress.Phase)
	assert.Equal(t, 2, got.Progress.ActiveNodes)
	assert.InDelta(t, 12.5, got.Progress.ElapsedSeconds, 1e-6)
	assert.Equal(t, "summary", got.Progress.LatestNodeSummary)
	assert.Nil(t, siftEventFromPB(nil))
	require.Len(t, got.Nodes, 1)
	assert.Equal(t, []float64{0.9, 1.0}, got.Nodes[0].RawAccuracies)
	assert.Equal(t, 1, got.Cost.UnpricedCalls)
}

type blockingSiftLLM struct {
	calls chan struct{}
}

func (blockingSiftLLM) Name() string                     { return "blocking-sift" }
func (blockingSiftLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (b blockingSiftLLM) GenerateContent(ctx context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		select {
		case b.calls <- struct{}{}:
		default:
		}
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}

// TestRemoteSelfImproveBackgroundWatchAndStop proves SIFTU-01 (background run
// survives starter disconnect, WatchSelfImproveRun attaches, ListSelfImproveRuns
// merges active run), SIFTU-02 (structured Progress events), and SIFTU-03
// (idempotent StopSelfImprove) through the Remote client.
func TestRemoteSelfImproveBackgroundWatchAndStop(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MODENV_PREFIX", "")

	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	runGit := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Blitz Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Blitz Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v: %s", args, string(out))
	}
	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.txt"), []byte("baseline\n"), 0o644))
	runGit("add", "app.txt")
	runGit("commit", "-m", "initial")

	llm := blockingSiftLLM{calls: make(chan struct{}, 8)}
	s := servicetest.New(func(ctx context.Context, wsDir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = wsDir
		cfg.Session.StorageDir = t.TempDir()
		cfg.Images.Dir = t.TempDir()
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.Sandbox.Shell = "off"
		cfg.SelfImprove.Enabled = true
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
		return engine.Open(ctx, cfg, engine.Options{
			Model: runtime.NewMockLLM("claude-opus-5"),
			NewModel: func(context.Context, *config.Config, string) (model.LLM, error) {
				return llm, nil
			},
		})
	})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })

	ctx := context.Background()
	r, err := AttachHTTP(ctx, http.DefaultClient, srv.URL, dir, nil)
	require.NoError(t, err)

	// SIFTU-01: Launch in background, disconnect starter upon receiving first event.
	startCtx, disconnect := context.WithCancel(ctx)
	var runID string
	_, _ = r.StartSelfImprove(startCtx, api.SelfImproveStartRequest{
		Target:     "app-bench",
		Mode:       "code",
		AllowPaths: []string{"app.txt"},
		EasyCmd:    "test -f app.txt",
		EvalCmd:    `echo '{"score": 0.5}'`,
		Background: true,
		Settings: api.SelfImproveSettings{
			MaxCostUSD: 5.0, MaxNodes: 2, MaxComparisons: 1, MaxWallTime: "2m",
		},
	}, func(u api.SelfImproveRun) {
		if runID == "" && u.RunID != "" {
			runID = u.RunID
			assert.True(t, u.Active)
			assert.True(t, u.Background)
			assert.NotNil(t, u.Progress)
			disconnect()
		}
	})
	disconnect()
	require.NotEmpty(t, runID)

	select {
	case <-llm.calls:
	case <-time.After(15 * time.Second):
		t.Fatal("timed out waiting for background expand LLM call")
	}

	// ListSelfImproveRuns exposes active background run and structured Progress.
	listed, err := r.ListSelfImproveRuns(ctx, 5)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, runID, listed[0].RunID)
	assert.True(t, listed[0].Active)
	assert.True(t, listed[0].Background)
	require.NotNil(t, listed[0].Progress)
	assert.NotEmpty(t, listed[0].Progress.Phase)

	// WatchSelfImproveRun re-attaches and streams updates until stopped.
	attached := make(chan struct{})
	type watchRes struct {
		run     api.SelfImproveRun
		updates []api.SelfImproveRun
		err     error
	}
	watched := make(chan watchRes, 1)
	go func() {
		var out watchRes
		first := true
		out.run, out.err = r.WatchSelfImproveRun(ctx, runID, func(u api.SelfImproveRun) {
			out.updates = append(out.updates, u)
			if first {
				first = false
				close(attached)
			}
		})
		if first {
			close(attached)
		}
		watched <- out
	}()
	<-attached

	// SIFTU-03: Idempotent StopSelfImprove cancels background run cleanly.
	stopped1, err := r.StopSelfImprove(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, runID, stopped1.RunID)
	assert.Equal(t, "stopped", stopped1.Status)
	assert.False(t, stopped1.Active)

	stopped2, err := r.StopSelfImprove(ctx, runID)
	require.NoError(t, err)
	assert.Equal(t, runID, stopped2.RunID)
	assert.Equal(t, "stopped", stopped2.Status)

	wRes := <-watched
	require.NoError(t, wRes.err)
	assert.NotEmpty(t, wRes.updates)
	assert.Equal(t, runID, wRes.run.RunID)
	assert.Equal(t, "stopped", wRes.run.Status)
	assert.False(t, wRes.run.Active)
	require.NotNil(t, wRes.run.Progress)
	assert.Equal(t, "stopped", wRes.run.Progress.Phase)

	// WatchSelfImproveRun on a completed run immediately returns final snapshot.
	doneRun, err := r.WatchSelfImproveRun(ctx, runID, nil)
	require.NoError(t, err)
	assert.Equal(t, runID, doneRun.RunID)
	assert.Equal(t, "stopped", doneRun.Status)
	assert.False(t, doneRun.Active)

	// WatchSelfImproveRun on unknown run or canceled context returns error.
	_, err = r.WatchSelfImproveRun(ctx, "no-such-run", nil)
	assert.Error(t, err)
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = r.WatchSelfImproveRun(cctx, runID, nil)
	assert.Error(t, err)
}
