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
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// registered reports whether the scheduler has dir's worker name in cron,
// and at which hash.
func registered(sc *scheduler, dir, name string) (string, bool) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	e, ok := sc.entries[key(dir, name)]
	return e.hash, ok && e.id != 0 // 0: kept unscheduled, its schedule bad
}

// A worker is registered once per version: the same one again changes
// nothing, a new hash replaces it, a schedule that doesn't parse removes
// it (said once, not at every rescan); a rescan keeps the jobs of a
// workspace that can't be read now, skips workers not enabled, and
// forgets the rest.
func TestSchedulerRegistration(t *testing.T) {
	c, s := serveScheduler(t, time.Hour, false)
	sc := s.sched
	ctx := context.Background()
	dir, _ := filepath.EvalSymlinks(t.TempDir())

	info := api.WorkerInfo{Name: "a", Hash: "h1", Cron: "0 6 * * *", State: api.StateEnabled}
	sc.register(dir, info)
	sc.mu.Lock()
	first := sc.entries[key(dir, "a")].id
	sc.mu.Unlock()
	sc.register(dir, info)
	sc.mu.Lock()
	assert.Equal(t, first, sc.entries[key(dir, "a")].id, "registered again unchanged")
	sc.mu.Unlock()
	info.Hash = "h2"
	sc.register(dir, info)
	hash, ok := registered(sc, dir, "a")
	require.True(t, ok)
	assert.Equal(t, "h2", hash, "the new version replaces the old")
	info.Cron = "whenever"
	sc.register(dir, info)
	_, ok = registered(sc, dir, "a")
	assert.False(t, ok, "a schedule that doesn't parse is dropped")
	sc.mu.Lock()
	assert.Equal(t, "whenever", sc.entries[key(dir, "a")].cron, "kept, so it's said once")
	sc.mu.Unlock()

	// One enabled worker, one new one, and a workspace that's gone.
	addWorker(t, dir, "on", "---\nschedule: Daily at 6 AM\n---\nGo.\n")
	addWorker(t, dir, "new", "---\nschedule: Daily at 6 AM\n---\nGo.\n")
	addWorker(t, dir, "theirs", "---\nschedule: Daily at 6 AM\nruns_on: service\n---\nGo.\n")
	list, err := c.ListWorkers(ctx, connect.NewRequest(&pb.ListWorkersRequest{Workspace: dir}))
	require.NoError(t, err)
	for _, wk := range list.Msg.Workers {
		if wk.Name == "theirs" {
			assert.Equal(t, "service", wk.RunsOn)
		}
		if wk.Name == "on" || wk.Name == "theirs" {
			_, err = c.EnableWorker(ctx, connect.NewRequest(&pb.EnableWorkerRequest{Workspace: dir, Name: wk.Name, Hash: wk.Hash}))
			require.NoError(t, err)
		}
	}
	require.NoError(t, sc.cfg.Store.Enable(filepath.Join(dir, "gone"), &workers.Worker{Name: "x", Hash: "h"}, "h"))
	sc.register(dir, api.WorkerInfo{Name: "stale", Hash: "h", Cron: "0 6 * * *"})
	// A workspace that doesn't open now (a file where its folder was).
	unread := filepath.Join(t.TempDir(), "unread")
	require.NoError(t, os.WriteFile(unread, nil, 0o600))
	require.NoError(t, sc.cfg.Store.Enable(unread, &workers.Worker{Name: "kept", Hash: "h"}, "h"))
	sc.register(unread, api.WorkerInfo{Name: "kept", Hash: "h", Cron: "0 6 * * *"})
	sc.rescan(ctx)
	_, ok = registered(sc, unread, "kept")
	assert.True(t, ok, "kept while its workspace can't be read")
	_, ok = registered(sc, dir, "on")
	assert.True(t, ok, "the enabled worker")
	_, ok = registered(sc, dir, "new")
	assert.False(t, ok, "a worker never enabled")
	_, ok = registered(sc, dir, "theirs")
	assert.False(t, ok, "the organization's service runs it")
	_, ok = registered(sc, dir, "stale")
	assert.False(t, ok, "a worker no longer enabled")
}

