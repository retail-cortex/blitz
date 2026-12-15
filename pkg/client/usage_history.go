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

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

func (r *Remote) usage() (*pb.GetUsageResponse, error) {
	res, err := r.sessions.GetUsage(context.Background(), connect.NewRequest(&pb.GetUsageRequest{Workspace: r.dir}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return res.Msg, nil
}

// SessionUsage is the active session's token use and cost (SessionService.GetUsage).
func (r *Remote) SessionUsage() (api.Usage, error) {
	u, err := r.usage()
	if err != nil {
		return api.Usage{}, err
	}
	return usage(u.Usage), nil
}

// SessionLedger is the active session's calls and their totals by model
// and purpose (SessionService.GetUsage with calls).
func (r *Remote) SessionLedger() ([]api.Call, api.Totals, error) {
	return r.SessionLedgerOf("")
}

// SessionLedgerOf is SessionLedger for saved session id ("": the active
// one).
func (r *Remote) SessionLedgerOf(id string) ([]api.Call, api.Totals, error) {
	res, err := r.sessions.GetUsage(context.Background(), connect.NewRequest(&pb.GetUsageRequest{Workspace: r.dir, Calls: true, SessionId: id}))
	if err != nil {
		return nil, api.Totals{}, fromAPI(err)
	}
	calls := make([]api.Call, len(res.Msg.Calls))
	for i, c := range res.Msg.Calls {
		calls[i] = usageCall(c)
	}
	return calls, api.Totals{All: usage(res.Msg.Usage), ByModel: usageGroups(res.Msg.ByModel), ByPurpose: usageGroups(res.Msg.ByPurpose)}, nil
}

// Context describes how full the active session's context is (from
// SessionService.GetUsage).
func (r *Remote) Context(parts bool) (api.ContextInfo, error) {
	res, err := r.sessions.GetUsage(context.Background(), connect.NewRequest(&pb.GetUsageRequest{Workspace: r.dir, Parts: parts}))
	if err != nil {
		return api.ContextInfo{}, fromAPI(err)
	}
	u := res.Msg
	info := api.ContextInfo{Tokens: u.Usage.GetLastPrompt(), AutoCompact: u.AutoCompact, Threshold: int(u.Threshold), Keep: int(u.Keep)}
	for _, p := range u.Parts {
		info.Parts = append(info.Parts, api.ContextPart{Name: p.Name, Tokens: p.Tokens})
	}
	return info, nil
}

// Compact summarizes the session's older events to free context, focusing
// the summary on focus if given (SessionService.Compact).
func (r *Remote) Compact(ctx context.Context, focus string) (api.CompactResult, error) {
	res, err := r.sessions.Compact(ctx, connect.NewRequest(&pb.CompactRequest{Workspace: r.dir, Focus: focus}))
	if err != nil {
		return api.CompactResult{}, fromAPI(err)
	}
	return api.CompactResult{EventsCompacted: int(res.Msg.EventsCompacted), SummaryChars: int(res.Msg.SummaryChars), Before: usage(res.Msg.Before), After: usage(res.Msg.After)}, nil
}

// SetGoal gives the active session a goal (SessionService.SetGoal).
func (r *Remote) SetGoal(condition string) (api.Goal, error) {
	res, err := r.sessions.SetGoal(context.Background(), connect.NewRequest(&pb.SetGoalRequest{Workspace: r.dir, Condition: condition}))
	if err != nil {
		return api.Goal{}, fromAPI(err)
	}
	return goal(res.Msg.Goal), nil
}

// Goal is the active session's goal (SessionService.GetGoal).
func (r *Remote) Goal() (api.Goal, error) {
	res, err := r.sessions.GetGoal(context.Background(), connect.NewRequest(&pb.GetGoalRequest{Workspace: r.dir}))
	if err != nil {
		return api.Goal{}, fromAPI(err)
	}
	return goal(res.Msg.Goal), nil
}

// ClearGoal removes it (SessionService.ClearGoal).
func (r *Remote) ClearGoal() error {
	_, err := r.sessions.ClearGoal(context.Background(), connect.NewRequest(&pb.ClearGoalRequest{Workspace: r.dir}))
	return fromAPI(err)
}

func goal(m *pb.Goal) api.Goal {
	if m == nil {
		return api.Goal{}
	}
	return api.Goal{Condition: m.Condition, Continues: int(m.Continues), Max: int(m.Max), Last: m.Last}
}

// RewindPoints lists the active session's prompts.
func (r *Remote) RewindPoints() ([]api.RewindPoint, error) {
	res, err := r.sessions.ListRewindPoints(context.Background(), connect.NewRequest(&pb.ListRewindPointsRequest{Workspace: r.dir}))
	if err != nil {
		return nil, fromAPI(err)
	}
	var out []api.RewindPoint
	for _, p := range res.Msg.Points {
		out = append(out, api.RewindPoint{Index: int(p.Index), Text: p.Text, Time: p.Time.AsTime(), Files: p.Files, Conversation: p.Conversation})
	}
	return out, nil
}

// Rewind takes the active session back to one of its prompts.
func (r *Remote) Rewind(ctx context.Context, index int, mode api.RewindMode, force bool) (api.RewindResult, error) {
	res, err := r.sessions.Rewind(ctx, connect.NewRequest(&pb.RewindRequest{Workspace: r.dir, Index: int32(index), Mode: string(mode), Force: force}))
	if err != nil {
		return api.RewindResult{}, fromAPI(err)
	}
	c := res.Msg.Compacted
	return api.RewindResult{Mode: api.RewindMode(res.Msg.Mode), Restored: res.Msg.Restored, Prompt: res.Msg.Prompt,
		Compacted: api.CompactResult{EventsCompacted: int(c.GetEventsCompacted()), SummaryChars: int(c.GetSummaryChars()), Before: usage(c.GetBefore()), After: usage(c.GetAfter())}}, nil
}

// ListCheckpoints lists the turns that changed files, newest first
// (WorkspaceService.ListCheckpoints) (on failure, warn is told and it returns nothing).
func (r *Remote) ListCheckpoints() []api.Checkpoint {
	res, err := r.workspaces.ListCheckpoints(context.Background(), connect.NewRequest(&pb.ListCheckpointsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing checkpoints", err)
		return nil
	}
	var out []api.Checkpoint
	for _, c := range res.Msg.Checkpoints {
		out = append(out, api.Checkpoint{ID: int(c.Id), Label: c.Label, Time: timeOf(c.Time), Files: c.Files})
	}
	return out
}

// Undo restores the files sessionID's last turn changed ("": the active
// session's); force overwrites files changed since (WorkspaceService.Undo).
func (r *Remote) Undo(sessionID string, force bool) (api.UndoResult, error) {
	res, err := r.workspaces.Undo(context.Background(), connect.NewRequest(&pb.UndoRequest{Workspace: r.dir, Force: force, SessionId: sessionID}))
	if err != nil {
		return api.UndoResult{}, fromAPI(err)
	}
	return api.UndoResult{Label: res.Msg.Label, Restored: res.Msg.Restored}, errorFromInfo(res.Msg.Error)
}

// SessionDiff is a unified diff of the files the session's turns changed
// (WorkspaceService.GetDiff) (on failure, warn is told and it returns nothing).
func (r *Remote) SessionDiff() string {
	res, err := r.workspaces.GetDiff(context.Background(), connect.NewRequest(&pb.GetDiffRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("reading the diff", err)
		return ""
	}
	return res.Msg.Diff
}

// GitDiff is `git diff` of the workspace, with color if asked
// (WorkspaceService.GetDiff).
func (r *Remote) GitDiff(ctx context.Context, color bool) (string, error) {
	res, err := r.workspaces.GetDiff(ctx, connect.NewRequest(&pb.GetDiffRequest{Workspace: r.dir, Git: true, Color: color}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Diff, nil
}

// ListApprovals lists the standing approvals the user gave
// (WorkspaceService.ListApprovals) (on failure, warn is told and it returns nothing).
func (r *Remote) ListApprovals() []api.Approval {
	res, err := r.workspaces.ListApprovals(context.Background(), connect.NewRequest(&pb.ListApprovalsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing approvals", err)
		return nil
	}
	var out []api.Approval
	for _, a := range res.Msg.Approvals {
		out = append(out, api.Approval{Key: a.Key, Kind: a.Kind, Subject: a.Subject, Dir: a.Dir, Always: a.Always, Added: timeOf(a.Added)})
	}
	return out
}

func (r *Remote) revoke(req *pb.RevokeApprovalsRequest) (int, error) {
	req.Workspace = r.dir
	res, err := r.workspaces.RevokeApprovals(context.Background(), connect.NewRequest(req))
	if err != nil {
		return 0, fromAPI(err)
	}
	return int(res.Msg.Revoked), errorFromInfo(res.Msg.Error)
}

// RevokeApprovals revokes the approvals with keys and returns how many
// went, and which stay saved (WorkspaceService.RevokeApprovals).
func (r *Remote) RevokeApprovals(keys ...string) (int, error) {
	return r.revoke(&pb.RevokeApprovalsRequest{Keys: keys})
}

// ClearApprovals revokes every standing approval and returns how many
// went, and which stay saved (WorkspaceService.RevokeApprovals).
func (r *Remote) ClearApprovals() (int, error) {
	return r.revoke(&pb.RevokeApprovalsRequest{All: true})
}
