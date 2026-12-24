// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"fmt"
	"slices"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

func (h workerService) RunWorker(ctx context.Context, r req[pb.RunWorkerRequest]) (*connect.Response[pb.RunWorkerResponse], error) {
	sc := h.s.sched
	if sc == nil {
		return nil, errNoScheduler
	}
	key, err := canonical(r.Msg.Workspace)
	if err != nil {
		return nil, apiError(connect.CodeInvalidArgument, "INVALID_WORKSPACE", err, "workspace", r.Msg.Workspace)
	}
	run, err := sc.start(ctx, key, r.Msg.Name, true)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.RunWorkerResponse{Run: runMsg(run)})
}

func (h workerService) ListWorkerRuns(ctx context.Context, r req[pb.ListWorkerRunsRequest]) (*connect.Response[pb.ListWorkerRunsResponse], error) {
	sc := h.s.sched
	if sc == nil {
		return nil, errNoScheduler
	}
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	runs, err := w.WorkerRuns(r.Msg.Name, int(r.Msg.Limit))
	if err != nil {
		return nil, toAPI(err)
	}
	out := &pb.ListWorkerRunsResponse{}
	for _, run := range withLive(sc.liveRuns(w.Dir(), r.Msg.Name), runs) {
		out.Runs = append(out.Runs, runMsg(run))
	}
	return ok(out)
}

// withLive is the runs going now, then the recorded ones, each run once:
// a finished run is recorded before the scheduler lets it go, so for a
// moment it's in both.
func withLive(live, recorded []api.Run) []api.Run {
	out := slices.Clone(live)
	for _, run := range recorded {
		if !slices.ContainsFunc(live, func(l api.Run) bool { return l.ID == run.ID }) {
			out = append(out, run)
		}
	}
	return out
}

func (h workerService) UndoWorkerRun(ctx context.Context, r req[pb.UndoWorkerRunRequest]) (*connect.Response[pb.UndoWorkerRunResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	res, err := w.UndoWorkerRun(r.Msg.RunId, r.Msg.Force)
	// Anything restored is reported, with why the rest wasn't.
	if err != nil && len(res.Restored) == 0 {
		return nil, toAPI(err)
	}
	return ok(&pb.UndoWorkerRunResponse{Restored: res.Restored, Error: errorInfo(err)})
}

func (h workerService) GetWorkerRun(_ context.Context, r req[pb.GetWorkerRunRequest]) (*connect.Response[pb.GetWorkerRunResponse], error) {
	sc := h.s.sched
	if sc == nil {
		return nil, errNoScheduler
	}
	if lr := sc.liveRun(r.Msg.RunId); lr != nil {
		lr.mu.Lock()
		defer lr.mu.Unlock()
		return ok(&pb.GetWorkerRunResponse{Run: runMsg(lr.run)})
	}
	run, found, err := sc.cfg.Runs.Get(r.Msg.RunId)
	if err != nil {
		return nil, toAPI(err)
	}
	if !found {
		return nil, apiError(connect.CodeNotFound, "UNKNOWN_RUN", fmt.Errorf("no run %q", r.Msg.RunId), "run_id", r.Msg.RunId)
	}
	return ok(&pb.GetWorkerRunResponse{Run: runMsg(run)})
}

// ListRunningWorkerRuns lists the runs going now in every workspace,
// oldest first.
func (h workerService) ListRunningWorkerRuns(context.Context, req[pb.ListRunningWorkerRunsRequest]) (*connect.Response[pb.ListRunningWorkerRunsResponse], error) {
	sc := h.s.sched
	if sc == nil {
		return nil, errNoScheduler
	}
	runs := sc.liveRuns("", "")
	slices.SortFunc(runs, func(a, b api.Run) int { return a.Started.Compare(b.Started) })
	out := &pb.ListRunningWorkerRunsResponse{}
	for _, r := range runs {
		out.Runs = append(out.Runs, runMsg(r))
	}
	return ok(out)
}

// StopWorkerRun stops a run going now; it ends, recorded as stopped, once
// its turn has wound down.
func (h workerService) StopWorkerRun(_ context.Context, r req[pb.StopWorkerRunRequest]) (*connect.Response[pb.StopWorkerRunResponse], error) {
	sc := h.s.sched
	if sc == nil {
		return nil, errNoScheduler
	}
	run, live := sc.stopRun(r.Msg.RunId)
	if !live {
		return nil, apiError(connect.CodeNotFound, "RUN_NOT_RUNNING", fmt.Errorf("run %q isn't running", r.Msg.RunId), "run_id", r.Msg.RunId)
	}
	return ok(&pb.StopWorkerRunResponse{Run: runMsg(run)})
}

// WatchWorkerRun streams a running run's events from its start (its latest
// keptRunEvents when it has made more), then live ones, until it finishes.
// Events aren't kept once a run has finished.
func (h workerService) WatchWorkerRun(ctx context.Context, r req[pb.WatchWorkerRunRequest], stream *connect.ServerStream[pb.WatchWorkerRunResponse]) error {
	sc := h.s.sched
	if sc == nil {
		return errNoScheduler
	}
	lr := sc.liveRun(r.Msg.RunId)
	if lr == nil {
		return apiError(connect.CodeNotFound, "RUN_NOT_RUNNING", fmt.Errorf("run %q isn't running (GetWorkerRun has its record)", r.Msg.RunId), "run_id", r.Msg.RunId)
	}
	sent := 0 // of all the run's events, dropped ones included
	for {
		lr.mu.Lock()
		// Events dropped before they were sent are skipped; a copy, as add
		// moves the kept ones down.
		pending, done, changed := slices.Clone(lr.events[max(sent-lr.dropped, 0):]), lr.done, lr.changed
		sent = lr.dropped + len(lr.events)
		lr.mu.Unlock()
		for _, ev := range pending {
			if err := stream.Send(&pb.WatchWorkerRunResponse{Event: ev}); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