// A worker that asks to catch up runs once when its last run was before
// its latest scheduled time.
func TestSchedulerCatchesUp(t *testing.T) {
	_, s := serveScheduler(t, time.Hour, false)
	sc := s.sched
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	addWorker(t, dir, "late", "---\nschedule: Daily at 6 AM\ncatch_up: once\n---\nGo.\n")
	w, err := s.workspace(context.Background(), dir)
	require.NoError(t, err)
	list, err := w.ListWorkers()
	require.NoError(t, err)
	require.Len(t, list, 1)
	_, err = w.EnableWorker("late", list[0].Hash)
	require.NoError(t, err)
	require.NoError(t, sc.cfg.Runs.Append(api.Run{ID: "old", Workspace: dir, Worker: "late", Status: api.RunSucceeded, Started: time.Now().Add(-72 * time.Hour)}))
	info, err := w.ListWorkers()
	require.NoError(t, err)
	require.Equal(t, "once", info[0].CatchUp)

	sc.register(dir, info[0])
	require.Eventually(t, func() bool {
		runs, err := w.WorkerRuns("late", 5)
		return err == nil && len(runs) == 2
	}, 10*time.Second, 20*time.Millisecond, "no catch-up run")
}

// Starting a run fails for a workspace that can't open, with every slot
// busy, once stopped, and for a worker that can't start; StartScheduler
// does nothing without a scheduler, or once stopped.
func TestSchedulerStartFailures(t *testing.T) {
	_, s := serveWorkers(t, time.Hour)
	sc := s.sched
	ctx := context.Background()
	dir, _ := filepath.EvalSymlinks(t.TempDir())

	_, err := sc.start(ctx, "relative/dir", "x", true)
	assert.Equal(t, "INVALID_WORKSPACE", errorInfo(err).GetReason())
	_, err = sc.start(ctx, dir, "nope", false)
	assert.ErrorIs(t, err, api.ErrUnknownWorker, "a worker that never started")

	sc.slots <- struct{}{}
	sc.slots <- struct{}{} // both slots busy
	_, err = sc.start(ctx, dir, "nope", true)
	assert.Equal(t, "TOO_MANY_RUNS", errorInfo(err).GetReason())
	<-sc.slots
	<-sc.slots

	New(nil).StartScheduler(ctx) // no scheduler: nothing to start
	sc.stop()
	s.StartScheduler(ctx) // stopped: nothing starts
	_, err = sc.start(ctx, dir, "nope", true)
	assert.ErrorIs(t, err, errStopped)
	assert.Empty(t, sc.slots, "the slot taken was given back")
}

// A run that hits its limit is recorded as limited, with the reason.
func TestLimitedWorkerRun(t *testing.T) {
	loop := call("list_files", map[string]any{})
	c, _ := serveWorkers(t, time.Hour, loop, loop, loop, loop)
	ctx := context.Background()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	addWorker(t, dir, "busy", "---\nschedule: Daily at 6 AM\nlimits: {max_turns: 1}\n---\nList the files, forever.\n")
	list, err := c.ListWorkers(ctx, connect.NewRequest(&pb.ListWorkersRequest{Workspace: dir}))
	require.NoError(t, err)
	_, err = c.EnableWorker(ctx, connect.NewRequest(&pb.EnableWorkerRequest{Workspace: dir, Name: "busy", Hash: list.Msg.Workers[0].Hash}))
	require.NoError(t, err)
	started, err := c.RunWorker(ctx, connect.NewRequest(&pb.RunWorkerRequest{Workspace: dir, Name: "busy"}))
	require.NoError(t, err)
	var run *pb.WorkerRun
	require.Eventually(t, func() bool {
		got, err := c.GetWorkerRun(ctx, connect.NewRequest(&pb.GetWorkerRunRequest{RunId: started.Msg.Run.Id}))
		if err == nil {
			run = got.Msg.Run
		}
		return err == nil && run.Status != pb.RunStatus_RUN_STATUS_RUNNING
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, pb.RunStatus_RUN_STATUS_LIMITED, run.Status, "run %v", run)
	assert.Equal(t, "RUN_LIMITED", run.Error.GetReason())
}

// A run that has ended isn't listed as running, though it's still in live
// while its watchers hear so (the run log already has its record).
func TestLiveRunsLeavesOutEndedRuns(t *testing.T) {
	sc := &scheduler{live: map[string]*liveRun{
		"a": {run: api.Run{ID: "a", Workspace: "/w", Worker: "slow", Status: api.RunRunning}},
		"b": {run: api.Run{ID: "b", Workspace: "/w", Worker: "slow", Status: api.RunStopped}},
	}}
	runs := sc.liveRuns("", "")
	require.Len(t, runs, 1)
	assert.Equal(t, "a", runs[0].ID)
	assert.Empty(t, sc.liveRuns("/w", "other"))
}

func TestWithVersionAndSchedulerDefaults(t *testing.T) {
	cases := []struct {
		name              string
		version           string
		wantVersion       string
		cfg               SchedulerConfig
		wantMaxConcurrent int
		wantRescan        time.Duration
	}{
		{
			name:              "empty version keeps dev and zero scheduler config gets defaults",
			version:           "",
			wantVersion:       "dev",
			cfg:               SchedulerConfig{},
			wantMaxConcurrent: 1,
			wantRescan:        time.Minute,
		},
		{
			name:              "explicit version and positive scheduler config preserved",
			version:           "2.3.4",
			wantVersion:       "2.3.4",
			cfg:               SchedulerConfig{MaxConcurrent: 3, Rescan: 5 * time.Second},
			wantMaxConcurrent: 3,
			wantRescan:        5 * time.Second,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := New(nil, WithVersion(tc.version), WithScheduler(tc.cfg))
			t.Cleanup(func() { _ = s.Close() })
			assert.Equal(t, tc.wantVersion, s.version)
			require.NotNil(t, s.sched)
			assert.Equal(t, tc.wantMaxConcurrent, cap(s.sched.slots))
			assert.Equal(t, tc.wantRescan, s.sched.cfg.Rescan)
		})
	}
}

