// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sync"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/images"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// turn is the API's turn as the engine runs it, for RunTurn and
// StartBackground alike: its images, its context, and the note of files
// whose two versions sync kept (EN-63), told once, added to its prompt
// (the transcript keeps what the person wrote).
func (s *Server) turn(w *workspace, dir string, t *pb.Turn) (api.Turn, error) {
	var imgs []*images.Image
	for _, id := range t.ImageIds {
		img, err := w.image(id)
		if err != nil {
			return api.Turn{}, err
		}
		imgs = append(imgs, img)
	}
	added := contextBlocks(t.Context)
	prompt := t.Prompt
	if note := s.conflictNote(dir); note != "" {
		prompt = cmp.Or(prompt, t.Text) + "\n\n" + note
	}
	return api.Turn{
		Text: t.Text, Prompt: prompt, Plan: t.Plan, ReadOnly: t.ReadOnly, Aside: t.Aside, Accepted: t.Accepted,
		Images: imgs, MaxTurns: int(t.MaxTurns), FetchGrants: t.FetchGrants,
		MaxCostUSD: t.MaxCostUsd, Timeout: t.GetTimeout().AsDuration(), Command: t.Command, Context: added,
	}, nil
}

// RunTurn runs a turn and streams its events. Events are sent from one
// goroutine at a time (the send lock), since the agent and approval
// requests can produce them concurrently. A turn with a turn_id runs in
// the service and outlives the stream (liveturn.go, SVC-20a).
func (h sessionService) RunTurn(ctx context.Context, r req[pb.RunTurnRequest], stream *connect.ServerStream[pb.RunTurnResponse]) error {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return err
	}
	if r.Msg.TurnId != "" {
		return h.runLiveTurn(ctx, w, r.Msg, stream)
	}
	return h.runForegroundTurn(ctx, w, r.Msg, stream)
}

func (h sessionService) runLiveTurn(ctx context.Context, w *workspace, msg *pb.RunTurnRequest, stream *connect.ServerStream[pb.RunTurnResponse]) error {
	lt, err := h.s.liveTurn(ctx, w, msg)
	if err != nil {
		return err
	}
	return lt.watch(ctx, h.s.broker, msg.AfterSeq, func(seq uint64, ev *pb.TurnEvent) error {
		return stream.Send(&pb.RunTurnResponse{Event: ev, Seq: seq})
	})
}

