// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/i18n"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

// How a turn's stream is taken up again when it drops (spec_021_service
// SVC-20a): less long than the minute the service keeps a turn nobody
// watches.
var (
	turnGiveUp   = 45 * time.Second
	turnRetries  = []time.Duration{100 * time.Millisecond, 250 * time.Millisecond, 500 * time.Millisecond, time.Second}
	turnRetryMax = 2 * time.Second
	turnStopWait = 10 * time.Second
)

// newTurnID names a turn for the service: 128 random bits, in hex (a
// variable so that tests know the name).
var newTurnID = func() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// streamDropped reports whether a turn's stream failed as a connection
// does (the network changed, the socket closed), rather than with the
// service's own answer: every error the service sends has a reason
// (SVC-30a), and one made here has none.
func streamDropped(err error) bool {
	var ce *connect.Error
	if !errors.As(err, &ce) {
		return err != nil
	}
	for _, d := range ce.Details() {
		if v, derr := d.Value(); derr == nil {
			if _, ok := v.(*pb.ErrorInfo); ok {
				return false
			}
		}
	}
	// Whatever its code: a stream cut mid-message is "incomplete
	// envelope", an invalid argument by its code.
	return true
}

func turnMsg(t api.Turn) *pb.Turn {
	turn := &pb.Turn{
		Text: t.Text, Prompt: t.Prompt, Plan: t.Plan, ReadOnly: t.ReadOnly, Aside: t.Aside, Accepted: t.Accepted,
		MaxTurns: int32(t.MaxTurns), FetchGrants: t.FetchGrants, MaxCostUsd: t.MaxCostUSD, Command: t.Command,
		Context: contextMsgs(t.Context),
	}
	if t.Timeout > 0 {
		turn.Timeout = durationpb.New(t.Timeout)
	}
	for _, img := range t.Images {
		turn.ImageIds = append(turn.ImageIds, img.SHA256)
	}
	return turn
}

// stopTurn tells the service to stop the turn, which the stream's end no
// longer does; ctx has ended, so it's asked on a context of its own.
func (r *Remote) stopTurn(ctx context.Context, id string) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnStopWait)
	defer cancel()
	_, _ = r.sessions.StopTurn(sctx, connect.NewRequest(&pb.StopTurnRequest{Workspace: r.dir, TurnId: id}))
}

func turnRetryDelay(tries int) time.Duration {
	if tries < len(turnRetries) {
		return turnRetries[tries]
	}
	return turnRetryMax
}

func waitTurnRetry(ctx context.Context, tries int) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(turnRetryDelay(tries)):
		return nil
	}
}

// Run runs a turn in the service, answering its approval requests and
// questions through the UI set with SetUI. OnFinished runs when the turn's
// last event arrives, after the service has collected unread steer
// messages; a message sent later waits for the agent's next turn.
//
// The turn has a name, so it outlives its stream (SVC-20a): when the
// stream drops, Run asks for the turn again from the last event it
// received, for up to turnGiveUp, and the turn carries on as if nothing
// happened. Stopping is said, not left to the stream's end: when ctx
// ends (Ctrl-C), the service is told to stop the turn.
func (r *Remote) Run(ctx context.Context, sessionID string, t api.Turn, on func(api.Event)) (api.TurnResult, error) {
	turn := turnMsg(t)
	r.ranIn(sessionID)
	r.mu.Lock()
	approve, ask := r.approve, r.ask
	r.mu.Unlock()

	id := newTurnID()
	var last uint64 // the last event received, by its seq
	var lost time.Time
	tries := 0
	for {
		res, done, err := r.follow(ctx, sessionID, turn, id, &last, t, approve, ask, on, func() { lost, tries = time.Time{}, 0 })
		if done {
			return res, err
		}
		if ctx.Err() != nil {
			r.stopTurn(ctx, id)
			return api.TurnResult{}, cmp.Or(fromAPI(err), ctx.Err())
		}
		if last == 0 || !streamDropped(err) {
			// The service's own answer; or a service that doesn't number
			// its events (an older one, whose turn ended with the stream):
			// asking again would run the prompt twice.
			return api.TurnResult{}, fromAPI(cmp.Or(err, errors.New(i18n.T("attached.turn_unfinished"))))
		}
		if lost.IsZero() {
			lost = time.Now()
		}
		if time.Since(lost) >= turnGiveUp {
			r.stopTurn(ctx, id) // no longer followed: so it doesn't run on unseen
			return api.TurnResult{}, fromAPI(err)
		}
		if werr := waitTurnRetry(ctx, tries); werr != nil {
			r.stopTurn(ctx, id)
			return api.TurnResult{}, werr
		}
		tries++
	}
}

