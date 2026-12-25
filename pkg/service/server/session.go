// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// sessionService implements SessionService.
type sessionService struct{ s *Server }

func (h sessionService) ListSessions(ctx context.Context, r req[pb.ListSessionsRequest]) (*connect.Response[pb.ListSessionsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	list, err := w.ListSessions(r.Msg.All)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.ListSessionsResponse{Sessions: sessionMsgs(list)})
}

func (h sessionService) GetActiveSession(ctx context.Context, r req[pb.GetActiveSessionRequest]) (*connect.Response[pb.GetActiveSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	out := &pb.GetActiveSessionResponse{}
	if s, found := w.ActiveSession(); found {
		out.Session = sessionMsg(s)
	}
	return ok(out)
}

// Implements: DESK-07, SRV-06, SES-60, SES-61
func (h sessionService) NewSession(ctx context.Context, r req[pb.NewSessionRequest]) (*connect.Response[pb.NewSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if r.Msg.Worktree {
		wt, wtW, _, err := h.s.createAndOpenWorktree(ctx, w, r.Msg.WorktreeName, r.Msg.WorktreeRef)
		if err != nil {
			return nil, err
		}
		s, err := wtW.NewWorktreeSession(wt.Name, wt.Path, wt.Branch)
		if err != nil {
			return nil, toAPI(err)
		}
		return ok(&pb.NewSessionResponse{Session: sessionMsg(s)})
	}
	s, err := w.NewSession()
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.NewSessionResponse{Session: sessionMsg(s)})
}

func (h sessionService) OpenSession(ctx context.Context, r req[pb.OpenSessionRequest]) (*connect.Response[pb.OpenSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	s, resumed, err := w.OpenSession(r.Msg.Resume, r.Msg.ContinueLatest)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.OpenSessionResponse{Session: sessionMsg(s), Resumed: resumed})
}

func (h sessionService) LoadSession(ctx context.Context, r req[pb.LoadSessionRequest]) (*connect.Response[pb.LoadSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	s, branched, err := w.LoadSession(r.Msg.Ref)
	if err != nil {
		return nil, apiError(connect.CodeNotFound, "SESSION_NOT_FOUND", err, "ref", r.Msg.Ref)
	}
	return ok(&pb.LoadSessionResponse{Session: sessionMsg(s), Branched: branched})
}

func (h sessionService) ListSessionTools(ctx context.Context, r req[pb.ListSessionToolsRequest]) (*connect.Response[pb.ListSessionToolsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	list, err := w.SessionTools(r.Msg.SessionId)
	if err != nil {
		return nil, apiError(connect.CodeNotFound, "SESSION_NOT_FOUND", err, "ref", r.Msg.SessionId)
	}
	out := &pb.ListSessionToolsResponse{}
	for _, t := range list {
		m := &pb.SessionTool{Turn: int32(t.Turn), Prompt: t.Prompt, Call: &pb.ToolCall{Id: t.ID, Name: t.Name, Args: structMsg(t.Args)}}
		if t.Result != nil {
			m.Result = &pb.ToolResult{Id: t.ID, Name: t.Name, Result: structMsg(t.Result)}
		}
		out.Tools = append(out.Tools, m)
	}
	return ok(out)
}

func (h sessionService) GetReasoning(ctx context.Context, r req[pb.GetReasoningRequest]) (*connect.Response[pb.GetReasoningResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	turn := -1
	if r.Msg.Turn != nil {
		turn = int(r.Msg.GetTurn())
	}
	got, err := w.Reasoning(r.Msg.SessionId, api.ReasoningOptions{Turn: turn, Global: r.Msg.Global})
	if err != nil {
		return nil, apiError(connect.CodeNotFound, "SESSION_NOT_FOUND", err, "ref", r.Msg.SessionId)
	}
	return ok(reasoningMsg(got))
}

func (h sessionService) SaveSnapshot(ctx context.Context, r req[pb.SaveSnapshotRequest]) (*connect.Response[pb.SaveSnapshotResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	s, err := w.SaveSnapshot(r.Msg.Name, r.Msg.Force)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SaveSnapshotResponse{Snapshot: sessionMsg(s)})
}

func (h sessionService) MoveSession(ctx context.Context, r req[pb.MoveSessionRequest]) (*connect.Response[pb.MoveSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	s, err := w.MoveSession(r.Msg.SessionId)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.MoveSessionResponse{Session: sessionMsg(s)})
}

// Implements: DESK-10, SES-62, SES-63
func (h sessionService) UpdateSessionLifecycle(ctx context.Context, r req[pb.UpdateSessionLifecycleRequest]) (*connect.Response[pb.UpdateSessionLifecycleResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	var snoozeUntil *time.Time
	if r.Msg.SnoozeUntil != nil {
		t := r.Msg.SnoozeUntil.AsTime()
		snoozeUntil = &t
	}
	s, err := w.UpdateSessionLifecycle(r.Msg.SessionId, r.Msg.Pinned, r.Msg.Lifecycle, snoozeUntil)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.UpdateSessionLifecycleResponse{Session: sessionMsg(s)})
}

func (h sessionService) RenameSession(ctx context.Context, r req[pb.RenameSessionRequest]) (*connect.Response[pb.RenameSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	s, err := w.RenameSession(r.Msg.Title)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.RenameSessionResponse{Session: sessionMsg(s)})
}

func (h sessionService) DeleteSession(ctx context.Context, r req[pb.DeleteSessionRequest]) (*connect.Response[pb.DeleteSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.DeleteSession(ctx, r.Msg.SessionId); err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.DeleteSessionResponse{})
}

func (h sessionService) ForkSession(ctx context.Context, r req[pb.ForkSessionRequest]) (*connect.Response[pb.ForkSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	s, err := w.ForkSession(ctx, int(r.Msg.Turn))
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.ForkSessionResponse{Session: sessionMsg(s)})
}

func (h sessionService) ExportSession(ctx context.Context, r req[pb.ExportSessionRequest]) (*connect.Response[pb.ExportSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	md, err := w.ExportSession(r.Msg.SessionId)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.ExportSessionResponse{Markdown: md})
}

func (h sessionService) Compact(ctx context.Context, r req[pb.CompactRequest]) (*connect.Response[pb.CompactResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	res, err := w.Compact(ctx, r.Msg.Focus)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.CompactResponse{EventsCompacted: int32(res.EventsCompacted), SummaryChars: int32(res.SummaryChars), Before: usageMsg(res.Before), After: usageMsg(res.After)})
}

func goalMsg(g api.Goal) *pb.Goal {
	return &pb.Goal{Condition: g.Condition, Continues: int32(g.Continues), Max: int32(g.Max), Last: g.Last}
}

func (h sessionService) SetGoal(ctx context.Context, r req[pb.SetGoalRequest]) (*connect.Response[pb.SetGoalResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	g, err := w.SetGoal(r.Msg.Condition)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SetGoalResponse{Goal: goalMsg(g)})
}

func (h sessionService) GetGoal(ctx context.Context, r req[pb.GetGoalRequest]) (*connect.Response[pb.GetGoalResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	g, err := w.Goal()
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.GetGoalResponse{Goal: goalMsg(g)})
}

func (h sessionService) ClearGoal(ctx context.Context, r req[pb.ClearGoalRequest]) (*connect.Response[pb.ClearGoalResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.ClearGoal(); err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.ClearGoalResponse{})
}

func (h sessionService) SearchSession(ctx context.Context, r req[pb.SearchSessionRequest]) (*connect.Response[pb.SearchSessionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	found, prompt := w.SearchSession(r.Msg.Terms)
	return ok(&pb.SearchSessionResponse{Found: int32(found), Prompt: prompt})
}

func (h sessionService) ListRewindPoints(ctx context.Context, r req[pb.ListRewindPointsRequest]) (*connect.Response[pb.ListRewindPointsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	points, err := w.RewindPoints()
	if err != nil {
		return nil, toAPI(err)
	}
	out := &pb.ListRewindPointsResponse{}
	for _, p := range points {
		out.Points = append(out.Points, &pb.RewindPoint{Index: int32(p.Index), Text: p.Text, Time: timestamppb.New(p.Time), Files: p.Files, Conversation: p.Conversation})
	}
	return ok(out)
}

func (h sessionService) Rewind(ctx context.Context, r req[pb.RewindRequest]) (*connect.Response[pb.RewindResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	res, err := w.Rewind(ctx, int(r.Msg.Index), api.RewindMode(r.Msg.Mode), r.Msg.Force)
	if err != nil {
		return nil, toAPI(err)
	}
	c := res.Compacted
	return ok(&pb.RewindResponse{Mode: string(res.Mode), Restored: res.Restored, Prompt: res.Prompt,
		Compacted: &pb.CompactResponse{EventsCompacted: int32(c.EventsCompacted), SummaryChars: int32(c.SummaryChars), Before: usageMsg(c.Before), After: usageMsg(c.After)}})
}
