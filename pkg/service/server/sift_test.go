// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

const siftTestBenchEvalCmd = `grep -q improved app.txt && echo '{"score": 1.0}' || echo '{"score": 0.2}'`

func assertSiftRecommendations(t *testing.T, ctx context.Context, w pb.WorkspaceServiceClient, dir, sessID string) {
	t.Helper()
	rec, err := w.RecommendSelfImprove(ctx, connect.NewRequest(&pb.RecommendSelfImproveRequest{
		Workspace: dir,
		SessionId: sessID,
		Target:    "habits",
	}))
	require.NoError(t, err)
	assert.Equal(t, "habits", rec.Msg.Target)
	assert.Equal(t, "habits", rec.Msg.ArtifactKind)
	assert.NotEmpty(t, rec.Msg.DefaultAllowPaths)
	assert.Equal(t, "synthesized habit cases", rec.Msg.EvalSource)
	assert.False(t, rec.Msg.RequiresEvalCmd)
	assert.Equal(t, "claude-haiku-4-5", rec.Msg.CodingModel)
	assert.Greater(t, rec.Msg.EstTotalUsd, 0.0)

	// SIFTA-04: RecommendSelfImproveResponse returns artifact metadata for typed targets.
	scriptRec, err := w.RecommendSelfImprove(ctx, connect.NewRequest(&pb.RecommendSelfImproveRequest{
		Workspace: dir,
		SessionId: sessID,
		Target:    "script:.agents/scripts/check.py",
	}))
	require.NoError(t, err)
	assert.Equal(t, "script", scriptRec.Msg.ArtifactKind)
	assert.Equal(t, []string{".agents/scripts/check.py"}, scriptRec.Msg.DefaultAllowPaths)
	assert.Equal(t, "eval_cmd", scriptRec.Msg.EvalSource)
	assert.True(t, scriptRec.Msg.RequiresEvalCmd)

	metaRec, err := w.RecommendSelfImprove(ctx, connect.NewRequest(&pb.RecommendSelfImproveRequest{
		Workspace: dir,
		SessionId: sessID,
		Target:    "eval:basics",
	}))
	require.NoError(t, err)
	assert.Equal(t, "eval", metaRec.Msg.ArtifactKind)
	assert.Equal(t, "meta_eval", metaRec.Msg.Mode)
	assert.Equal(t, []string{".agents/evals/basics.md"}, metaRec.Msg.DefaultAllowPaths)
	assert.False(t, metaRec.Msg.RequiresEvalCmd)
}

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

	assertSiftRecommendations(t, ctx, c.workspaces, dir, sessID)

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

func initSiftGitRepo(t *testing.T, fileName, content string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	run := func(args ...string) {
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
	run("init")
	fullPath := filepath.Join(dir, fileName)
	require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0o755))
	require.NoError(t, os.WriteFile(fullPath, []byte(content), 0o644))
	run("add", fileName)
	run("commit", "-m", "initial")
	return dir
}

