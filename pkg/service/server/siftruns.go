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
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
)

// Daemon-owned SIFT self-improvement runs (.agents/specs/019 SIFTU-01,
// SIFTU-02, SIFTU-03): mirrors evalruns.go (EV-07a) so background SIFT runs
// outlive the RPC stream that started them, can be re-attached via
// WatchSelfImproveRun, appear as active in ListSelfImproveRuns, and stop
// cleanly with checkpoint persistence on StopSelfImprove or daemon shutdown.

// liveSiftEvent pairs a run snapshot with its structured progress event for
// ordered delivery to StartSelfImprove and WatchSelfImproveRun streams
// (Implements: SIFTU-02).
type liveSiftEvent struct {
	run   api.SelfImproveRun
	event *api.SelfImproveEvent
}

// liveSift tracks an active SIFT run owned by the daemon (Implements: SIFTU-01).
type liveSift struct {
	workspace  string
	background bool
	cancel     context.CancelFunc
	done       chan struct{}

	mu     sync.Mutex
	runID  string
	run    api.SelfImproveRun
	events []liveSiftEvent
	err    error
	ended  bool
	notify map[chan struct{}]struct{}
}

// siftRuns tracks all active daemon-owned SIFT runs (Implements: SIFTU-01, SIFTU-03).
type siftRuns struct {
	mu   sync.Mutex
	list []*liveSift
	wg   workGroup
}

func cloneSiftEvent(ev *api.SelfImproveEvent) *api.SelfImproveEvent {
	if ev == nil {
		return nil
	}
	cp := *ev
	return &cp
}

func cloneSiftRun(r api.SelfImproveRun) api.SelfImproveRun {
	r.AllowPaths = slices.Clone(r.AllowPaths)
	if len(r.Nodes) > 0 {
		nodes := make([]api.SelfImproveNode, len(r.Nodes))
		for i, n := range r.Nodes {
			n.ChangedFiles = slices.Clone(n.ChangedFiles)
			n.RawAccuracies = slices.Clone(n.RawAccuracies)
			nodes[i] = n
		}
		r.Nodes = nodes
	}
	r.Progress = cloneSiftEvent(r.Progress)
	return r
}

func defaultTerminalSiftEvent(r api.SelfImproveRun) *api.SelfImproveEvent {
	if r.Progress != nil {
		return cloneSiftEvent(r.Progress)
	}
	phase := "completed"
	switch {
	case r.Status == "stopped" || r.Status == "failed":
		phase = "stopped"
	case strings.Contains(strings.ToLower(r.StopReason), "budget") || strings.Contains(strings.ToLower(r.StopReason), "wall"):
		phase = "budget_reached"
	}
	var elapsed float64
	if !r.CreatedAt.IsZero() && !r.UpdatedAt.IsZero() {
		elapsed = max(0, r.UpdatedAt.Sub(r.CreatedAt).Seconds())
	}
	var summary string
	if len(r.Nodes) > 0 {
		summary = r.Nodes[len(r.Nodes)-1].Summary
	}
	return &api.SelfImproveEvent{
		Phase:             phase,
		ActiveNodes:       0,
		ElapsedSeconds:    elapsed,
		LatestNodeSummary: summary,
	}
}

func (l *liveSift) snapshot() (api.SelfImproveRun, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return cloneSiftRun(l.run), l.ended
}

