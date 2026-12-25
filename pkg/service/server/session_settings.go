// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/api"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

func (h sessionService) SetSessionModel(ctx context.Context, r req[pb.SetSessionModelRequest]) (*connect.Response[pb.SetSessionModelResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	p, err := w.SetSessionModel(ctx, r.Msg.SessionId, r.Msg.Model)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SetSessionModelResponse{Preview: modelPreviewMsg(p)})
}

func (h sessionService) PreviewSessionModel(ctx context.Context, r req[pb.PreviewSessionModelRequest]) (*connect.Response[pb.PreviewSessionModelResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	p, err := w.PreviewSessionModel(ctx, r.Msg.SessionId, r.Msg.Model)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.PreviewSessionModelResponse{Preview: modelPreviewMsg(p)})
}

func (h sessionService) GetSessionOptimizer(ctx context.Context, r req[pb.GetSessionOptimizerRequest]) (*connect.Response[pb.GetSessionOptimizerResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	o, err := w.SessionOptimizer(ctx, r.Msg.SessionId)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.GetSessionOptimizerResponse{Settings: optimizerMsg(o)})
}

func (h sessionService) SetSessionOptimizer(ctx context.Context, r req[pb.SetSessionOptimizerRequest]) (*connect.Response[pb.SetSessionOptimizerResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	o, err := w.SetSessionOptimizer(ctx, r.Msg.SessionId, optimizerFromMsg(r.Msg.Settings))
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SetSessionOptimizerResponse{Settings: optimizerMsg(o)})
}

// optimizerMsg is o on the wire.
func optimizerMsg(o api.OptimizerSettings) *pb.OptimizerSettings {
	return &pb.OptimizerSettings{Enabled: o.Enabled, Mode: o.Mode, MaxToolTokens: int32(o.MaxToolTokens), StripFiller: o.StripFiller}
}

// optimizerFromMsg is m off the wire (nil: the zero value, off).
func optimizerFromMsg(m *pb.OptimizerSettings) api.OptimizerSettings {
	return api.OptimizerSettings{Enabled: m.GetEnabled(), Mode: m.GetMode(), MaxToolTokens: int(m.GetMaxToolTokens()), StripFiller: m.GetStripFiller()}
}

func (h sessionService) GetSessionTiers(ctx context.Context, r req[pb.GetSessionTiersRequest]) (*connect.Response[pb.GetSessionTiersResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	t, err := w.SessionTiers(ctx, r.Msg.SessionId)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.GetSessionTiersResponse{Settings: tiersMsg(t)})
}

func (h sessionService) SetSessionTiers(ctx context.Context, r req[pb.SetSessionTiersRequest]) (*connect.Response[pb.SetSessionTiersResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	t, err := w.SetSessionTiers(ctx, r.Msg.SessionId, tiersFromMsg(r.Msg.Settings))
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SetSessionTiersResponse{Settings: tiersMsg(t)})
}

// tiersMsg is t on the wire (Implements: TIER-10).
func tiersMsg(t api.TierSettings) *pb.TierSettings {
	return &pb.TierSettings{
		Enabled:               t.Enabled,
		Lightweight:           t.Lightweight,
		Mid:                   t.Mid,
		Frontier:              t.Frontier,
		Escalate:              t.Escalate,
		EscalateAfterFailures: int32(t.EscalateAfterFailures),
		EscalateBudgetPct:     int32(t.EscalateBudgetPct),
		EdgeCompress:          t.EdgeCompress,
		EdgeCompressBytes:     int32(t.EdgeCompressBytes),
		VerifyDiff:            t.VerifyDiff,
		DynamicEffort:         t.DynamicEffort,
	}
}

// tiersFromMsg is m off the wire (nil: the zero value, off).
func tiersFromMsg(m *pb.TierSettings) api.TierSettings {
	return api.TierSettings{
		Enabled:               m.GetEnabled(),
		Lightweight:           m.GetLightweight(),
		Mid:                   m.GetMid(),
		Frontier:              m.GetFrontier(),
		Escalate:              m.GetEscalate(),
		EscalateAfterFailures: int(m.GetEscalateAfterFailures()),
		EscalateBudgetPct:     int(m.GetEscalateBudgetPct()),
		EdgeCompress:          m.GetEdgeCompress(),
		EdgeCompressBytes:     int(m.GetEdgeCompressBytes()),
		VerifyDiff:            m.GetVerifyDiff(),
		DynamicEffort:         m.GetDynamicEffort(),
	}
}

func (h sessionService) GetSessionSelfImprove(ctx context.Context, r req[pb.GetSessionSelfImproveRequest]) (*connect.Response[pb.GetSessionSelfImproveResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	si, err := w.SessionSelfImprove(ctx, r.Msg.SessionId)
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.GetSessionSelfImproveResponse{Settings: siftSettingsMsg(si)})
}

func (h sessionService) SetSessionSelfImprove(ctx context.Context, r req[pb.SetSessionSelfImproveRequest]) (*connect.Response[pb.SetSessionSelfImproveResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	si, err := w.SetSessionSelfImprove(ctx, r.Msg.SessionId, siftSettingsFromMsg(r.Msg.Settings))
	if err != nil {
		return nil, toAPI(err)
	}
	return ok(&pb.SetSessionSelfImproveResponse{Settings: siftSettingsMsg(si)})
}

func siftSettingsMsg(s api.SelfImproveSettings) *pb.SelfImproveSettings {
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

func siftSettingsFromMsg(m *pb.SelfImproveSettings) api.SelfImproveSettings {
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