func serveSiftWith(t *testing.T, storageDir string, mutate func(*config.Config), newModel func(context.Context, *config.Config, string) (model.LLM, error)) (every, *Server) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")
	store, err := workers.OpenStore(filepath.Join(t.TempDir(), "workers.json"))
	require.NoError(t, err)
	s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = dir
		cfg.Session.StorageDir = storageDir
		cfg.Images.Dir = t.TempDir()
		cfg.LLM.Provider = "anthropic"
		cfg.LLM.Anthropic.Model = "claude-opus-5"
		cfg.Sandbox.Shell = "off"
		cfg.SelfImprove.Enabled = true
		cfg.SelfImprove.CodingModel = "claude-haiku-4-5"
		cfg.SelfImprove.ExpandModel = "claude-sonnet-5"
		cfg.SelfImprove.JudgeModel = "claude-opus-5"
		if mutate != nil {
			mutate(cfg)
		}
		nm := newModel
		if nm == nil {
			nm = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
				_, name := runtime.ParseModelRef(ref, "")
				return runtime.NewMockLLM(name), nil
			}
		}
		return engine.Open(ctx, cfg, engine.Options{
			Model:    runtime.NewMockLLM("claude-opus-5"),
			Workers:  store,
			NewModel: nm,
		})
	}, WithScheduler(SchedulerConfig{Store: store, Runs: workers.OpenRunLog(filepath.Join(t.TempDir(), "worker-runs")), Rescan: time.Hour}))
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(func() { srv.Close(); s.Close() })
	hc := http.DefaultClient
	return every{
		sessions:   pb.NewSessionServiceClient(hc, srv.URL),
		workspaces: pb.NewWorkspaceServiceClient(hc, srv.URL),
		workers:    pb.NewWorkerServiceClient(hc, srv.URL),
		config:     pb.NewConfigServiceClient(hc, srv.URL),
		files:      pb.NewFileServiceClient(hc, srv.URL),
	}, s
}

func TestServerSelfImproveInvalidWorkspaceErrors(t *testing.T) {
	ctx := context.Background()
	c, _ := serveSiftWith(t, t.TempDir(), nil, nil)

	cases := []struct {
		name string
		call func() error
	}{
		{"RecommendSelfImprove", func() error {
			_, err := c.workspaces.RecommendSelfImprove(ctx, connect.NewRequest(&pb.RecommendSelfImproveRequest{Workspace: "relative/dir"}))
			return err
		}},
		{"StartSelfImprove", func() error {
			stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{Workspace: "relative/dir"}))
			return streamErr(stream, err)
		}},
		{"WatchSelfImproveRun", func() error {
			stream, err := c.workspaces.WatchSelfImproveRun(ctx, connect.NewRequest(&pb.WatchSelfImproveRunRequest{Workspace: "relative/dir", RunId: "r1"}))
			return streamErr(stream, err)
		}},
		{"StopSelfImprove", func() error {
			_, err := c.workspaces.StopSelfImprove(ctx, connect.NewRequest(&pb.StopSelfImproveRequest{Workspace: "relative/dir", RunId: "r1"}))
			return err
		}},
		{"ListSelfImproveRuns", func() error {
			_, err := c.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: "relative/dir"}))
			return err
		}},
		{"GetSelfImproveDiff", func() error {
			_, err := c.workspaces.GetSelfImproveDiff(ctx, connect.NewRequest(&pb.GetSelfImproveDiffRequest{Workspace: "relative/dir", RunId: "r1", NodeId: 1}))
			return err
		}},
		{"ApplySelfImproveNode", func() error {
			_, err := c.workspaces.ApplySelfImproveNode(ctx, connect.NewRequest(&pb.ApplySelfImproveNodeRequest{Workspace: "relative/dir", RunId: "r1", NodeId: 1}))
			return err
		}},
		{"DeleteSelfImproveRun", func() error {
			_, err := c.workspaces.DeleteSelfImproveRun(ctx, connect.NewRequest(&pb.DeleteSelfImproveRunRequest{Workspace: "relative/dir", RunId: "r1"}))
			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			require.Error(t, err)
			assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			assert.Equal(t, "INVALID_WORKSPACE", errorInfo(err).GetReason())
		})
	}
}