func (l *liveSift) wakeLocked() {
	for ch := range l.notify {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (l *liveSift) record(snap api.SelfImproveRun) {
	snap = cloneSiftRun(snap)
	snap.Background = l.background
	snap.Active = snap.Status == "running"

	l.mu.Lock()
	if snap.RunID != "" {
		l.runID = snap.RunID
	}
	l.run = snap
	if snap.Active {
		l.events = append(l.events, liveSiftEvent{
			run:   cloneSiftRun(snap),
			event: cloneSiftEvent(snap.Progress),
		})
	}
	l.wakeLocked()
	l.mu.Unlock()
}

func (l *liveSift) finish(res api.SelfImproveRun, runErr error) {
	l.mu.Lock()
	if runErr != nil && !errors.Is(runErr, context.Canceled) {
		l.err = runErr
	} else {
		res = cloneSiftRun(res)
		if res.RunID == "" {
			res.RunID = l.runID
		}
		if res.Workspace == "" {
			res.Workspace = l.workspace
		}
		if res.Status == "" {
			res.Status = "stopped"
		}
		res.Active = false
		res.Background = l.background
		res.Progress = defaultTerminalSiftEvent(res)
		l.run = res
	}
	l.ended = true
	l.wakeLocked()
	l.mu.Unlock()
}

func (l *liveSift) subscribe() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	l.mu.Lock()
	l.notify[ch] = struct{}{}
	l.mu.Unlock()
	return ch, func() {
		l.mu.Lock()
		delete(l.notify, ch)
		l.mu.Unlock()
	}
}

func (l *liveSift) nextBatch(sent int) (pending []liveSiftEvent, nextSent int, run api.SelfImproveRun, ended bool, runErr error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if sent < len(l.events) {
		pending = slices.Clone(l.events[sent:])
		sent = len(l.events)
	}
	return pending, sent, cloneSiftRun(l.run), l.ended, l.err
}

func sendSiftTerminal(run api.SelfImproveRun, runErr error, send func(api.SelfImproveRun, *api.SelfImproveEvent, bool) error) error {
	if runErr != nil {
		return toAPI(runErr)
	}
	return send(run, defaultTerminalSiftEvent(run), true)
}

// follow streams progress events from l until completion or ctx cancellation
// (Implements: SIFTU-01, SIFTU-02). For StartSelfImprove (fromStart=true) it
// replays every event from index 0; for WatchSelfImproveRun (fromStart=false)
// it immediately sends the latest live snapshot and streams subsequent events.
func (l *liveSift) follow(ctx context.Context, fromStart bool, send func(api.SelfImproveRun, *api.SelfImproveEvent, bool) error) error {
	ch, stop := l.subscribe()
	defer stop()

	_, sent, run, ended, runErr := l.nextBatch(0)
	if fromStart {
		sent = 0
	} else if ended {
		return sendSiftTerminal(run, runErr, send)
	} else if err := send(run, cloneSiftEvent(run.Progress), false); err != nil {
		return err
	}

	for {
		var pending []liveSiftEvent
		pending, sent, run, ended, runErr = l.nextBatch(sent)
		for _, ev := range pending {
			if err := send(ev.run, ev.event, false); err != nil {
				return err
			}
		}
		if ended {
			return sendSiftTerminal(run, runErr, send)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ch:
		}
	}
}

// startSift launches a SIFT run in the daemon's liveSift registry. When
// req.Background is true the run executes under the daemon's upkeep context so
// client disconnect never aborts it (Implements: SIFTU-01, SIFTU-02, SIFTU-03).
func (s *Server) startSift(ctx context.Context, w *workspace, req api.SelfImproveStartRequest) (*liveSift, error) {
	if _, busy := s.upkeep.sift.LoadOrStore(w.Dir(), true); busy {
		return nil, apiError(connect.CodeFailedPrecondition, "FAILED_PRECONDITION", errors.New("a SIFT self-improvement run is already active in this workspace"))
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		s.upkeep.sift.Delete(w.Dir())
		return nil, apiError(connect.CodeUnavailable, "SHUTTING_DOWN", errServerClosed)
	}

	var (
		runCtx     context.Context
		cancel     context.CancelFunc
		stopUpkeep func() bool
	)
	if req.Background {
		runCtx, cancel = context.WithCancel(s.upkeep.ctx)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
		stopUpkeep = context.AfterFunc(s.upkeep.ctx, cancel)
	}

	l := &liveSift{
		workspace:  w.Dir(),
		background: req.Background,
		cancel:     cancel,
		done:       make(chan struct{}),
		notify:     map[chan struct{}]struct{}{},
	}
	s.sifts.mu.Lock()
	s.sifts.list = append(s.sifts.list, l)
	s.sifts.mu.Unlock()

	started := make(chan error, 1)
	s.sifts.wg.Go("sift-run:"+req.Target, func() {
		var (
			once      sync.Once
			res       api.SelfImproveRun
			err       error
			completed bool
		)
		defer func() {
			if stopUpkeep != nil {
				stopUpkeep()
			}
			if !completed {
				err = errors.New("sift run failed unexpectedly")
			}
			once.Do(func() { started <- err })
			s.sifts.mu.Lock()
			s.sifts.list = slices.DeleteFunc(s.sifts.list, func(x *liveSift) bool { return x == l })
			s.sifts.mu.Unlock()
			s.upkeep.sift.Delete(w.Dir())
			cancel()
			l.finish(res, err)
			close(l.done)
		}()

		res, err = w.StartSelfImprove(runCtx, req, func(snap api.SelfImproveRun) {
			l.record(snap)
			once.Do(func() { started <- nil })
		})
		completed = true
		once.Do(func() { started <- err })
	})
	s.mu.Unlock()

	if err := <-started; err != nil {
		<-l.done
		return nil, toAPI(err)
	}
	return l, nil
}

// liveSift finds an active daemon-owned SIFT run keyed by (workspace, runID)
// (Implements: SIFTU-01).
func (s *Server) liveSift(workspace, runID string) *liveSift {
	if runID == "" {
		return nil
	}
	s.sifts.mu.Lock()
	defer s.sifts.mu.Unlock()
	for _, l := range s.sifts.list {
		if l.workspace != workspace {
			continue
		}
		if run, _ := l.snapshot(); run.RunID == runID {
			return l
		}
	}
	return nil
}

// liveSifts returns snapshots of all active SIFT runs in workspace
// (Implements: SIFTU-01).
func (s *Server) liveSifts(workspace string) []api.SelfImproveRun {
	s.sifts.mu.Lock()
	list := slices.Clone(s.sifts.list)
	s.sifts.mu.Unlock()
	var out []api.SelfImproveRun
	for _, l := range list {
		if l.workspace != workspace {
			continue
		}
		if run, ended := l.snapshot(); !ended && run.RunID != "" {
			out = append(out, run)
		}
	}
	return out
}

// stopSift cancels active daemon-owned SIFT runs matching (workspace, runID)
// (or all active runs in workspace when runID is empty) and waits for clean
// checkpoint persistence (Implements: SIFTU-03).
func (s *Server) stopSift(ctx context.Context, workspace, runID string) (api.SelfImproveRun, bool, error) {
	s.sifts.mu.Lock()
	var matched []*liveSift
	for _, l := range s.sifts.list {
		if l.workspace != workspace {
			continue
		}
		if runID == "" {
			matched = append(matched, l)
			continue
		}
		if run, _ := l.snapshot(); run.RunID == runID {
			matched = append(matched, l)
		}
	}
	s.sifts.mu.Unlock()

	if len(matched) == 0 {
		return api.SelfImproveRun{}, false, nil
	}
	for _, l := range matched {
		l.cancel()
	}
	for _, l := range matched {
		select {
		case <-l.done:
		case <-ctx.Done():
			return api.SelfImproveRun{}, true, connect.NewError(connect.CodeCanceled, ctx.Err())
		}
	}
	final, _ := matched[len(matched)-1].snapshot()
	return final, true, nil
}

// stopSifts cancels every active daemon-owned SIFT run and waits for clean
// worker drain and checkpoint persistence before shutdown completes
// (Implements: SIFTU-03).
func (s *Server) stopSifts() {
	s.sifts.mu.Lock()
	list := slices.Clone(s.sifts.list)
	s.sifts.mu.Unlock()
	for _, l := range list {
		l.cancel()
	}
	s.sifts.wg.Wait()
}

// withLiveSifts merges active daemon-owned runs ahead of persisted checkpoints,
// deduplicating by RunID so each run appears once (Implements: SIFTU-01).
func withLiveSifts(live, recorded []api.SelfImproveRun) []api.SelfImproveRun {
	out := slices.Clone(live)
	for _, run := range recorded {
		if !slices.ContainsFunc(live, func(l api.SelfImproveRun) bool { return l.RunID == run.RunID }) {
			out = append(out, run)
		}
	}
	return out
}

func errUnknownSiftRun(id string) error {
	return apiError(connect.CodeNotFound, "RUN_NOT_FOUND", fmt.Errorf("no SIFT run %q", id), "id", id)
}
