// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func startBlockingSiftRun(t *testing.T, w pb.WorkspaceServiceClient, dir string, background bool) string {
	t.Helper()
	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	stream, err := w.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
		Workspace:  dir,
		Target:     "app-bench",
		Mode:       "code",
		AllowPaths: []string{"app.txt"},
		EasyCmd:    "test -f app.txt",
		EvalCmd:    `echo '{"score": 0.5}'`,
		Background: background,
		Settings: &pb.SelfImproveSettings{
			MaxCostUsd:     5.0,
			MaxNodes:       2,
			MaxComparisons: 1,
			MaxWallTime:    "2m",
		},
	}))
	require.NoError(t, err)
	defer stream.Close()
	require.True(t, stream.Receive(), "expected initial stream event: %v", stream.Err())
	msg := stream.Msg()
	require.NotNil(t, msg.Run)
	assert.NotEmpty(t, msg.Run.RunId)
	assert.True(t, msg.Run.Active)
	assert.Equal(t, background, msg.Run.Background)
	require.NotNil(t, msg.Event)
	assert.NotEmpty(t, msg.Event.Phase)
	return msg.Run.RunId
}

const siftTestJudgeJSON = `{"score": 0.9, "reason": "ok", "winner": "A"}`

type siftWatchOut struct {
	phases []string
	final  *pb.WatchSelfImproveRunResponse
	err    error
}

func waitSiftLLMCall(t *testing.T, calls <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-calls:
	case <-time.After(15 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func watchSiftRunAsync(ctx context.Context, w pb.WorkspaceServiceClient, dir, runID string) (<-chan struct{}, <-chan siftWatchOut) {
	watched := make(chan siftWatchOut, 1)
	attached := make(chan struct{})
	go func() {
		stream, werr := w.WatchSelfImproveRun(ctx, connect.NewRequest(&pb.WatchSelfImproveRunRequest{
			Workspace: dir,
			RunId:     runID,
		}))
		if werr != nil {
			close(attached)
			watched <- siftWatchOut{err: werr}
			return
		}
		defer stream.Close()
		var out siftWatchOut
		first := true
		for stream.Receive() {
			msg := stream.Msg()
			if msg.Event != nil {
				out.phases = append(out.phases, msg.Event.Phase)
			}
			if first {
				first = false
				close(attached)
			}
			if msg.Done {
				out.final = msg
			}
		}
		out.err = stream.Err()
		watched <- out
	}()
	return attached, watched
}

func assertWatchSiftTerminalAndUnknown(t *testing.T, ctx context.Context, w pb.WorkspaceServiceClient, dir, runID string) {
	t.Helper()
	// SIFTU-01: WatchSelfImproveRun on a completed run immediately returns done=true.
	doneStream, err := w.WatchSelfImproveRun(ctx, connect.NewRequest(&pb.WatchSelfImproveRunRequest{
		Workspace: dir,
		RunId:     runID,
	}))
	require.NoError(t, err)
	require.True(t, doneStream.Receive(), "expected terminal snapshot: %v", doneStream.Err())
	assert.True(t, doneStream.Msg().Done)
	assert.Equal(t, "stopped", doneStream.Msg().Run.Status)
	require.NotNil(t, doneStream.Msg().Event)
	assert.Equal(t, "stopped", doneStream.Msg().Event.Phase)
	assert.False(t, doneStream.Receive())
	require.NoError(t, doneStream.Err())
	doneStream.Close()

	// Unknown run returns NOT_FOUND (RUN_NOT_FOUND).
	unknownStream, err := w.WatchSelfImproveRun(ctx, connect.NewRequest(&pb.WatchSelfImproveRunRequest{
		Workspace: dir,
		RunId:     "si-does-not-exist",
	}))
	require.NoError(t, err)
	assert.False(t, unknownStream.Receive())
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(unknownStream.Err()))
	assert.Equal(t, "RUN_NOT_FOUND", errorInfo(unknownStream.Err()).GetReason())
	unknownStream.Close()
}

func assertSiftForegroundDisconnectAndStopAll(t *testing.T, ctx context.Context, w pb.WorkspaceServiceClient, dir string, calls <-chan struct{}) {
	t.Helper()
	// Without background=true, disconnecting the starter stops the run.
	fgRunID := startBlockingSiftRun(t, w, dir, false)
	require.Eventually(t, func() bool {
		res, lerr := w.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: dir, Limit: 5}))
		if lerr != nil {
			return false
		}
		for _, r := range res.Msg.Runs {
			if r.RunId == fgRunID && !r.Active && r.Status == "stopped" {
				return true
			}
		}
		return false
	}, 15*time.Second, 25*time.Millisecond)

	// SIFTU-03: Empty run_id in StopSelfImprove stops active runs in workspace.
	bg2 := startBlockingSiftRun(t, w, dir, true)
	waitSiftLLMCall(t, calls, "second background run")
	stopAll, err := w.StopSelfImprove(ctx, connect.NewRequest(&pb.StopSelfImproveRequest{
		Workspace: dir,
	}))
	require.NoError(t, err)
	assert.Equal(t, bg2, stopAll.Msg.Run.RunId)
	assert.Equal(t, "stopped", stopAll.Msg.Run.Status)
}