func TestServerSelfImproveValidationErrors(t *testing.T) {
	ctx := context.Background()
	c, _ := serveSiftWith(t, t.TempDir(), nil, nil)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	cases := []struct {
		name string
		call func() error
	}{
		{"StartSelfImprove code mode missing eval_cmd", func() error {
			stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
				Workspace: dir, Target: "bench", Mode: "code",
			}))
			return streamErr(stream, err)
		}},
		{"GetSelfImproveDiff missing run", func() error {
			_, err := c.workspaces.GetSelfImproveDiff(ctx, connect.NewRequest(&pb.GetSelfImproveDiffRequest{Workspace: dir, RunId: "missing", NodeId: 1}))
			return err
		}},
		{"ApplySelfImproveNode missing run", func() error {
			_, err := c.workspaces.ApplySelfImproveNode(ctx, connect.NewRequest(&pb.ApplySelfImproveNodeRequest{Workspace: dir, RunId: "missing", NodeId: 1}))
			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.call())
		})
	}

	t.Run("ListSelfImproveRuns unreadable checkpoint dir", func(t *testing.T) {
		badStorage := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(badStorage, "sift"), []byte("not-a-dir"), 0o600))
		cBad, _ := serveSiftWith(t, badStorage, nil, nil)
		_, err := cBad.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: dir, Limit: 5}))
		require.Error(t, err)
	})
}

func TestServerStartSelfImproveBusyAndUpkeepCancel(t *testing.T) {
	ctx := context.Background()

	t.Run("busy workspace returns failed precondition", func(t *testing.T) {
		c, s := serveSiftWith(t, t.TempDir(), nil, nil)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		s.upkeep.sift.Store(dir, true)
		defer s.upkeep.sift.Delete(dir)

		stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
			Workspace: dir,
			Target:    "habits",
		}))
		err = streamErr(stream, err)
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Equal(t, "FAILED_PRECONDITION", errorInfo(err).GetReason())
	})

	t.Run("upkeep cancel cancels active run context", func(t *testing.T) {
		dir := initSiftGitRepo(t, "app.txt", "baseline\n")
		llm := thinking{calls: make(chan struct{}, 4)}
		c, s := serveSiftWith(t, t.TempDir(), nil, func(_ context.Context, _ *config.Config, _ string) (model.LLM, error) {
			return llm, nil
		})

		done := make(chan error, 1)
		go func() {
			stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
				Workspace:  dir,
				Target:     "app-bench",
				Mode:       "code",
				AllowPaths: []string{"app.txt"},
				EasyCmd:    "test -f app.txt",
				EvalCmd:    `echo '{"score": 0.5}'`,
				Settings: &pb.SelfImproveSettings{
					MaxCostUsd:     5.0,
					MaxNodes:       2,
					MaxComparisons: 1,
					MaxWallTime:    "2m",
				},
			}))
			done <- streamErr(stream, err)
		}()

		select {
		case <-llm.calls:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for expand LLM call")
		}
		// Cancelling upkeep ctx must trigger the cancellation watcher goroutine in StartSelfImprove.
		s.upkeep.cancel()

		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Fatal("timed out waiting for StartSelfImprove to unwind after upkeep cancel")
		}
		_, stillBusy := s.upkeep.sift.Load(dir)
		assert.False(t, stillBusy)
	})
}

func newSiftE2EModelFactory() func(context.Context, *config.Config, string) (model.LLM, error) {
	editCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": "app.txt", "content": "improved\n", "overwrite": true},
		}}},
	}
	return func(_ context.Context, cfg *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = cfg.ModelName()
		}
		m := runtime.NewMockLLM(name, text(`{"winner": "A", "reason": "passes benchmark"}`))
		if name == "claude-sonnet-5" {
			m = runtime.NewMockLLM(name, editCall, text("Updated app.txt"))
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 25}
		return m, nil
	}
}

func collectSelfImproveStream(t *testing.T, stream *connect.ServerStreamForClient[pb.StartSelfImproveResponse]) (int, *pb.StartSelfImproveResponse) {
	t.Helper()
	var progressCount int
	var final *pb.StartSelfImproveResponse
	for stream.Receive() {
		msg := stream.Msg()
		if msg.Done {
			final = msg
			continue
		}
		progressCount++
	}
	require.NoError(t, stream.Err())
	return progressCount, final
}

