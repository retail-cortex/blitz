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

// OpenSession picks the session to use, as the CLI does at start: the one
// resume names (an ID, or a snapshot to start from), the latest when cont
// is set, else a new one. It reports whether a session was resumed
// (SessionService.OpenSession).
func (r *Remote) OpenSession(resume string, cont bool) (api.SessionInfo, bool, error) {
	res, err := r.sessions.OpenSession(context.Background(), connect.NewRequest(&pb.OpenSessionRequest{Workspace: r.dir, Resume: resume, ContinueLatest: cont}))
	if err != nil {
		return api.SessionInfo{}, false, fromAPI(err)
	}
	return session(res.Msg.Session), res.Msg.Resumed, nil
}

// ActiveSession returns the session in use and whether there is one
// (SessionService.GetActiveSession) (on failure, warn is told and it returns nothing).
func (r *Remote) ActiveSession() (api.SessionInfo, bool) {
	res, err := r.sessions.GetActiveSession(context.Background(), connect.NewRequest(&pb.GetActiveSessionRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("reading the active session", err)
		return api.SessionInfo{}, false
	}
	if res.Msg.Session == nil {
		return api.SessionInfo{}, false
	}
	return session(res.Msg.Session), true
}

// ListSessions lists the workspace's sessions, or every workspace's with
// all (SessionService.ListSessions).
func (r *Remote) ListSessions(all bool) ([]api.SessionInfo, error) {
	res, err := r.sessions.ListSessions(context.Background(), connect.NewRequest(&pb.ListSessionsRequest{Workspace: r.dir, All: all}))
	if err != nil {
		return nil, fromAPI(err)
	}
	return sessions(res.Msg.Sessions), nil
}

// NewSession starts a new session and makes it active (SessionService.NewSession).
func (r *Remote) NewSession() (api.SessionInfo, error) {
	res, err := r.sessions.NewSession(context.Background(), connect.NewRequest(&pb.NewSessionRequest{Workspace: r.dir}))
	if err != nil {
		return api.SessionInfo{}, fromAPI(err)
	}
	return session(res.Msg.Session), nil
}

// LoadSession makes the session ref names active: an ID, or a snapshot's
// name, which starts a new session copied from it (reported as branched)
// (SessionService.LoadSession).
func (r *Remote) LoadSession(ref string) (api.SessionInfo, bool, error) {
	res, err := r.sessions.LoadSession(context.Background(), connect.NewRequest(&pb.LoadSessionRequest{Workspace: r.dir, Ref: ref}))
	if err != nil {
		return api.SessionInfo{}, false, fromAPI(err)
	}
	return session(res.Msg.Session), res.Msg.Branched, nil
}

// SaveSnapshot saves the active session as the named snapshot; force
// replaces one of that name (SessionService.SaveSnapshot).
func (r *Remote) SaveSnapshot(name string, force bool) (api.SessionInfo, error) {
	res, err := r.sessions.SaveSnapshot(context.Background(), connect.NewRequest(&pb.SaveSnapshotRequest{Workspace: r.dir, Name: name, Force: force}))
	if err != nil {
		return api.SessionInfo{}, fromAPI(err)
	}
	return session(res.Msg.Snapshot), nil
}

// RenameSession gives the active session a title (SessionService.RenameSession).
func (r *Remote) RenameSession(title string) (api.SessionInfo, error) {
	res, err := r.sessions.RenameSession(context.Background(), connect.NewRequest(&pb.RenameSessionRequest{Workspace: r.dir, Title: title}))
	if err != nil {
		return api.SessionInfo{}, fromAPI(err)
	}
	return session(res.Msg.Session), nil
}

// ForkSession starts a copy of the active session (SessionService.ForkSession).
func (r *Remote) ForkSession(ctx context.Context, turn int) (api.SessionInfo, error) {
	res, err := r.sessions.ForkSession(ctx, connect.NewRequest(&pb.ForkSessionRequest{Workspace: r.dir, Turn: int32(turn)}))
	if err != nil {
		return api.SessionInfo{}, fromAPI(err)
	}
	return session(res.Msg.Session), nil
}

// ExportSession is a session as Markdown (SessionService.ExportSession).
func (r *Remote) ExportSession(id string) (string, error) {
	res, err := r.sessions.ExportSession(context.Background(), connect.NewRequest(&pb.ExportSessionRequest{Workspace: r.dir, SessionId: id}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.Markdown, nil
}

// Reasoning is session id's turns and one turn's reasoning graph
// (SessionService.GetReasoning).
func (r *Remote) Reasoning(id string, turn int) (api.Reasoning, error) {
	req := &pb.GetReasoningRequest{Workspace: r.dir, SessionId: id}
	if turn >= 0 {
		t := int32(turn)
		req.Turn = &t
	}
	res, err := r.sessions.GetReasoning(context.Background(), connect.NewRequest(req))
	if err != nil {
		return api.Reasoning{}, fromAPI(err)
	}
	return reasoningOf(res.Msg), nil
}

// MoveSession carries session id into this client's workspace in the
// service and makes it active there (SessionService.MoveSession, /cd).
func (r *Remote) MoveSession(id string) (api.SessionInfo, error) {
	res, err := r.sessions.MoveSession(context.Background(), connect.NewRequest(&pb.MoveSessionRequest{Workspace: r.dir, SessionId: id}))
	if err != nil {
		return api.SessionInfo{}, fromAPI(err)
	}
	r.ranIn(id)
	return session(res.Msg.Session), nil
}
