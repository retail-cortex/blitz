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

// SessionSelfImprove returns conversation id's resolved /si settings
// (SessionService.GetSessionSelfImprove; Implements: SIFT-13).
func (r *Remote) SessionSelfImprove(ctx context.Context, id string) (api.SelfImproveSettings, error) {
	res, err := r.sessions.GetSessionSelfImprove(ctx, connect.NewRequest(&pb.GetSessionSelfImproveRequest{Workspace: r.dir, SessionId: id}))
	if err != nil {
		return api.SelfImproveSettings{}, fromAPI(err)
	}
	return siftSettingsFromPB(res.Msg.Settings), nil
}

// SetSessionSelfImprove updates conversation id's /si settings
// (SessionService.SetSessionSelfImprove; Implements: SIFT-13).
func (r *Remote) SetSessionSelfImprove(ctx context.Context, id string, s api.SelfImproveSettings) (api.SelfImproveSettings, error) {
	res, err := r.sessions.SetSessionSelfImprove(ctx, connect.NewRequest(&pb.SetSessionSelfImproveRequest{
		Workspace: r.dir,
		SessionId: id,
		Settings:  siftSettingsToPB(s),
	}))
	if err != nil {
		return api.SelfImproveSettings{}, fromAPI(err)
	}
	return siftSettingsFromPB(res.Msg.Settings), nil
}

// RecommendSelfImprove returns resolved models and phase USD cost estimates
// (WorkspaceService.RecommendSelfImprove; Implements: SIFT-12).
func (r *Remote) RecommendSelfImprove(ctx context.Context, req api.SelfImproveRecommendRequest) (api.SelfImproveRecommendation, error) {
	res, err := r.workspaces.RecommendSelfImprove(ctx, connect.NewRequest(&pb.RecommendSelfImproveRequest{
		Workspace: r.dir,
		SessionId: req.SessionID,
		Target:    req.Target,
		Mode:      req.Mode,
		Overrides: siftSettingsToPB(req.Overrides),
	}))
	if err != nil {
		return api.SelfImproveRecommendation{}, fromAPI(err)
	}
	presets := make([]api.SelfImprovePreset, len(res.Msg.Presets))
	for i, p := range res.Msg.Presets {
		presets[i] = api.SelfImprovePreset{
			Name:              p.Name,
			MaxNodes:          int(p.MaxNodes),
			MaxComparisons:    int(p.MaxComparisons),
			ConsistencyTrials: int(p.ConsistencyTrials),
			MaxCostUSD:        p.MaxCostUsd,
			EstCostUSD:        p.EstCostUsd,
		}
	}
	return api.SelfImproveRecommendation{
		Target:             res.Msg.Target,
		Mode:               res.Msg.Mode,
		CodingModel:        res.Msg.CodingModel,
		ExpandModel:        res.Msg.ExpandModel,
		JudgeModel:         res.Msg.JudgeModel,
		FrontierJudgeModel: res.Msg.FrontierJudgeModel,
		CodingPriced:       res.Msg.CodingPriced,
		ExpandPriced:       res.Msg.ExpandPriced,
		JudgePriced:        res.Msg.JudgePriced,
		FrontierPriced:     res.Msg.FrontierPriced,
		EstExpandUSD:       res.Msg.EstExpandUsd,
		EstJudgeUSD:        res.Msg.EstJudgeUsd,
		EstEvalUSD:         res.Msg.EstEvalUsd,
		EstTotalUSD:        res.Msg.EstTotalUsd,
		MaxCostUSD:         res.Msg.MaxCostUsd,
		MaxNodes:           int(res.Msg.MaxNodes),
		MaxComparisons:     int(res.Msg.MaxComparisons),
		ConsistencyTrials:  int(res.Msg.ConsistencyTrials),
		Warnings:           res.Msg.Warnings,
		Presets:            presets,
		Command:            res.Msg.Command,
		// Target introspection metadata (Implements: SIFTA-04).
		ArtifactKind:      res.Msg.ArtifactKind,
		DefaultAllowPaths: res.Msg.DefaultAllowPaths,
		EvalSource:        res.Msg.EvalSource,
		RequiresEvalCmd:   res.Msg.RequiresEvalCmd,
	}, nil
}

// StartSelfImprove starts a SIFT run and streams progress updates to on
// (WorkspaceService.StartSelfImprove; Implements: SIFT-16, SIFTU-01, SIFTU-02).
func (r *Remote) StartSelfImprove(ctx context.Context, req api.SelfImproveStartRequest, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	stream, err := r.workspaces.StartSelfImprove(ctx, connect.NewRequest(&pb.StartSelfImproveRequest{
		Workspace:   r.dir,
		SessionId:   req.SessionID,
		Target:      req.Target,
		Mode:        req.Mode,
		Settings:    siftSettingsToPB(req.Settings),
		AllowPaths:  req.AllowPaths,
		EasyCmd:     req.EasyCmd,
		EvalCmd:     req.EvalCmd,
		ScoreFormat: req.ScoreFormat,
		Background:  req.Background,
	}))
	if err != nil {
		return api.SelfImproveRun{}, fromAPI(err)
	}
	return drainSiftStream(stream, on)
}