func TestServerStartSelfImproveE2EAndDiffApply(t *testing.T) {
	ctx := context.Background()
	dir := initSiftGitRepo(t, "app.txt", "baseline\n")
	c, _ := serveSiftWith(t, t.TempDir(), nil, newSiftE2EModelFactory())

	stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
		Workspace:  dir,
		Target:     "app-bench",
		Mode:       "code",
		AllowPaths: []string{"app.txt"},
		EasyCmd:    "test -f app.txt",
		EvalCmd:    siftTestBenchEvalCmd,
		Settings: &pb.SelfImproveSettings{
			MaxCostUsd: 5.0, MaxNodes: 2, MaxComparisons: 1, MaxWallTime: "2m",
		},
	}))
	require.NoError(t, err)
	defer stream.Close()

	progressCount, final := collectSelfImproveStream(t, stream)
	require.NotNil(t, final)
	assert.Greater(t, progressCount, 0)
	require.NotNil(t, final.Run)
	assert.Equal(t, "completed", final.Run.Status)
	require.GreaterOrEqual(t, len(final.Run.Nodes), 2)
	assert.Equal(t, int32(1), final.Run.BestNodeId)

	listed, err := c.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: dir, Limit: 5}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Runs, 1)
	assert.Equal(t, final.Run.RunId, listed.Msg.Runs[0].RunId)

	diffRes, err := c.workspaces.GetSelfImproveDiff(ctx, connect.NewRequest(&pb.GetSelfImproveDiffRequest{
		Workspace: dir, RunId: final.Run.RunId, NodeId: final.Run.BestNodeId,
	}))
	require.NoError(t, err)
	assert.Equal(t, final.Run.RunId, diffRes.Msg.RunId)
	assert.Equal(t, int32(1), diffRes.Msg.NodeId)
	assert.Contains(t, diffRes.Msg.Diff, "improved")
	rawBefore, err := os.ReadFile(filepath.Join(dir, "app.txt"))
	require.NoError(t, err)
	assert.Equal(t, "baseline\n", string(rawBefore))

	applyRes, err := c.workspaces.ApplySelfImproveNode(ctx, connect.NewRequest(&pb.ApplySelfImproveNodeRequest{
		Workspace: dir, RunId: final.Run.RunId, NodeId: final.Run.BestNodeId,
	}))
	require.NoError(t, err)
	assert.Equal(t, final.Run.RunId, applyRes.Msg.RunId)
	assert.Equal(t, []string{"app.txt"}, applyRes.Msg.ChangedFiles)
	rawAfter, err := os.ReadFile(filepath.Join(dir, "app.txt"))
	require.NoError(t, err)
	assert.Equal(t, "improved\n", string(rawAfter))
}

func samplePopulatedSiftRun(created, updated time.Time) api.SelfImproveRun {
	return api.SelfImproveRun{
		RunID: "si-123", Workspace: "/ws", Target: "habits", Mode: "harness",
		Status: "completed", StopReason: "budget", AllowPaths: []string{".agents/AGENTS.md"},
		BestNodeID: 1, JudgeBestID: 1,
		Nodes: []api.SelfImproveNode{
			{ID: 0, ParentID: -1, Summary: "root", Accuracy: 0.5, RawAccuracies: []float64{0.5}, EvalDone: true, Visits: 2, BTRank: 2, AccRank: 2},
			{ID: 1, ParentID: 0, Branch: "blitz/si-1", Summary: "better rules", ChangedFiles: []string{".agents/AGENTS.md"}, BTScore: 1.4, Accuracy: 0.9, RawAccuracies: []float64{0.85, 0.95}, EvalDone: true, Visits: 3, BTRank: 1, AccRank: 1},
		},
		Cost: api.SelfImproveCost{
			MaxCostUSD: 5.0, TotalUSD: 0.75, ReservedUSD: 0.1,
			ExpandUSD: 0.3, JudgeUSD: 0.2, EvalUSD: 0.25,
			ExpandCalls: 1, JudgeCalls: 2, EvalCalls: 3,
		},
		CreatedAt: created, UpdatedAt: updated,
	}
}