// follow reads the turn's stream once, from the event after *last: done
// with the turn's result when its last event came; else why the stream
// ended (nil when it ended without one), to be asked for again or not.
// alive is called for each message, which shows the service is there.
func (r *Remote) follow(ctx context.Context, sessionID string, turn *pb.Turn, id string, last *uint64, t api.Turn, approve api.Approver, ask api.UserPromptFunc, on func(api.Event), alive func()) (api.TurnResult, bool, error) {
	stream, err := r.sessions.RunTurn(ctx, connect.NewRequest(&pb.RunTurnRequest{Workspace: r.dir, SessionId: sessionID, Turn: turn, TurnId: id, AfterSeq: *last}))
	if err != nil {
		return api.TurnResult{}, false, err
	}
	defer stream.Close()
	for stream.Receive() {
		alive()
		ev := nextTurnEvent(stream.Msg(), last)
		if ev == nil {
			continue
		}
		if res, done, err := r.dispatchTurnEvent(ctx, ev, t, approve, ask, on); done {
			return res, true, err
		}
	}
	return api.TurnResult{}, false, stream.Err()
}

func nextTurnEvent(m *pb.RunTurnResponse, last *uint64) *pb.TurnEvent {
	if m.Seq > 0 {
		if m.Seq <= *last {
			return nil // sent again: already acted on
		}
		*last = m.Seq
	}
	return m.Event
}

func (r *Remote) dispatchTurnEvent(ctx context.Context, ev *pb.TurnEvent, t api.Turn, approve api.Approver, ask api.UserPromptFunc, on func(api.Event)) (api.TurnResult, bool, error) {
	switch k := ev.Kind.(type) {
	case *pb.TurnEvent_Accepted:
		if t.OnAccepted != nil {
			t.OnAccepted()
		}
	case *pb.TurnEvent_ApprovalRequest:
		r.answerApproval(ctx, approve, k.ApprovalRequest)
	case *pb.TurnEvent_Question:
		r.answerQuestion(ctx, ask, k.Question)
	case *pb.TurnEvent_Finished:
		if t.OnFinished != nil {
			t.OnFinished()
		}
		f := k.Finished
		res := api.TurnResult{Output: f.Output, Before: usage(f.Before), After: usage(f.After), Leftover: f.Leftover}
		return res, true, errorFromInfo(f.Error)
	default:
		if e, ok := event(ev); ok {
			on(e)
		}
	}
	return api.TurnResult{}, false, nil
}

func (r *Remote) answerApproval(ctx context.Context, approve api.Approver, req *pb.ApprovalRequest) {
	d := api.DecisionDeny
	if approve != nil {
		var err error
		if d, err = approve(ctx, api.ApprovalRequest{
			Tool: req.Tool, Kind: actionKind(req.Kind), Detail: req.Detail, Diff: req.Diff, KeyLabel: req.ScopeLabel,
			Key: req.Key, Targets: req.Targets, MustAsk: req.MustAsk, ReviewerDenied: req.ReviewerDenied,
		}); err != nil {
			d = api.DecisionDeny
		}
	}
	if ctx.Err() != nil {
		return // the turn is being stopped: there's nothing left to answer
	}
	if _, err := r.sessions.Approve(ctx, connect.NewRequest(&pb.ApproveRequest{Workspace: r.dir, RequestId: req.RequestId, Decision: decisionMsg(d)})); err != nil {
		r.failed("answering an approval", err)
	}
}

func (r *Remote) answerQuestion(ctx context.Context, ask api.UserPromptFunc, q *pb.Question) {
	answer := ""
	if ask != nil {
		if q.MultiSelect {
			ctx = api.WithMultiSelect(ctx)
		}
		ctx = api.WithChoices(ctx, choicesOf(q.Choices), q.Order)
		if q.Secret {
			ctx = api.WithSecretAnswer(ctx)
		}
		answer, _ = ask(ctx, q.Question, q.Options)
	}
	if _, err := r.sessions.Answer(ctx, connect.NewRequest(&pb.AnswerRequest{Workspace: r.dir, RequestId: q.RequestId, Answer: answer})); err != nil {
		r.failed("answering a question", err)
	}
}

// Steer adds text to the turn running in sessionID, which the agent reads
// before its next step (SessionService.Steer).
func (r *Remote) Steer(ctx context.Context, sessionID, text string) error {
	_, err := r.sessions.Steer(ctx, connect.NewRequest(&pb.SteerRequest{Workspace: r.dir, SessionId: sessionID, Text: text}))
	return fromAPI(err)
}