func assertSiftShutdownPersistsCheckpoint(t *testing.T, ctx context.Context, s *Server, w pb.WorkspaceServiceClient, dir, storageDir string, calls <-chan struct{}) {
	t.Helper()
	// SIFTU-03: Daemon shutdown cancels active background runs and persists
	// their stopped checkpoint before Close returns.
	bgShutdown := startBlockingSiftRun(t, w, dir, true)
	waitSiftLLMCall(t, calls, "shutdown background run")
	require.NoError(t, s.Close())
	assert.Empty(t, s.liveSifts(dir))
	_, stillBusy := s.upkeep.sift.Load(dir)
	assert.False(t, stillBusy)

	matches, err := filepath.Glob(filepath.Join(storageDir, "sift", "*", "runs", bgShutdown, "checkpoint.json"))
	require.NoError(t, err)
	require.Len(t, matches, 1, "shutdown must persist stopped checkpoint for %s", bgShutdown)
	cp, err := sift.LoadCheckpoint(filepath.Dir(filepath.Dir(matches[0])), bgShutdown)
	require.NoError(t, err)
	assert.Equal(t, sift.StatusStopped, cp.Status)
	require.NotNil(t, cp.Progress)
	assert.Equal(t, sift.ProgressStopped, cp.Progress.Phase)

	// Starting after daemon shutdown returns SHUTTING_DOWN.
	afterStream, err := w.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
		Workspace:  dir,
		Target:     "app-bench",
		Mode:       "code",
		AllowPaths: []string{"app.txt"},
		EvalCmd:    `echo '{"score": 0.5}'`,
		Background: true,
	}))
	afterErr := streamErr(afterStream, err)
	require.Error(t, afterErr)
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(afterErr))
	assert.Equal(t, "SHUTTING_DOWN", errorInfo(afterErr).GetReason())
}