func TestSiftRunMsgConversion(t *testing.T) {
	created := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	updated := created.Add(5 * time.Minute)
	populated := samplePopulatedSiftRun(created, updated)

	cases := []struct {
		name  string
		in    api.SelfImproveRun
		check func(t *testing.T, got *pb.SelfImproveRun)
	}{
		{
			name: "empty run",
			in:   api.SelfImproveRun{},
			check: func(t *testing.T, got *pb.SelfImproveRun) {
				assert.Nil(t, got.CreatedAt)
				assert.Nil(t, got.UpdatedAt)
			},
		},
		{
			name: "populated run with nodes and cost",
			in:   populated,
			check: func(t *testing.T, got *pb.SelfImproveRun) {
				assert.Equal(t, populated.Nodes[1].Branch, got.Nodes[1].Branch)
				assert.Equal(t, populated.Nodes[1].RawAccuracies, got.Nodes[1].RawAccuracies)
				assert.InDelta(t, populated.Cost.TotalUSD, got.Cost.TotalUsd, 1e-6)
				assert.Equal(t, created, got.CreatedAt.AsTime())
				assert.Equal(t, updated, got.UpdatedAt.AsTime())
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := siftRunMsg(tc.in)
			require.NotNil(t, got)
			assert.Equal(t, tc.in.RunID, got.RunId)
			assert.Equal(t, tc.in.Status, got.Status)
			assert.Len(t, got.Nodes, len(tc.in.Nodes))
			tc.check(t, got)
		})
	}
}

// primeSiftStateDue triggers an initial SelfImproveDue call to create the
// workspace's sift state JSON, then rewrites last_scheduled into the past so
// subsequent SelfImproveDue(time.Now()) calls return true.
func primeSiftStateDue(t *testing.T, storageDir string, w *workspace) {
	t.Helper()
	_ = w.SelfImproveDue(time.Now())
	matches, err := filepath.Glob(filepath.Join(storageDir, "sift", "*.json"))
	require.NoError(t, err)
	require.NotEmpty(t, matches, "expected sift state json under %s/sift", storageDir)
	past := map[string]any{"last_scheduled": time.Now().Add(-2 * time.Hour).UTC()}
	data, err := json.Marshal(past)
	require.NoError(t, err)
	for _, p := range matches {
		require.NoError(t, os.WriteFile(p, data, 0o600))
	}
}

func TestServerSIDue_Skips(t *testing.T) {
	ctx := context.Background()

	t.Run("nil workspace entry skipped", func(t *testing.T) {
		_, s := serveSiftWith(t, t.TempDir(), nil, nil)
		s.mu.Lock()
		s.workspaces["/nonexistent/nil-entry"] = nil
		s.mu.Unlock()
		s.siDue()
		s.mu.Lock()
		delete(s.workspaces, "/nonexistent/nil-entry")
		s.mu.Unlock()
	})

	t.Run("busy workspace skipped", func(t *testing.T) {
		_, s := serveSiftWith(t, t.TempDir(), nil, nil)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		_, err = s.workspace(ctx, dir)
		require.NoError(t, err)
		s.upkeep.sift.Store(dir, true)
		defer s.upkeep.sift.Delete(dir)

		s.siDue()
		_, stillBusy := s.upkeep.sift.Load(dir)
		assert.True(t, stillBusy)
	})

	t.Run("not due releases lock", func(t *testing.T) {
		_, s := serveSiftWith(t, t.TempDir(), func(cfg *config.Config) {
			cfg.SelfImprove.Enabled = false
		}, nil)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		_, err = s.workspace(ctx, dir)
		require.NoError(t, err)

		s.siDue()
		_, busy := s.upkeep.sift.Load(dir)
		assert.False(t, busy)
	})

	t.Run("server closed releases lock when goUpkeep refuses", func(t *testing.T) {
		storageDir := t.TempDir()
		_, s := serveSiftWith(t, storageDir, func(cfg *config.Config) {
			cfg.SelfImprove.Enabled = true
			cfg.SelfImprove.Schedule = "* * * * *"
		}, nil)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		w, err := s.workspace(ctx, dir)
		require.NoError(t, err)
		primeSiftStateDue(t, storageDir, w)
		require.True(t, w.SelfImproveDue(time.Now()))

		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			s.closed = false
			s.mu.Unlock()
		}()

		s.siDue()
		_, busy := s.upkeep.sift.Load(dir)
		assert.False(t, busy)
	})
}

