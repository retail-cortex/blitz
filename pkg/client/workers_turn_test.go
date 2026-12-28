// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type fakeWorkerHandler struct {
	pb.UnimplementedWorkerServiceHandler
	err           error
	getRunErr     error
	keepRunning   bool
	moveErr       error
	moveProblems  []string
	moveSucceeded bool
}

func (h *fakeWorkerHandler) RunWorker(_ context.Context, _ *connect.Request[pb.RunWorkerRequest]) (*connect.Response[pb.RunWorkerResponse], error) {
	if h.err != nil {
		return nil, h.err
	}
	return connect.NewResponse(&pb.RunWorkerResponse{Run: &pb.WorkerRun{
		Id:     "wr-1",
		Status: pb.RunStatus_RUN_STATUS_RUNNING,
		Refusals: []*pb.Refusal{{
			Tool:   "shell",
			Kind:   pb.ActionKind_ACTION_KIND_COMMAND,
			Detail: "rm",
			Time:   timestamppb.New(time.Unix(1700000000, 0).UTC()),
		}},
	}}), nil
}

func (h *fakeWorkerHandler) WatchWorkerRun(_ context.Context, _ *connect.Request[pb.WatchWorkerRunRequest], _ *connect.ServerStream[pb.WatchWorkerRunResponse]) error {
	return nil
}

func (h *fakeWorkerHandler) GetWorkerRun(_ context.Context, _ *connect.Request[pb.GetWorkerRunRequest]) (*connect.Response[pb.GetWorkerRunResponse], error) {
	if h.getRunErr != nil {
		return nil, h.getRunErr
	}
	status := pb.RunStatus_RUN_STATUS_SUCCEEDED
	if h.keepRunning {
		status = pb.RunStatus_RUN_STATUS_RUNNING
	}
	return connect.NewResponse(&pb.GetWorkerRunResponse{
		Run: &pb.WorkerRun{
			Id: "wr-1", Status: status,
			Refusals: []*pb.Refusal{{Tool: "shell", Kind: pb.ActionKind_ACTION_KIND_COMMAND, Detail: "rm", Time: timestamppb.New(time.Unix(1700000000, 0).UTC())}},
		},
	}), nil
}

func (h *fakeWorkerHandler) UndoWorkerRun(_ context.Context, _ *connect.Request[pb.UndoWorkerRunRequest]) (*connect.Response[pb.UndoWorkerRunResponse], error) {
	return connect.NewResponse(&pb.UndoWorkerRunResponse{Restored: []string{"a.txt"}}), nil
}

func (h *fakeWorkerHandler) MoveWorkerToService(_ context.Context, _ *connect.Request[pb.MoveWorkerToServiceRequest]) (*connect.Response[pb.MoveWorkerToServiceResponse], error) {
	if h.moveErr != nil {
		return nil, h.moveErr
	}
	return connect.NewResponse(&pb.MoveWorkerToServiceResponse{Problems: h.moveProblems, Moved: h.moveSucceeded}), nil
}