// TestSiftBackgroundLifecycleWatchAndStop proves SIFTU-01 (background run
// outlives starter disconnect, WatchSelfImproveRun re-attaches, and
// ListSelfImproveRuns merges active runs), SIFTU-02 (structured progress
// events), and SIFTU-03 (idempotent StopSelfImprove & clean shutdown checkpoint
// persistence).
func TestSiftBackgroundLifecycleWatchAndStop(t *testing.T) {
	ctx := context.Background()
	dir := initSiftGitRepo(t, "app.txt", "baseline\n")
	storageDir := t.TempDir()
	llm := thinking{calls: make(chan struct{}, 16)}
	c, s := serveSiftWith(t, storageDir, nil, func(_ context.Context, _ *config.Config, _ string) (model.LLM, error) {
		return llm, nil
	})

	// SIFTU-01: Start in background and immediately disconnect starter stream.
	runID := startBlockingSiftRun(t, c.workspaces, dir, true)
	waitSiftLLMCall(t, llm.calls, "background SIFT expansion LLM call")

	// ListSelfImproveRuns merges the active liveSift run ahead of persisted
	// checkpoints without duplicating run_id (SIFTU-01, SIFTU-02).
	listed, err := c.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{
		Workspace: dir,
		Limit:     10,
	}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Runs, 1)
	assert.Equal(t, runID, listed.Msg.Runs[0].RunId)
	assert.True(t, listed.Msg.Runs[0].Active)
	assert.True(t, listed.Msg.Runs[0].Background)
	require.NotNil(t, listed.Msg.Runs[0].Progress)
	assert.NotEmpty(t, listed.Msg.Runs[0].Progress.Phase)

	// SIFTU-01 + SIFTU-02: WatchSelfImproveRun attaches from another client.
	attached, watched := watchSiftRunAsync(ctx, c.workspaces, dir, runID)
	<-attached

	// SIFTU-03: StopSelfImprove cancels the active background run cleanly.
	stop1, err := c.workspaces.StopSelfImprove(ctx, connect.NewRequest(&pb.StopSelfImproveRequest{
		Workspace: dir,
		RunId:     runID,
	}))
	require.NoError(t, err)
	require.NotNil(t, stop1.Msg.Run)
	assert.Equal(t, runID, stop1.Msg.Run.RunId)
	assert.Equal(t, "stopped", stop1.Msg.Run.Status)
	assert.False(t, stop1.Msg.Run.Active)

	wOut := <-watched
	require.NoError(t, wOut.err)
	require.NotNil(t, wOut.final)
	assert.True(t, wOut.final.Done)
	assert.Equal(t, "stopped", wOut.final.Run.Status)
	assert.False(t, wOut.final.Run.Active)
	require.NotNil(t, wOut.final.Event)
	assert.Equal(t, "stopped", wOut.final.Event.Phase)
	assert.NotEmpty(t, wOut.phases)

	// SIFTU-03: Repeated StopSelfImprove is idempotent.
	stop2, err := c.workspaces.StopSelfImprove(ctx, connect.NewRequest(&pb.StopSelfImproveRequest{
		Workspace: dir,
		RunId:     runID,
	}))
	require.NoError(t, err)
	assert.Equal(t, runID, stop2.Msg.Run.RunId)
	assert.Equal(t, "stopped", stop2.Msg.Run.Status)

	assertWatchSiftTerminalAndUnknown(t, ctx, c.workspaces, dir, runID)
	assertSiftForegroundDisconnectAndStopAll(t, ctx, c.workspaces, dir, llm.calls)
	assertSiftShutdownPersistsCheckpoint(t, ctx, s, c.workspaces, dir, storageDir, llm.calls)
}

func newSiftHabitsModelFactory() func(context.Context, *config.Config, string) (model.LLM, error) {
	var expandCalls atomic.Int32
	editCall := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
			Name: "create_file",
			Args: map[string]any{"path": ".agents/AGENTS.md", "content": "# Improved\n", "overwrite": true},
		}}},
	}
	synthJSON := `{"cases": [{"id": "H-01", "name": "c1", "prompt": "p1", "output": "ok", "threshold": 0.5}]}`
	return func(_ context.Context, cfg *config.Config, ref string) (model.LLM, error) {
		name := ref
		if name == "" {
			name = cfg.ModelName()
		}
		var m *runtime.MockLLM
		switch name {
		case "claude-sonnet-5":
			m = runtime.NewMockLLM(name, editCall, text("Updated AGENTS.md"))
			if expandCalls.Add(1) == 1 {
				m = runtime.NewMockLLM(name, text(synthJSON))
			}
		case "claude-haiku-4-5":
			m = runtime.NewMockLLM(name, text("ok"), text("ok"), text("ok"), text("ok"))
		default:
			m = runtime.NewMockLLM(name, text(siftTestJudgeJSON), text(siftTestJudgeJSON))
		}
		m.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 50, CandidatesTokenCount: 20}
		return m, nil
	}
}

func collectSiftPhases(t *testing.T, stream *connect.ServerStreamForClient[pb.StartSelfImproveResponse]) ([]string, *pb.StartSelfImproveResponse) {
	t.Helper()
	var phases []string
	var final *pb.StartSelfImproveResponse
	for stream.Receive() {
		msg := stream.Msg()
		if msg.Event != nil {
			phases = append(phases, msg.Event.Phase)
			assert.GreaterOrEqual(t, msg.Event.ElapsedSeconds, 0.0)
		}
		if msg.Done {
			final = msg
		}
	}
	require.NoError(t, stream.Err())
	return phases, final
}

