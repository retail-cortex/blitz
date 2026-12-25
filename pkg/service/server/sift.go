// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/sift"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// siftForceStopTimeout bounds how long DeleteSelfImproveRun(force=true) waits
// for a cancelled active run to unwind and flush its checkpoint before deletion.
var siftForceStopTimeout = 10 * time.Second

func (h workspaceService) RecommendSelfImprove(ctx context.Context, r req[pb.RecommendSelfImproveRequest]) (*connect.Response[pb.RecommendSelfImproveResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	rec, err := w.RecommendSelfImprove(ctx, api.SelfImproveRecommendRequest{
		SessionID: r.Msg.SessionId,
		Target:    r.Msg.Target,
		Mode:      r.Msg.Mode,
		Overrides: siftSettingsFromMsg(r.Msg.Overrides),
	})
	if err != nil {
		return nil, toAPI(err)
	}
	presets := make([]*pb.SelfImprovePreset, len(rec.Presets))
	for i, p := range rec.Presets {
		presets[i] = &pb.SelfImprovePreset{
			Name:              p.Name,
			MaxNodes:          int32(p.MaxNodes),
			MaxComparisons:    int32(p.MaxComparisons),
			ConsistencyTrials: int32(p.ConsistencyTrials),
			MaxCostUsd:        p.MaxCostUSD,
			EstCostUsd:        p.EstCostUSD,
		}
	}
	return ok(&pb.RecommendSelfImproveResponse{
		Target:             rec.Target,
		Mode:               rec.Mode,
		CodingModel:        rec.CodingModel,
		ExpandModel:        rec.ExpandModel,
		JudgeModel:         rec.JudgeModel,
		FrontierJudgeModel: rec.FrontierJudgeModel,
		CodingPriced:       rec.CodingPriced,
		ExpandPriced:       rec.ExpandPriced,
		JudgePriced:        rec.JudgePriced,
		FrontierPriced:     rec.FrontierPriced,
		EstExpandUsd:       rec.EstExpandUSD,
		EstJudgeUsd:        rec.EstJudgeUSD,
		EstEvalUsd:         rec.EstEvalUSD,
		EstTotalUsd:        rec.EstTotalUSD,
		MaxCostUsd:         rec.MaxCostUSD,
		MaxNodes:           int32(rec.MaxNodes),
		MaxComparisons:     int32(rec.MaxComparisons),
		ConsistencyTrials:  int32(rec.ConsistencyTrials),
		Warnings:           rec.Warnings,
		Presets:            presets,
		Command:            rec.Command,
		// Target introspection metadata (Implements: SIFTA-04).
		ArtifactKind:      rec.ArtifactKind,
		DefaultAllowPaths: rec.DefaultAllowPaths,
		EvalSource:        rec.EvalSource,
		RequiresEvalCmd:   rec.RequiresEvalCmd,
	})
}

// StartSelfImprove starts a SIFT run in the daemon's liveSift registry and
// streams progress snapshots and structured events (Implements: SIFTU-01, SIFTU-02).
func (h workspaceService) StartSelfImprove(ctx context.Context, r req[pb.StartSelfImproveRequest], stream *connect.ServerStream[pb.StartSelfImproveResponse]) error {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return err
	}
	l, err := h.s.startSift(ctx, w, api.SelfImproveStartRequest{
		SessionID:   r.Msg.SessionId,
		Target:      r.Msg.Target,
		Mode:        r.Msg.Mode,
		Settings:    siftSettingsFromMsg(r.Msg.Settings),
		AllowPaths:  r.Msg.AllowPaths,
		EasyCmd:     r.Msg.EasyCmd,
		EvalCmd:     r.Msg.EvalCmd,
		ScoreFormat: r.Msg.ScoreFormat,
		Background:  r.Msg.Background,
	})
	if err != nil {
		return err
	}
	if !r.Msg.Background {
		defer l.cancel()
	}
	return l.follow(ctx, true, func(run api.SelfImproveRun, ev *api.SelfImproveEvent, done bool) error {
		return stream.Send(&pb.StartSelfImproveResponse{
			Run:   siftRunMsg(run),
			Done:  done,
			Event: siftEventMsg(ev),
		})
	})
}

// WatchSelfImproveRun attaches to an active daemon-owned SIFT run or streams
// the latest completed checkpoint with done=true (Implements: SIFTU-01, SIFTU-02).
func (h workspaceService) WatchSelfImproveRun(ctx context.Context, r req[pb.WatchSelfImproveRunRequest], stream *connect.ServerStream[pb.WatchSelfImproveRunResponse]) error {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return err
	}
	if l := h.s.liveSift(w.Dir(), r.Msg.RunId); l != nil {
		return l.follow(ctx, false, func(run api.SelfImproveRun, ev *api.SelfImproveEvent, done bool) error {
			return stream.Send(&pb.WatchSelfImproveRunResponse{
				Run:   siftRunMsg(run),
				Done:  done,
				Event: siftEventMsg(ev),
			})
		})
	}
	run, found, err := w.GetSelfImproveRun(ctx, r.Msg.RunId)
	if err != nil {
		return toAPI(err)
	}
	if !found {
		return errUnknownSiftRun(r.Msg.RunId)
	}
	run.Active = false
	ev := defaultTerminalSiftEvent(run)
	run.Progress = ev
	return stream.Send(&pb.WatchSelfImproveRunResponse{
		Run:   siftRunMsg(run),
		Done:  true,
		Event: siftEventMsg(ev),
	})
}