func TestServerSIDue_Runs(t *testing.T) {
	ctx := context.Background()

	t.Run("due runs scheduled self-improve cleanly", func(t *testing.T) {
		storageDir := t.TempDir()
		_, s := serveSiftWith(t, storageDir, func(cfg *config.Config) {
			cfg.SelfImprove.Enabled = true
			cfg.SelfImprove.Schedule = "* * * * *"
			cfg.Audit.Enabled = false
		}, nil)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		w, err := s.workspace(ctx, dir)
		require.NoError(t, err)
		primeSiftStateDue(t, storageDir, w)
		require.True(t, w.SelfImproveDue(time.Now()))

		s.siDue()
		s.upkeep.wg.Wait()
		_, busy := s.upkeep.sift.Load(dir)
		assert.False(t, busy)
	})

	t.Run("due runs scheduled self-improve and logs non-cancel error", func(t *testing.T) {
		storageDir := t.TempDir()
		auditDir := t.TempDir()
		_, s := serveSiftWith(t, storageDir, func(cfg *config.Config) {
			cfg.SelfImprove.Enabled = true
			cfg.SelfImprove.Schedule = "* * * * *"
			cfg.SelfImprove.CodingModel = "unpriced-scheduled-test-model"
			cfg.SelfImprove.AllowUnpriced = false
			cfg.Audit.Enabled = true
			cfg.Audit.Dir = auditDir
		}, nil)
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		w, err := s.workspace(ctx, dir)
		require.NoError(t, err)
		sess, err := w.NewSession()
		require.NoError(t, err)
		require.NoError(t, w.Storage().AddMessage("user", "fix race"))
		primeSiftStateDue(t, storageDir, w)

		logger, err := audit.Open(auditDir, nil)
		require.NoError(t, err)
		logger.SetWorkspace(dir)
		logger.Log(audit.Entry{Session: sess.ID, Kind: audit.KindPrompt, Detail: "fix race"})
		logger.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing mutex"})
		logger.Log(audit.Entry{Session: sess.ID, Kind: audit.KindReview, Tool: "verify_diff", Agent: "coder", Decision: "issues", Detail: "missing mutex"})

		require.True(t, w.SelfImproveDue(time.Now()))
		s.siDue()
		s.upkeep.wg.Wait()
		_, busy := s.upkeep.sift.Load(dir)
		assert.False(t, busy)
	})
}