func TestSchedulerTickerRescanAndListWorkersError(t *testing.T) {
	t.Run("rescan ticker picks up newly enabled worker", func(t *testing.T) {
		c, s := serveScheduler(t, 15*time.Millisecond, true)
		ctx := context.Background()
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		// Add and enable worker after StartScheduler's initial pass so registration
		// happens on a subsequent ticker tick (case <-t.C:).
		addWorker(t, dir, "ticked", "---\nschedule: Daily at 6 AM\n---\nGo.\n")
		list, err := c.ListWorkers(ctx, connect.NewRequest(&pb.ListWorkersRequest{Workspace: dir}))
		require.NoError(t, err)
		require.Len(t, list.Msg.Workers, 1)
		_, err = c.EnableWorker(ctx, connect.NewRequest(&pb.EnableWorkerRequest{
			Workspace: dir,
			Name:      "ticked",
			Hash:      list.Msg.Workers[0].Hash,
		}))
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			_, ok := registered(s.sched, dir, "ticked")
			return ok
		}, 5*time.Second, 15*time.Millisecond, "expected ticker rescan to register worker")
	})

	t.Run("rescan keeps entries when ListWorkers fails", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		t.Setenv("MODENV_PREFIX", "")
		store, err := workers.OpenStore(filepath.Join(t.TempDir(), "workers.json"))
		require.NoError(t, err)
		s := New(func(ctx context.Context, dir string) (*engine.Workspace, error) {
			cfg := config.DefaultConfig()
			cfg.Tools.WorkspaceDir = dir
			cfg.Session.StorageDir = t.TempDir()
			cfg.Workers.Enabled = false // forces ListWorkers to return api.ErrWorkersDisabled
			return engine.Open(ctx, cfg, engine.Options{Model: runtime.NewMockLLM("m"), Workers: store})
		}, WithScheduler(SchedulerConfig{
			Store:         store,
			Runs:          workers.OpenRunLog(filepath.Join(t.TempDir(), "runs")),
			MaxConcurrent: 1,
			Rescan:        time.Hour,
		}))
		t.Cleanup(func() { _ = s.Close() })

		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, store.Enable(dir, &workers.Worker{Name: "kept", Hash: "h1"}, "h1"))
		s.sched.register(dir, api.WorkerInfo{Name: "kept", Hash: "h1", Cron: "0 6 * * *", State: api.StateEnabled})

		s.sched.rescan(context.Background())
		hash, ok := registered(s.sched, dir, "kept")
		assert.True(t, ok, "entry should remain registered when ListWorkers fails")
		assert.Equal(t, "h1", hash)
	})
}