// StopSelfImprove cancels an active daemon-owned SIFT run idempotently and
// returns its persisted stopped snapshot (Implements: SIFTU-03).
func (h workspaceService) StopSelfImprove(ctx context.Context, r req[pb.StopSelfImproveRequest]) (*connect.Response[pb.StopSelfImproveResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if run, stopped, err := h.s.stopSift(ctx, w.Dir(), r.Msg.RunId); err != nil {
		return nil, err
	} else if stopped {
		return ok(&pb.StopSelfImproveResponse{Run: siftRunMsg(run)})
	}
	run, err := w.StopSelfImprove(ctx, r.Msg.RunId)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.StopSelfImproveResponse{Run: siftRunMsg(run)})
}

func (h workspaceService) ListSelfImproveRuns(ctx context.Context, r req[pb.ListSelfImproveRunsRequest]) (*connect.Response[pb.ListSelfImproveRunsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	limit := int(r.Msg.Limit)
	runs, err := w.ListSelfImproveRuns(ctx, limit)
	if err != nil {
		return nil, toAPI(err)
	}
	// Merge active daemon-owned runs with persisted checkpoints (Implements: SIFTU-01).
	runs = withLiveSifts(h.s.liveSifts(w.Dir()), runs)
	if limit > 0 && len(runs) > limit {
		runs = runs[:limit]
	}
	out := make([]*pb.SelfImproveRun, len(runs))
	for i, run := range runs {
		out[i] = siftRunMsg(run)
	}
	return ok(&pb.ListSelfImproveRunsResponse{Runs: out})
}

func (h workspaceService) GetSelfImproveDiff(ctx context.Context, r req[pb.GetSelfImproveDiffRequest]) (*connect.Response[pb.GetSelfImproveDiffResponse], error) {
	d, err := h.siftNodeOp(ctx, r.Msg.Workspace, r.Msg.RunId, int(r.Msg.NodeId), (*workspace).GetSelfImproveDiff)
	if err != nil {
		return nil, err
	}
	return ok(siftDiffMsg(d))
}

func (h workspaceService) ApplySelfImproveNode(ctx context.Context, r req[pb.ApplySelfImproveNodeRequest]) (*connect.Response[pb.ApplySelfImproveNodeResponse], error) {
	d, err := h.siftNodeOp(ctx, r.Msg.Workspace, r.Msg.RunId, int(r.Msg.NodeId), (*workspace).ApplySelfImproveNode)
	if err != nil {
		return nil, err
	}
	return ok(siftApplyDiffMsg(d))
}

// DeleteSelfImproveRun deletes a SIFT run's checkpoint and cleans up its git
// worktrees and candidate branches. Active runs fail with FAILED_PRECONDITION
// unless force=true, in which case the run is stopped and awaited before
// deleting.
func (h workspaceService) DeleteSelfImproveRun(ctx context.Context, r req[pb.DeleteSelfImproveRunRequest]) (*connect.Response[pb.DeleteSelfImproveRunResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	runID := strings.TrimSpace(r.Msg.RunId)
	if runID == "" {
		return nil, invalid(errors.New("run_id is required"))
	}
	if err := sift.ValidateRunID(runID); err != nil {
		return nil, invalid(err)
	}
	var stopped bool
	if l := h.s.liveSift(w.Dir(), runID); l != nil {
		if !r.Msg.Force {
			return nil, apiError(connect.CodeFailedPrecondition, "FAILED_PRECONDITION", fmt.Errorf("SIFT run %q is still active; pass force=true to stop and delete it", runID), "id", runID)
		}
		stopCtx, cancel := context.WithTimeout(ctx, siftForceStopTimeout)
		defer cancel()
		_, wasStopped, err := h.s.stopSift(stopCtx, w.Dir(), runID)
		if err != nil {
			return nil, err
		}
		stopped = wasStopped
	}
	if err := w.DeleteSelfImproveRun(ctx, runID); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errUnknownSiftRun(runID)
		}
		if errors.Is(err, sift.ErrInvalidRunID) {
			return nil, invalid(err)
		}
		return nil, toAPI(err)
	}
	return ok(&pb.DeleteSelfImproveRunResponse{Stopped: stopped})
}