func TestServerDeleteSelfImproveRun(t *testing.T) {
	ctx := context.Background()

	t.Run("validation and missing run errors", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		c, _ := serveSiftWith(t, t.TempDir(), nil, nil)

		cases := []struct {
			name       string
			runID      string
			wantCode   connect.Code
			wantReason string
		}{
			{name: "empty run_id", runID: "", wantCode: connect.CodeInvalidArgument, wantReason: "INVALID_ARGUMENT"},
			{name: "whitespace run_id", runID: "   ", wantCode: connect.CodeInvalidArgument, wantReason: "INVALID_ARGUMENT"},
			{name: "traversal run_id", runID: "../secret", wantCode: connect.CodeInvalidArgument, wantReason: "INVALID_ARGUMENT"},
			{name: "missing run", runID: "si-not-found", wantCode: connect.CodeNotFound, wantReason: "RUN_NOT_FOUND"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := c.workspaces.DeleteSelfImproveRun(ctx, connect.NewRequest(&pb.DeleteSelfImproveRunRequest{
					Workspace: dir,
					RunId:     tc.runID,
				}))
				require.Error(t, err)
				assert.Equal(t, tc.wantCode, connect.CodeOf(err))
				assert.Equal(t, tc.wantReason, errorInfo(err).GetReason())
			})
		}
	})

	t.Run("finished run is deleted and removed from list", func(t *testing.T) {
		dir := initSiftGitRepo(t, "app.txt", "baseline\n")
		c, _ := serveSiftWith(t, t.TempDir(), nil, newSiftE2EModelFactory())

		stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
			Workspace:  dir,
			Target:     "app-bench",
			Mode:       "code",
			AllowPaths: []string{"app.txt"},
			EasyCmd:    "test -f app.txt",
			EvalCmd:    siftTestBenchEvalCmd,
			Settings: &pb.SelfImproveSettings{
				MaxCostUsd: 5.0, MaxNodes: 2, MaxComparisons: 1, MaxWallTime: "2m",
			},
		}))
		require.NoError(t, err)
		defer stream.Close()
		_, final := collectSelfImproveStream(t, stream)
		require.NotNil(t, final)
		runID := final.Run.RunId

		delRes, err := c.workspaces.DeleteSelfImproveRun(ctx, connect.NewRequest(&pb.DeleteSelfImproveRunRequest{
			Workspace: dir,
			RunId:     runID,
		}))
		require.NoError(t, err)
		assert.False(t, delRes.Msg.Stopped)

		listed, err := c.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: dir, Limit: 5}))
		require.NoError(t, err)
		assert.Empty(t, listed.Msg.Runs)

		// Second delete returns NOT_FOUND.
		_, err = c.workspaces.DeleteSelfImproveRun(ctx, connect.NewRequest(&pb.DeleteSelfImproveRunRequest{
			Workspace: dir,
			RunId:     runID,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
		assert.Equal(t, "RUN_NOT_FOUND", errorInfo(err).GetReason())
	})

	t.Run("active run requires force and force stops then deletes", func(t *testing.T) {
		dir := initSiftGitRepo(t, "app.txt", "baseline\n")
		llm := thinking{calls: make(chan struct{}, 8)}
		c, s := serveSiftWith(t, t.TempDir(), nil, func(_ context.Context, _ *config.Config, _ string) (model.LLM, error) {
			return llm, nil
		})

		runID := startBlockingSiftRun(t, c.workspaces, dir, true)
		waitSiftLLMCall(t, llm.calls, "active SIFT run for delete test")

		// Without force: FAILED_PRECONDITION and run stays active.
		_, err := c.workspaces.DeleteSelfImproveRun(ctx, connect.NewRequest(&pb.DeleteSelfImproveRunRequest{
			Workspace: dir,
			RunId:     runID,
			Force:     false,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Equal(t, "FAILED_PRECONDITION", errorInfo(err).GetReason())
		assert.NotNil(t, s.liveSift(dir, runID))

		// With force=true: stops active run, waits for it to finish, and deletes checkpoint.
		delRes, err := c.workspaces.DeleteSelfImproveRun(ctx, connect.NewRequest(&pb.DeleteSelfImproveRunRequest{
			Workspace: dir,
			RunId:     runID,
			Force:     true,
		}))
		require.NoError(t, err)
		assert.True(t, delRes.Msg.Stopped)
		assert.Nil(t, s.liveSift(dir, runID))
		_, stillBusy := s.upkeep.sift.Load(dir)
		assert.False(t, stillBusy)

		listed, err := c.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: dir, Limit: 5}))
		require.NoError(t, err)
		assert.Empty(t, listed.Msg.Runs)
	})
}