// TestSiftStructuredProgressPhases proves SIFTU-02 structured phase emission
// across code-mode execution, habit case synthesis, and budget cap completion.
func TestSiftStructuredProgressPhases(t *testing.T) {
	ctx := context.Background()

	t.Run("code mode emits evaluating expanding easy_gate judging checkpointed completed", func(t *testing.T) {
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

		phases, final := collectSiftPhases(t, stream)
		require.NotNil(t, final)
		require.NotNil(t, final.Event)
		for _, want := range []string{"evaluating", "checkpointed", "expanding", "easy_gate", "judging", "completed"} {
			assert.True(t, slices.Contains(phases, want), "expected phase %q in %v", want, phases)
		}
		assert.Equal(t, "completed", final.Event.Phase)
		assert.Equal(t, int32(0), final.Event.ActiveNodes)
		assert.NotEmpty(t, final.Event.LatestNodeSummary)
	})

	t.Run("habits mode emits synthesizing phase", func(t *testing.T) {
		dir := initSiftGitRepo(t, ".agents/AGENTS.md", "# Base\n")
		c, _ := serveSiftWith(t, t.TempDir(), nil, newSiftHabitsModelFactory())

		stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
			Workspace: dir,
			Target:    "habits",
			Mode:      "harness",
			Settings: &pb.SelfImproveSettings{
				MaxCostUsd: 5.0, MaxNodes: 2, MaxComparisons: 1, ConsistencyTrials: 1, MaxWallTime: "2m",
			},
		}))
		require.NoError(t, err)
		defer stream.Close()

		phases, _ := collectSiftPhases(t, stream)
		require.NotEmpty(t, phases)
		assert.Equal(t, "synthesizing", phases[0])
		assert.Equal(t, "completed", phases[len(phases)-1])
	})

	t.Run("budget cap emits budget_reached terminal phase", func(t *testing.T) {
		dir := initSiftGitRepo(t, "app.txt", "baseline\n")
		c, _ := serveSiftWith(t, t.TempDir(), nil, newSiftE2EModelFactory())

		stream, err := c.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
			Workspace:  dir,
			Target:     "app-bench",
			Mode:       "code",
			AllowPaths: []string{"app.txt"},
			EvalCmd:    `echo '{"score": 0.5}'`,
			Settings: &pb.SelfImproveSettings{
				MaxCostUsd: 0.001, MaxNodes: 3, MaxComparisons: 1, MaxWallTime: "2m",
			},
		}))
		require.NoError(t, err)
		defer stream.Close()

		_, final := collectSiftPhases(t, stream)
		require.NotNil(t, final)
		require.NotNil(t, final.Event)
		assert.Equal(t, "budget_reached", final.Event.Phase)
	})
}

func assertLiveSiftFollowEdges(t *testing.T) {
	t.Helper()
	assert.Nil(t, cloneSiftEvent(nil))

	// finish fills empty RunID/Workspace/Status and follow replays ended run.
	l := &liveSift{workspace: "/ws-a", background: true, runID: "si-a", done: make(chan struct{}), notify: map[chan struct{}]struct{}{}}
	l.record(api.SelfImproveRun{RunID: "si-a", Status: "running", Progress: &api.SelfImproveEvent{Phase: "expanding"}})
	l.finish(api.SelfImproveRun{}, nil)
	var gotDone bool
	err := l.follow(context.Background(), false, func(r api.SelfImproveRun, ev *api.SelfImproveEvent, done bool) error {
		gotDone = done
		assert.Equal(t, "si-a", r.RunID)
		assert.Equal(t, "/ws-a", r.Workspace)
		assert.Equal(t, "stopped", r.Status)
		require.NotNil(t, ev)
		assert.Equal(t, "stopped", ev.Phase)
		return nil
	})
	require.NoError(t, err)
	assert.True(t, gotDone)

	// follow propagates non-cancel error and send errors.
	lErr := &liveSift{workspace: "/ws-a", done: make(chan struct{}), notify: map[chan struct{}]struct{}{}}
	lErr.record(api.SelfImproveRun{RunID: "si-err", Status: "running"})
	lErr.finish(api.SelfImproveRun{}, errors.New("boom"))
	assert.Error(t, lErr.follow(context.Background(), false, func(api.SelfImproveRun, *api.SelfImproveEvent, bool) error { return nil }))

	sendBoom := errors.New("send failed")
	lSend := &liveSift{workspace: "/ws-a", done: make(chan struct{}), notify: map[chan struct{}]struct{}{}}
	lSend.record(api.SelfImproveRun{RunID: "si-send", Status: "running"})
	assert.ErrorIs(t, lSend.follow(context.Background(), false, func(api.SelfImproveRun, *api.SelfImproveEvent, bool) error { return sendBoom }), sendBoom)
	assert.ErrorIs(t, lSend.follow(context.Background(), true, func(api.SelfImproveRun, *api.SelfImproveEvent, bool) error { return sendBoom }), sendBoom)
}