func newFakeWorkers(t *testing.T, h *fakeWorkerHandler) *Workers {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(pb.NewWorkerServiceHandler(h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return AttachWorkersHTTP(srv.Client(), srv.URL, "/ws")
}

func TestWorkersRunUndoAndMoveToService(t *testing.T) {
	ctx := context.Background()

	// GetWorkerRun returns an error during RunWorker polling.
	wErr := newFakeWorkers(t, &fakeWorkerHandler{getRunErr: connect.NewError(connect.CodeInternal, assert.AnError)})
	_, err := wErr.RunWorker(ctx, "nightly", nil)
	assert.Error(t, err)

	// RunWorker returns ctx.Err() when cancelled while still running, plus Refusals conversion.
	wRun := newFakeWorkers(t, &fakeWorkerHandler{keepRunning: true})
	cctx, cancel := context.WithCancel(ctx)
	// Cancel the context during watching or polling.
	go func() {
		for {
			time.Sleep(10 * time.Millisecond)
			if cctx.Err() == nil {
				cancel()
				return
			}
		}
	}()
	run, err := wRun.RunWorker(cctx, "nightly", nil)
	assert.ErrorIs(t, err, context.Canceled)
	require.Len(t, run.Refusals, 1)
	assert.Equal(t, "shell", run.Refusals[0].Tool)

	// UndoWorkerRun success and MoveToService success/error.
	wOK := newFakeWorkers(t, &fakeWorkerHandler{moveProblems: []string{"uses local"}, moveSucceeded: true})
	restored, err := wOK.UndoWorkerRun("wr-1", false)
	require.NoError(t, err)
	assert.Equal(t, []string{"a.txt"}, restored)

	problems, moved, err := wOK.MoveToService(ctx, "nightly", true)
	require.NoError(t, err)
	assert.Equal(t, []string{"uses local"}, problems)
	assert.True(t, moved)

	wMoveErr := newFakeWorkers(t, &fakeWorkerHandler{moveErr: connect.NewError(connect.CodeInternal, assert.AnError)})
	_, _, err = wMoveErr.MoveToService(ctx, "nightly", false)
	assert.Error(t, err)
}

type fakeSessionHandler struct {
	pb.UnimplementedSessionServiceHandler
	mu           sync.Mutex
	mode         string // "drop", "dup_and_ui", "cancel_wait"
	calls        int
	stopped      bool
	approveErr   error
	answerErr    error
	cancelOnDrop context.CancelFunc
}

func (h *fakeSessionHandler) RunTurn(_ context.Context, _ *connect.Request[pb.RunTurnRequest], stream *connect.ServerStream[pb.RunTurnResponse]) error {
	h.mu.Lock()
	h.calls++
	call := h.calls
	mode := h.mode
	cancelFn := h.cancelOnDrop
	h.mu.Unlock()

	switch mode {
	case "drop":
		if call == 1 {
			_ = stream.Send(&pb.RunTurnResponse{Seq: 1, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_Accepted{Accepted: &pb.Accepted{}}}})
		}
		return connect.NewError(connect.CodeUnavailable, assert.AnError)
	case "cancel_wait":
		_ = stream.Send(&pb.RunTurnResponse{Seq: 1, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_Accepted{Accepted: &pb.Accepted{}}}})
		if cancelFn != nil {
			go func() {
				time.Sleep(5 * time.Millisecond)
				cancelFn()
			}()
		}
		return connect.NewError(connect.CodeUnavailable, assert.AnError)
	case "dup_and_ui":
		_ = stream.Send(&pb.RunTurnResponse{Seq: 1, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_Accepted{Accepted: &pb.Accepted{}}}})
		_ = stream.Send(&pb.RunTurnResponse{Seq: 1, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_Accepted{Accepted: &pb.Accepted{}}}})
		_ = stream.Send(&pb.RunTurnResponse{Seq: 2, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_ApprovalRequest{ApprovalRequest: &pb.ApprovalRequest{RequestId: "a1", Tool: "shell"}}}})
		_ = stream.Send(&pb.RunTurnResponse{Seq: 3, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_Question{Question: &pb.Question{RequestId: "q1", Question: "Secret?", MultiSelect: true, Secret: true}}}})
		_ = stream.Send(&pb.RunTurnResponse{Seq: 4, Event: &pb.TurnEvent{Kind: &pb.TurnEvent_Finished{Finished: &pb.TurnFinished{Output: "done"}}}})
		return nil
	default:
		return nil
	}
}

func (h *fakeSessionHandler) StopTurn(_ context.Context, _ *connect.Request[pb.StopTurnRequest]) (*connect.Response[pb.StopTurnResponse], error) {
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()
	return connect.NewResponse(&pb.StopTurnResponse{}), nil
}

func (h *fakeSessionHandler) Approve(_ context.Context, _ *connect.Request[pb.ApproveRequest]) (*connect.Response[pb.ApproveResponse], error) {
	if h.approveErr != nil {
		return nil, h.approveErr
	}
	return connect.NewResponse(&pb.ApproveResponse{}), nil
}

func (h *fakeSessionHandler) Answer(_ context.Context, _ *connect.Request[pb.AnswerRequest]) (*connect.Response[pb.AnswerResponse], error) {
	if h.answerErr != nil {
		return nil, h.answerErr
	}
	return connect.NewResponse(&pb.AnswerResponse{}), nil
}