// WatchSelfImproveRun attaches to an active daemon-owned SIFT run or returns
// the latest persisted completed snapshot (WorkspaceService.WatchSelfImproveRun;
// Implements: SIFTU-01, SIFTU-02).
func (r *Remote) WatchSelfImproveRun(ctx context.Context, runID string, on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	stream, err := r.workspaces.WatchSelfImproveRun(ctx, connect.NewRequest(&pb.WatchSelfImproveRunRequest{
		Workspace: r.dir,
		RunId:     runID,
	}))
	if err != nil {
		return api.SelfImproveRun{}, fromAPI(err)
	}
	return drainSiftStream(stream, on)
}

type pbSelfImproveStreamMsg interface {
	GetRun() *pb.SelfImproveRun
	GetDone() bool
	GetEvent() *pb.SelfImproveEvent
}

func drainSiftStream[T any](stream *connect.ServerStreamForClient[T], on func(api.SelfImproveRun)) (api.SelfImproveRun, error) {
	defer stream.Close()
	var last api.SelfImproveRun
	for stream.Receive() {
		msg := any(stream.Msg()).(pbSelfImproveStreamMsg)
		if run := msg.GetRun(); run != nil {
			last = siftRunFromPB(run)
			if ev := msg.GetEvent(); ev != nil {
				last.Progress = siftEventFromPB(ev)
			}
			if !msg.GetDone() && on != nil {
				on(last)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return last, fromAPI(err)
	}
	return last, nil
}

// StopSelfImprove cancels an active SIFT run (WorkspaceService.StopSelfImprove).
func (r *Remote) StopSelfImprove(ctx context.Context, runID string) (api.SelfImproveRun, error) {
	res, err := r.workspaces.StopSelfImprove(ctx, connect.NewRequest(&pb.StopSelfImproveRequest{Workspace: r.dir, RunId: runID}))
	if err != nil {
		return api.SelfImproveRun{}, fromAPI(err)
	}
	return siftRunFromPB(res.Msg.Run), nil
}

// ListSelfImproveRuns lists saved SIFT checkpoints (WorkspaceService.ListSelfImproveRuns).
func (r *Remote) ListSelfImproveRuns(ctx context.Context, limit int) ([]api.SelfImproveRun, error) {
	res, err := r.workspaces.ListSelfImproveRuns(ctx, connect.NewRequest(&pb.ListSelfImproveRunsRequest{Workspace: r.dir, Limit: int32(limit)}))
	if err != nil {
		return nil, fromAPI(err)
	}
	out := make([]api.SelfImproveRun, len(res.Msg.Runs))
	for i, run := range res.Msg.Runs {
		out[i] = siftRunFromPB(run)
	}
	return out, nil
}

// GetSelfImproveDiff returns the unified diff for a candidate node
// (WorkspaceService.GetSelfImproveDiff).
func (r *Remote) GetSelfImproveDiff(ctx context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	res, err := r.workspaces.GetSelfImproveDiff(ctx, connect.NewRequest(&pb.GetSelfImproveDiffRequest{Workspace: r.dir, RunId: runID, NodeId: int32(nodeID)}))
	if err != nil {
		return api.SelfImproveDiff{}, fromAPI(err)
	}
	return siftDiffFromPB(res.Msg), nil
}

// ApplySelfImproveNode applies a reviewed candidate node to the workspace
// (WorkspaceService.ApplySelfImproveNode; Implements: SIFT-15).
func (r *Remote) ApplySelfImproveNode(ctx context.Context, runID string, nodeID int) (api.SelfImproveDiff, error) {
	res, err := r.workspaces.ApplySelfImproveNode(ctx, connect.NewRequest(&pb.ApplySelfImproveNodeRequest{Workspace: r.dir, RunId: runID, NodeId: int32(nodeID)}))
	if err != nil {
		return api.SelfImproveDiff{}, fromAPI(err)
	}
	return siftDiffFromPB(res.Msg), nil
}

type pbSelfImproveDiff interface {
	GetRunId() string
	GetNodeId() int32
	GetBranch() string
	GetSummary() string
	GetChangedFiles() []string
	GetDiff() string
}

func siftDiffFromPB(m pbSelfImproveDiff) api.SelfImproveDiff {
	if m == nil {
		return api.SelfImproveDiff{}
	}
	return api.SelfImproveDiff{
		RunID:        m.GetRunId(),
		NodeID:       int(m.GetNodeId()),
		Branch:       m.GetBranch(),
		Summary:      m.GetSummary(),
		ChangedFiles: m.GetChangedFiles(),
		Diff:         m.GetDiff(),
	}
}

func siftSettingsToPB(s api.SelfImproveSettings) *pb.SelfImproveSettings {
	return &pb.SelfImproveSettings{
		Enabled:            s.Enabled,
		Nudge:              s.Nudge,
		UseSkillRubrics:    s.UseSkillRubrics,
		CodingModel:        s.CodingModel,
		ExpandModel:        s.ExpandModel,
		JudgeModel:         s.JudgeModel,
		FrontierJudgeModel: s.FrontierJudgeModel,
		MaxCostUsd:         s.MaxCostUSD,
		AllowUnpriced:      s.AllowUnpriced,
		MaxNodes:           int32(s.MaxNodes),
		MaxComparisons:     int32(s.MaxComparisons),
		ConsistencyTrials:  int32(s.ConsistencyTrials),
		MaxWallTime:        s.MaxWallTime,
	}
}

func siftSettingsFromPB(m *pb.SelfImproveSettings) api.SelfImproveSettings {
	return api.SelfImproveSettings{
		Enabled:            m.GetEnabled(),
		Nudge:              m.GetNudge(),
		UseSkillRubrics:    m.GetUseSkillRubrics(),
		CodingModel:        m.GetCodingModel(),
		ExpandModel:        m.GetExpandModel(),
		JudgeModel:         m.GetJudgeModel(),
		FrontierJudgeModel: m.GetFrontierJudgeModel(),
		MaxCostUSD:         m.GetMaxCostUsd(),
		AllowUnpriced:      m.GetAllowUnpriced(),
		MaxNodes:           int(m.GetMaxNodes()),
		MaxComparisons:     int(m.GetMaxComparisons()),
		ConsistencyTrials:  int(m.GetConsistencyTrials()),
		MaxWallTime:        m.GetMaxWallTime(),
	}
}

func siftRunFromPB(m *pb.SelfImproveRun) api.SelfImproveRun {
	if m == nil {
		return api.SelfImproveRun{}
	}
	nodes := make([]api.SelfImproveNode, len(m.Nodes))
	for i, n := range m.Nodes {
		nodes[i] = api.SelfImproveNode{
			ID:            int(n.Id),
			ParentID:      int(n.ParentId),
			Branch:        n.Branch,
			Summary:       n.Summary,
			ChangedFiles:  n.ChangedFiles,
			BTScore:       n.BtScore,
			Accuracy:      n.Accuracy,
			RawAccuracies: n.RawAccuracies,
			EvalDone:      n.EvalDone,
			FailedGate:    n.FailedGate,
			Visits:        int(n.Visits),
			BTRank:        int(n.BtRank),
			AccRank:       int(n.AccRank),
		}
	}
	c := m.GetCost()
	return api.SelfImproveRun{
		RunID:       m.RunId,
		Workspace:   m.Workspace,
		Target:      m.Target,
		Mode:        m.Mode,
		Status:      m.Status,
		StopReason:  m.StopReason,
		Settings:    siftSettingsFromPB(m.Settings),
		AllowPaths:  m.AllowPaths,
		BestNodeID:  int(m.BestNodeId),
		JudgeBestID: int(m.JudgeBestId),
		Nodes:       nodes,
		Cost: api.SelfImproveCost{
			MaxCostUSD:    c.GetMaxCostUsd(),
			TotalUSD:      c.GetTotalUsd(),
			ReservedUSD:   c.GetReservedUsd(),
			ExpandUSD:     c.GetExpandUsd(),
			JudgeUSD:      c.GetJudgeUsd(),
			EvalUSD:       c.GetEvalUsd(),
			ExpandCalls:   int(c.GetExpandCalls()),
			JudgeCalls:    int(c.GetJudgeCalls()),
			EvalCalls:     int(c.GetEvalCalls()),
			UnpricedCalls: int(c.GetUnpricedCalls()),
		},
		CreatedAt:  m.GetCreatedAt().AsTime(),
		UpdatedAt:  m.GetUpdatedAt().AsTime(),
		Active:     m.GetActive(),
		Background: m.GetBackground(),
		Progress:   siftEventFromPB(m.GetProgress()),
	}
}

func siftEventFromPB(m *pb.SelfImproveEvent) *api.SelfImproveEvent {
	if m == nil {
		return nil
	}
	return &api.SelfImproveEvent{
		Phase:             m.GetPhase(),
		ActiveNodes:       int(m.GetActiveNodes()),
		ElapsedSeconds:    m.GetElapsedSeconds(),
		LatestNodeSummary: m.GetLatestNodeSummary(),
	}
}