func (h workspaceService) siftNodeOp(ctx context.Context, ws, runID string, nodeID int, op func(*workspace, context.Context, string, int) (api.SelfImproveDiff, error)) (api.SelfImproveDiff, error) {
	w, err := h.s.workspace(ctx, ws)
	if err != nil {
		return api.SelfImproveDiff{}, err
	}
	d, err := op(w, ctx, runID, nodeID)
	if err != nil {
		return api.SelfImproveDiff{}, toAPI(err)
	}
	return d, nil
}

func siftDiffMsg(d api.SelfImproveDiff) *pb.GetSelfImproveDiffResponse {
	return &pb.GetSelfImproveDiffResponse{
		RunId:        d.RunID,
		NodeId:       int32(d.NodeID),
		Branch:       d.Branch,
		Summary:      d.Summary,
		ChangedFiles: d.ChangedFiles,
		Diff:         d.Diff,
	}
}

func siftApplyDiffMsg(d api.SelfImproveDiff) *pb.ApplySelfImproveNodeResponse {
	m := siftDiffMsg(d)
	return &pb.ApplySelfImproveNodeResponse{
		RunId:        m.RunId,
		NodeId:       m.NodeId,
		Branch:       m.Branch,
		Summary:      m.Summary,
		ChangedFiles: m.ChangedFiles,
		Diff:         m.Diff,
	}
}

func siftRunMsg(r api.SelfImproveRun) *pb.SelfImproveRun {
	nodes := make([]*pb.SelfImproveNode, len(r.Nodes))
	for i, n := range r.Nodes {
		nodes[i] = &pb.SelfImproveNode{
			Id:            int32(n.ID),
			ParentId:      int32(n.ParentID),
			Branch:        n.Branch,
			Summary:       n.Summary,
			ChangedFiles:  n.ChangedFiles,
			BtScore:       n.BTScore,
			Accuracy:      n.Accuracy,
			RawAccuracies: n.RawAccuracies,
			EvalDone:      n.EvalDone,
			FailedGate:    n.FailedGate,
			Visits:        int32(n.Visits),
			BtRank:        int32(n.BTRank),
			AccRank:       int32(n.AccRank),
		}
	}
	return &pb.SelfImproveRun{
		RunId:       r.RunID,
		Workspace:   r.Workspace,
		Target:      r.Target,
		Mode:        r.Mode,
		Status:      r.Status,
		StopReason:  r.StopReason,
		Settings:    siftSettingsMsg(r.Settings),
		AllowPaths:  r.AllowPaths,
		BestNodeId:  int32(r.BestNodeID),
		JudgeBestId: int32(r.JudgeBestID),
		Nodes:       nodes,
		Cost: &pb.SelfImproveCost{
			MaxCostUsd:    r.Cost.MaxCostUSD,
			TotalUsd:      r.Cost.TotalUSD,
			ReservedUsd:   r.Cost.ReservedUSD,
			ExpandUsd:     r.Cost.ExpandUSD,
			JudgeUsd:      r.Cost.JudgeUSD,
			EvalUsd:       r.Cost.EvalUSD,
			ExpandCalls:   int32(r.Cost.ExpandCalls),
			JudgeCalls:    int32(r.Cost.JudgeCalls),
			EvalCalls:     int32(r.Cost.EvalCalls),
			UnpricedCalls: int32(r.Cost.UnpricedCalls),
		},
		CreatedAt:  ts(r.CreatedAt),
		UpdatedAt:  ts(r.UpdatedAt),
		Active:     r.Active,
		Background: r.Background,
		Progress:   siftEventMsg(r.Progress),
	}
}

func siftEventMsg(ev *api.SelfImproveEvent) *pb.SelfImproveEvent {
	if ev == nil {
		return nil
	}
	return &pb.SelfImproveEvent{
		Phase:             ev.Phase,
		ActiveNodes:       int32(ev.ActiveNodes),
		ElapsedSeconds:    ev.ElapsedSeconds,
		LatestNodeSummary: ev.LatestNodeSummary,
	}
}

// siDue runs scheduled SIFT self-improvement runs on open workspaces when
// [self_improve] enabled = true and schedule is due (Implements: SIFT-03, SIFT-09).
func (s *Server) siDue() {
	now := time.Now()
	for _, dir := range s.openDirs() {
		s.mu.Lock()
		w := s.workspaces[dir]
		s.mu.Unlock()
		if w == nil {
			continue
		}
		if _, busy := s.upkeep.sift.LoadOrStore(dir, true); busy {
			continue
		}
		if !w.SelfImproveDue(now) {
			s.upkeep.sift.Delete(dir)
			continue
		}
		if !s.goUpkeep(func(ctx context.Context) {
			defer s.upkeep.sift.Delete(dir)
			if err := w.ScheduledSelfImprove(ctx); err != nil && !errors.Is(err, context.Canceled) {
				slog.Warn("scheduled SIFT run", "workspace", dir, "error", err)
			}
		}) {
			s.upkeep.sift.Delete(dir)
		}
	}
}