func TestSchedulerCronCallbackAndStopRun(t *testing.T) {
	ctx := context.Background()

	t.Run("cron callback logs error when worker fails to start", func(t *testing.T) {
		_, s := serveScheduler(t, time.Hour, false)
		sc := s.sched
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		sc.register(dir, api.WorkerInfo{Name: "missing", Hash: "h1", Cron: "0 6 * * *", State: api.StateEnabled})
		sc.mu.Lock()
		id := sc.entries[key(dir, "missing")].id
		sc.mu.Unlock()
		require.NotZero(t, id)

		// Running the scheduled cron job directly invokes sc.start, which returns
		// api.ErrUnknownWorker and exercises the warning log branch.
		sc.cron.Entry(id).Job.Run()
	})

	t.Run("stopRun handles unknown and live runs", func(t *testing.T) {
		llm := thinking{calls: make(chan struct{}, 2)}
		c, s := serveSchedulerWith(t, time.Hour, false, llm)
		sc := s.sched
		dir, err := filepath.EvalSymlinks(t.TempDir())
		require.NoError(t, err)

		_, ok := sc.stopRun("no-such-run")
		assert.False(t, ok)

		addWorker(t, dir, "slow", "---\nschedule: Daily at 6 AM\n---\nTake your time.\n")
		list, err := c.ListWorkers(ctx, connect.NewRequest(&pb.ListWorkersRequest{Workspace: dir}))
		require.NoError(t, err)
		require.Len(t, list.Msg.Workers, 1)
		_, err = c.EnableWorker(ctx, connect.NewRequest(&pb.EnableWorkerRequest{
			Workspace: dir,
			Name:      "slow",
			Hash:      list.Msg.Workers[0].Hash,
		}))
		require.NoError(t, err)

		sc.register(dir, api.WorkerInfo{Name: "slow", Hash: list.Msg.Workers[0].Hash, Cron: "0 6 * * *", State: api.StateEnabled})
		sc.mu.Lock()
		id := sc.entries[key(dir, "slow")].id
		sc.mu.Unlock()
		require.NotZero(t, id)

		// Trigger via cron callback so a real live run starts.
		sc.cron.Entry(id).Job.Run()
		select {
		case <-llm.calls:
		case <-time.After(10 * time.Second):
			t.Fatal("timed out waiting for scheduled worker run to reach LLM")
		}

		live := sc.liveRuns(dir, "slow")
		require.Len(t, live, 1)
		stopped, ok := sc.stopRun(live[0].ID)
		require.True(t, ok)
		assert.Equal(t, live[0].ID, stopped.ID)

		require.Eventually(t, func() bool {
			return len(sc.liveRuns(dir, "slow")) == 0
		}, 10*time.Second, 20*time.Millisecond, "stopped run did not leave live map")
	})
}

func TestLiveRunEventRingBuffer(t *testing.T) {
	lr := &liveRun{keep: 2, changed: make(chan struct{})}
	ev := func(s string) *pb.TurnEvent {
		return &pb.TurnEvent{Kind: &pb.TurnEvent_Text{Text: &pb.Text{Text: s}}}
	}

	for _, s := range []string{"e1", "e2", "e3", "e4"} {
		prev := lr.changed
		lr.add(ev(s), false)
		select {
		case <-prev:
		default:
			t.Fatalf("expected changed channel to close on add(%q)", s)
		}
	}
	assert.Len(t, lr.events, 2)
	assert.Equal(t, 2, lr.dropped)
	assert.Equal(t, "e3", lr.events[0].GetText().GetText())
	assert.Equal(t, "e4", lr.events[1].GetText().GetText())
	assert.False(t, lr.done)

	lr.add(nil, true)
	assert.True(t, lr.done)
	assert.Len(t, lr.events, 2)
}

func TestSchedulerAcquireScheduledWaitingAndStop(t *testing.T) {
	_, s := serveScheduler(t, time.Hour, false)
	sc := s.sched
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)

	// Occupy all run slots so a scheduled acquire blocks waiting for a slot.
	for i := 0; i < cap(sc.slots); i++ {
		sc.slots <- struct{}{}
	}
	defer func() {
		for len(sc.slots) > 0 {
			<-sc.slots
		}
	}()

	waitErr := make(chan error, 1)
	go func() {
		waitErr <- sc.acquire(dir, "slow", false)
	}()

	require.Eventually(t, func() bool {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		return sc.waiting[key(dir, "slow")]
	}, 5*time.Second, 5*time.Millisecond, "scheduled run did not register in waiting map")

	// A second scheduled acquire for the same workspace/worker returns ErrRunInProgress immediately.
	err = sc.acquire(dir, "slow", false)
	assert.ErrorIs(t, err, api.ErrRunInProgress)

	// Stopping the scheduler wakes the waiting acquire with errStopped.
	sc.stop()
	select {
	case err := <-waitErr:
		assert.ErrorIs(t, err, errStopped)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for blocked acquire to return errStopped")
	}
}