func assertLiveSiftRegistryEdges(t *testing.T) {
	t.Helper()
	_, s := serveSiftWith(t, t.TempDir(), nil, nil)
	canceled := false
	lOther := &liveSift{
		workspace: "/ws-other",
		runID:     "si-other",
		run:       api.SelfImproveRun{RunID: "si-other", Status: "running", Active: true},
		cancel:    func() { canceled = true },
		done:      make(chan struct{}),
		notify:    map[chan struct{}]struct{}{},
	}
	s.sifts.mu.Lock()
	s.sifts.list = append(s.sifts.list, lOther)
	s.sifts.mu.Unlock()
	defer func() {
		s.sifts.mu.Lock()
		s.sifts.list = nil
		s.sifts.mu.Unlock()
	}()

	assert.Nil(t, s.liveSift("/ws-other", ""))
	assert.Nil(t, s.liveSift("/ws-a", "si-other"))
	assert.Empty(t, s.liveSifts("/ws-a"))
	_, stopped, err := s.stopSift(context.Background(), "/ws-a", "si-other")
	require.NoError(t, err)
	assert.False(t, stopped)

	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	_, stopped, err = s.stopSift(cctx, "/ws-other", "si-other")
	assert.True(t, stopped)
	assert.True(t, canceled)
	assert.Equal(t, connect.CodeCanceled, connect.CodeOf(err))

	// startSift directly on closed server releases upkeep.sift lock.
	dir := t.TempDir()
	w, err := s.workspace(context.Background(), dir)
	require.NoError(t, err)
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	_, err = s.startSift(context.Background(), w, api.SelfImproveStartRequest{Target: "habits", Background: true})
	assert.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	_, busy := s.upkeep.sift.Load(w.Dir())
	assert.False(t, busy)
}

func TestWithLiveSiftsAndHelpers(t *testing.T) {
	run := func(id, status string, active bool) api.SelfImproveRun {
		return api.SelfImproveRun{RunID: id, Status: status, Active: active}
	}
	for _, tc := range []struct {
		name           string
		live, recorded []api.SelfImproveRun
		want           []api.SelfImproveRun
	}{
		{
			name:     "no active runs returns recorded",
			recorded: []api.SelfImproveRun{run("si-1", "completed", false)},
			want:     []api.SelfImproveRun{run("si-1", "completed", false)},
		},
		{
			name:     "active run prepended ahead of recorded",
			live:     []api.SelfImproveRun{run("si-2", "running", true)},
			recorded: []api.SelfImproveRun{run("si-1", "completed", false)},
			want:     []api.SelfImproveRun{run("si-2", "running", true), run("si-1", "completed", false)},
		},
		{
			name:     "active run already checkpointed deduplicated by RunID",
			live:     []api.SelfImproveRun{run("si-2", "running", true)},
			recorded: []api.SelfImproveRun{run("si-2", "running", false), run("si-1", "completed", false)},
			want:     []api.SelfImproveRun{run("si-2", "running", true), run("si-1", "completed", false)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, withLiveSifts(tc.live, tc.recorded))
		})
	}

	now := time.Now().UTC()
	for _, tc := range []struct {
		name      string
		in        api.SelfImproveRun
		wantPhase string
	}{
		{
			name:      "explicit progress preserved",
			in:        api.SelfImproveRun{Progress: &api.SelfImproveEvent{Phase: "judging", ActiveNodes: 2}},
			wantPhase: "judging",
		},
		{
			name:      "stopped status maps to stopped phase",
			in:        api.SelfImproveRun{Status: "stopped", CreatedAt: now.Add(-2 * time.Second), UpdatedAt: now, Nodes: []api.SelfImproveNode{{Summary: "n1"}}},
			wantPhase: "stopped",
		},
		{
			name:      "budget stop reason maps to budget_reached phase",
			in:        api.SelfImproveRun{Status: "completed", StopReason: "budget exceeded"},
			wantPhase: "budget_reached",
		},
		{
			name:      "completed default maps to completed phase",
			in:        api.SelfImproveRun{Status: "completed"},
			wantPhase: "completed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := defaultTerminalSiftEvent(tc.in)
			require.NotNil(t, got)
			assert.Equal(t, tc.wantPhase, got.Phase)
		})
	}

	t.Run("liveSift finish follow and registry edge cases", func(t *testing.T) {
		assertLiveSiftFollowEdges(t)
		assertLiveSiftRegistryEdges(t)
	})
}