func (h sessionService) runForegroundTurn(ctx context.Context, w *workspace, msg *pb.RunTurnRequest, stream *connect.ServerStream[pb.RunTurnResponse]) error {
	if msg.Turn == nil {
		return apiError(connect.CodeInvalidArgument, "INVALID_TURN", errors.New("turn is required"))
	}
	turn, err := h.s.turn(w, msg.Workspace, msg.Turn)
	if err != nil {
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	tp := h.startForegroundProc(w, msg.SessionId, turn.Text, cancel)
	var runErr error
	completed := false
	defer func() {
		status, finalErr := turnFinishStatus(completed, runCtx.Err(), runErr)
		if h.s.threads.finish(tp, status, finalErr) {
			h.s.notifyProcWatchers()
		}
	}()

	send, lastSendErr := newForegroundTurnSender(w, msg.SessionId, tp, stream)
	turn.OnAccepted = func() { send(&pb.TurnEvent{Kind: &pb.TurnEvent_Accepted{Accepted: &pb.Accepted{}}}) }
	res, err := w.Run(withSink(runCtx, send), msg.SessionId, turn, func(e api.Event) { send(eventMsg(e)) })
	runErr = err
	completed = true

	send(&pb.TurnEvent{Kind: &pb.TurnEvent_Finished{Finished: &pb.TurnFinished{
		Output: res.Output, Before: usageMsg(res.Before), After: usageMsg(res.After), Leftover: res.Leftover, Error: errorInfo(runErr),
	}}})
	if err := lastSendErr(); err != nil {
		return fmt.Errorf("sending turn events: %w", err)
	}
	return nil
}

func (h sessionService) startForegroundProc(w *workspace, sessionID, text string, cancel context.CancelFunc) *threadProc {
	sid, title, wt, prNum := sessionMeta(w, sessionID)
	tp := h.s.threads.start(threadProcSpec{
		workspace: w.Dir(),
		sessionID: sid,
		prompt:    text,
		title:     title,
		worktree:  wt,
		prNumber:  prNum,
		kind:      threadKindForeground,
		cancel:    cancel,
	})
	h.s.notifyProcWatchers()
	return tp
}

func turnFinishStatus(completed bool, ctxErr, runErr error) (string, error) {
	if !completed {
		return "failed", errors.New("turn failed unexpectedly")
	}
	if ctxErr != nil {
		return "stopped", runErr
	}
	if runErr != nil {
		return "failed", runErr
	}
	return "done", nil
}

func newForegroundTurnSender(
	w *workspace,
	sessionID string,
	tp *threadProc,
	stream *connect.ServerStream[pb.RunTurnResponse],
) (send func(*pb.TurnEvent), lastErr func() error) {
	var mu sync.Mutex
	var sendErr error
	send = func(ev *pb.TurnEvent) {
		tp.recordEvent(ev)
		// Auto-wake a snoozed session when a turn raises a pending approval or question (Implements: DESK-10, SES-62).
		if requestID(ev) != "" {
			w.WakeSnoozedSession(sessionID)
		}
		mu.Lock()
		defer mu.Unlock()
		if sendErr == nil {
			sendErr = stream.Send(&pb.RunTurnResponse{Event: ev})
		}
	}
	lastErr = func() error {
		mu.Lock()
		defer mu.Unlock()
		return sendErr
	}
	return send, lastErr
}

func (h sessionService) Steer(ctx context.Context, r req[pb.SteerRequest]) (*connect.Response[pb.SteerResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.Steer(ctx, r.Msg.SessionId, r.Msg.Text); err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SteerResponse{})
}

func (h sessionService) Approve(ctx context.Context, r req[pb.ApproveRequest]) (*connect.Response[pb.ApproveResponse], error) {
	if r.Msg.Decision == pb.Decision_DECISION_UNSPECIFIED {
		return nil, apiError(connect.CodeInvalidArgument, "INVALID_DECISION", errors.New("decision is required"))
	}
	// REM-01: reject DECISION_ALWAYS from remote clients by default.
	if r.Msg.Decision == pb.Decision_DECISION_ALWAYS && isRemote(ctx) && !allowDecisionAlways(ctx) {
		return nil, connect.NewError(connect.CodePermissionDenied, errors.New("DECISION_ALWAYS is not permitted for remote clients by default"))
	}
	if err := h.answer(ctx, r.Msg.Workspace, r.Msg.RequestId, reply{decision: decision(r.Msg.Decision)}); err != nil {
		return nil, err
	}
	return ok(&pb.ApproveResponse{})
}

func (h sessionService) Answer(ctx context.Context, r req[pb.AnswerRequest]) (*connect.Response[pb.AnswerResponse], error) {
	if err := h.answer(ctx, r.Msg.Workspace, r.Msg.RequestId, reply{text: r.Msg.Answer}); err != nil {
		return nil, err
	}
	return ok(&pb.AnswerResponse{})
}

// answer delivers a reply to a running turn's request, or else to one of
// the workspace's background tasks' requests.
func (h sessionService) answer(ctx context.Context, workspace, id string, rep reply) error {
	err := h.s.broker.answer(id, rep)
	if err == nil || workspace == "" {
		return err
	}
	w, werr := h.s.workspace(ctx, workspace)
	if werr != nil {
		return err
	}
	if terr := w.AnswerTaskRequest(id, rep.decision, rep.text); terr == nil {
		return nil
	}
	return err
}