func newFakeSessionRemote(t *testing.T, h *fakeSessionHandler) (*Remote, *[]string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle(pb.NewSessionServiceHandler(h))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	var warns []string
	return &Remote{
		dir:      "/ws",
		sessions: pb.NewSessionServiceClient(srv.Client(), srv.URL),
		warn:     func(w string) { warns = append(warns, w) },
	}, &warns
}

func TestTurnRetryDuplicateAndUIErrorBranches(t *testing.T) {
	origGiveUp, origRetries, origMax := turnGiveUp, turnRetries, turnRetryMax
	t.Cleanup(func() { turnGiveUp, turnRetries, turnRetryMax = origGiveUp, origRetries, origMax })
	turnGiveUp = 15 * time.Millisecond
	turnRetries = []time.Duration{2 * time.Millisecond}
	turnRetryMax = 5 * time.Millisecond

	assert.Equal(t, turnRetryMax, turnRetryDelay(99))

	// Give up after turnGiveUp elapsed on repeated dropped streams.
	hDrop := &fakeSessionHandler{mode: "drop"}
	rDrop, _ := newFakeSessionRemote(t, hDrop)
	_, err := rDrop.Run(context.Background(), "s1", api.Turn{Text: "hi"}, func(api.Event) {})
	assert.Error(t, err)
	hDrop.mu.Lock()
	assert.True(t, hDrop.stopped)
	hDrop.mu.Unlock()

	// Context cancelled while waiting for retry backoff.
	turnGiveUp = time.Second
	turnRetries = []time.Duration{time.Second}
	cctx, cancel := context.WithCancel(context.Background())
	hCancel := &fakeSessionHandler{mode: "cancel_wait", cancelOnDrop: cancel}
	rCancel, _ := newFakeSessionRemote(t, hCancel)
	_, err = rCancel.Run(cctx, "s1", api.Turn{Text: "hi"}, func(api.Event) {})
	assert.ErrorIs(t, err, context.Canceled)

	// Duplicate seq ignored + MultiSelect/Secret question + Approve/Answer RPC failures warn.
	hUI := &fakeSessionHandler{
		mode:       "dup_and_ui",
		approveErr: connect.NewError(connect.CodeInternal, assert.AnError),
		answerErr:  connect.NewError(connect.CodeInternal, assert.AnError),
	}
	rUI, warns := newFakeSessionRemote(t, hUI)
	var sawMulti, sawSecret bool
	rUI.SetUI(
		func(context.Context, api.ApprovalRequest) (api.Decision, error) { return api.DecisionOnce, nil },
		func(ctx context.Context, _ string, _ []string) (string, error) {
			sawMulti = api.IsMultiSelect(ctx)
			sawSecret = api.SecretAnswer(ctx)
			return "val", nil
		},
	)
	res, err := rUI.Run(context.Background(), "s1", api.Turn{Text: "hi"}, func(api.Event) {})
	require.NoError(t, err)
	assert.Equal(t, "done", res.Output)
	assert.True(t, sawMulti)
	assert.True(t, sawSecret)
	assert.Len(t, *warns, 2)

	// Cancelled context triggers follow RunTurn error branch.
	deadCtx, deadCancel := context.WithCancel(context.Background())
	deadCancel()
	_, err = rUI.Run(deadCtx, "s1", api.Turn{Text: "hi"}, func(api.Event) {})
	assert.Error(t, err)
}

func TestExternalDirsSocketWrapperErrors(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "missing.sock")
	ws := t.TempDir()
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{name: "ListExternalDirs", call: func() error { _, e := ListExternalDirs(ctx, sock, ws); return e }},
		{name: "AddExternalDir", call: func() error { _, e := AddExternalDir(ctx, sock, ws, ws, config.ModeReadOnly); return e }},
		{name: "UpdateExternalDir", call: func() error { _, e := UpdateExternalDir(ctx, sock, ws, ws, config.ModeReadWrite); return e }},
		{name: "RemoveExternalDir", call: func() error { _, e := RemoveExternalDir(ctx, sock, ws, ws); return e }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Error(t, tc.call())
		})
	}
}
