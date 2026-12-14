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
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// ListAgents lists the agents the workspace offers, marking the active one
// (WorkspaceService.ListAgents) (on failure, warn is told and it returns nothing).
func (r *Remote) ListAgents() []api.AgentInfo {
	res, err := r.workspaces.ListAgents(context.Background(), connect.NewRequest(&pb.ListAgentsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("listing agents", err)
		return nil
	}
	out := make([]api.AgentInfo, len(res.Msg.Agents))
	for i, a := range res.Msg.Agents {
		out[i] = agent(a)
	}
	return out
}

// ActiveAgent is the agent in use (from ListAgents).
func (r *Remote) ActiveAgent() api.AgentInfo {
	for _, a := range r.ListAgents() {
		if a.Active {
			return a
		}
	}
	return api.AgentInfo{}
}

// SetAgent switches the workspace to the named agent (WorkspaceService.SetAgent).
func (r *Remote) SetAgent(ctx context.Context, name string) (api.AgentInfo, error) {
	res, err := r.workspaces.SetAgent(ctx, connect.NewRequest(&pb.SetAgentRequest{Workspace: r.dir, Name: name}))
	if err != nil {
		return api.AgentInfo{}, fromAPI(err)
	}
	return agent(res.Msg.Agent), nil
}

// Model describes the model in use, and why it's unavailable if it is
// (WorkspaceService.GetModel) (on failure, warn is told and it returns nothing).
func (r *Remote) Model() api.ModelInfo {
	res, err := r.workspaces.GetModel(context.Background(), connect.NewRequest(&pb.GetModelRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("reading the model", err)
		return api.ModelInfo{}
	}
	return api.ModelInfo{Name: res.Msg.Name, Provider: res.Msg.Provider}
}

// SetModel switches the workspace's model to ref ("provider/model" or a
// model); it returns the agent's pin that now overrides it, if any
// (WorkspaceService.SetModel).
func (r *Remote) SetModel(ctx context.Context, ref string) (string, error) {
	res, err := r.workspaces.SetModel(ctx, connect.NewRequest(&pb.SetModelRequest{Workspace: r.dir, Ref: ref}))
	if err != nil {
		return "", fromAPI(err)
	}
	return res.Msg.ActivePin, nil
}

// SetSessionModel moves conversation id to ref from its next turn
// (SessionService.SetSessionModel).
func (r *Remote) SetSessionModel(ctx context.Context, id, ref string) (api.ModelPreview, error) {
	res, err := r.sessions.SetSessionModel(ctx, connect.NewRequest(&pb.SetSessionModelRequest{Workspace: r.dir, SessionId: id, Model: ref}))
	if err != nil {
		return api.ModelPreview{}, fromAPI(err)
	}
	return modelPreview(res.Msg.Preview), nil
}

// SessionOptimizer is conversation id's optimizer settings
// (SessionService.GetSessionOptimizer).
func (r *Remote) SessionOptimizer(ctx context.Context, id string) (api.OptimizerSettings, error) {
	res, err := r.sessions.GetSessionOptimizer(ctx, connect.NewRequest(&pb.GetSessionOptimizerRequest{Workspace: r.dir, SessionId: id}))
	if err != nil {
		return api.OptimizerSettings{}, fromAPI(err)
	}
	return optimizerSettings(res.Msg.Settings), nil
}

// SetSessionOptimizer replaces conversation id's optimizer settings
// (SessionService.SetSessionOptimizer).
func (r *Remote) SetSessionOptimizer(ctx context.Context, id string, o api.OptimizerSettings) (api.OptimizerSettings, error) {
	msg := &pb.OptimizerSettings{Enabled: o.Enabled, Mode: o.Mode, MaxToolTokens: int32(o.MaxToolTokens), StripFiller: o.StripFiller}
	res, err := r.sessions.SetSessionOptimizer(ctx, connect.NewRequest(&pb.SetSessionOptimizerRequest{Workspace: r.dir, SessionId: id, Settings: msg}))
	if err != nil {
		return api.OptimizerSettings{}, fromAPI(err)
	}
	return optimizerSettings(res.Msg.Settings), nil
}

func optimizerSettings(m *pb.OptimizerSettings) api.OptimizerSettings {
	return api.OptimizerSettings{Enabled: m.GetEnabled(), Mode: m.GetMode(), MaxToolTokens: int(m.GetMaxToolTokens()), StripFiller: m.GetStripFiller()}
}

// SessionTiers is conversation id's resolved model tiering settings
// (SessionService.GetSessionTiers; Implements: TIER-10).
func (r *Remote) SessionTiers(ctx context.Context, id string) (api.TierSettings, error) {
	res, err := r.sessions.GetSessionTiers(ctx, connect.NewRequest(&pb.GetSessionTiersRequest{Workspace: r.dir, SessionId: id}))
	if err != nil {
		return api.TierSettings{}, fromAPI(err)
	}
	return tierSettings(res.Msg.Settings), nil
}

// SetSessionTiers replaces conversation id's model tiering settings
// (SessionService.SetSessionTiers; Implements: TIER-10).
func (r *Remote) SetSessionTiers(ctx context.Context, id string, t api.TierSettings) (api.TierSettings, error) {
	msg := &pb.TierSettings{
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
	res, err := r.sessions.SetSessionTiers(ctx, connect.NewRequest(&pb.SetSessionTiersRequest{Workspace: r.dir, SessionId: id, Settings: msg}))
	if err != nil {
		return api.TierSettings{}, fromAPI(err)
	}
	return tierSettings(res.Msg.Settings), nil
}

func tierSettings(m *pb.TierSettings) api.TierSettings {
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

// PreviewSessionModel says what moving conversation id to ref would mean
// (SessionService.PreviewSessionModel).
func (r *Remote) PreviewSessionModel(ctx context.Context, id, ref string) (api.ModelPreview, error) {
	res, err := r.sessions.PreviewSessionModel(ctx, connect.NewRequest(&pb.PreviewSessionModelRequest{Workspace: r.dir, SessionId: id, Model: ref}))
	if err != nil {
		return api.ModelPreview{}, fromAPI(err)
	}
	return modelPreview(res.Msg.Preview), nil
}

// PinModel runs agent on the model ref from now on, and saves the pin in
// the configuration (WorkspaceService.PinModel).
func (r *Remote) PinModel(ctx context.Context, agent, ref string) (api.PinResult, error) {
	res, err := r.workspaces.PinModel(ctx, connect.NewRequest(&pb.PinModelRequest{Workspace: r.dir, Agent: agent, Ref: ref}))
	if err != nil {
		return api.PinResult{}, fromAPI(err)
	}
	return api.PinResult{Agent: res.Msg.Agent, Model: res.Msg.Model, Saved: saved(res.Msg.Saved)}, nil
}

// Unpin returns agent to the workspace's model (WorkspaceService.UnpinModel).
func (r *Remote) Unpin(ctx context.Context, agent string) (api.PinResult, error) {
	res, err := r.workspaces.UnpinModel(ctx, connect.NewRequest(&pb.UnpinModelRequest{Workspace: r.dir, Agent: agent}))
	if err != nil {
		return api.PinResult{}, fromAPI(err)
	}
	return api.PinResult{Agent: res.Msg.Agent, Model: res.Msg.Model, Saved: saved(res.Msg.Saved)}, nil
}

// AllModelSettings returns every model's generation settings from the
// configuration (WorkspaceService.GetModelSettings) (on failure, warn is told and it returns nothing).
func (r *Remote) AllModelSettings() map[string]config.ModelSettings {
	res, err := r.workspaces.GetModelSettings(context.Background(), connect.NewRequest(&pb.GetModelSettingsRequest{Workspace: r.dir}))
	if err != nil {
		r.failed("reading model settings", err)
		return nil
	}
	out := map[string]config.ModelSettings{}
	for name, s := range res.Msg.All {
		out[name] = modelSettings(s)
	}
	return out
}

// ModelSettings returns one model's generation settings, with the global
// ones they fall back to (WorkspaceService.GetModelSettings).
func (r *Remote) ModelSettings(ref string) (api.ModelSettingsInfo, error) {
	res, err := r.workspaces.GetModelSettings(context.Background(), connect.NewRequest(&pb.GetModelSettingsRequest{Workspace: r.dir, Ref: ref}))
	if err != nil {
		return api.ModelSettingsInfo{}, fromAPI(err)
	}
	return modelSettingsInfo(res.Msg.Model), nil
}

// UpdateModelSettings changes a model's generation settings, or with reset
// clears them, and saves them (WorkspaceService.UpdateModelSettings).
func (r *Remote) UpdateModelSettings(ref string, reset bool, changes []api.Setting) (api.ModelSettingsChange, error) {
	req := &pb.UpdateModelSettingsRequest{Workspace: r.dir, Ref: ref, Reset_: reset}
	for _, c := range changes {
		req.Changes = append(req.Changes, &pb.Setting{Key: c.Key, Value: c.Value})
	}
	res, err := r.workspaces.UpdateModelSettings(context.Background(), connect.NewRequest(req))
	if err != nil {
		return api.ModelSettingsChange{}, fromAPI(err)
	}
	return api.ModelSettingsChange{ModelSettingsInfo: modelSettingsInfo(res.Msg.Model), Unsupported: res.Msg.Unsupported, Saved: saved(res.Msg.Saved)}, nil
}

// ListModels is every chat model of every provider the workspace sets up,
// as the service lists them (spec_061_models MOD-01).
func (r *Remote) ListModels(ctx context.Context, refresh bool) (api.ModelList, error) {
	res, err := r.config.ListModels(ctx, connect.NewRequest(&pb.ListModelsRequest{Workspace: r.dir, Refresh: refresh, ChatOnly: true, Menu: true}))
	if err != nil {
		return api.ModelList{}, fromAPI(err)
	}
	out := api.ModelList{DefaultProvider: res.Msg.DefaultProvider, NotSetUp: res.Msg.NotSetUp}
	for _, p := range res.Msg.Providers {
		pm := api.ProviderModels{Provider: p.Provider, Error: p.Error, Note: p.Note}
		for _, m := range p.Models {
			lm := api.ListedModel{ID: m.Id, DisplayName: m.DisplayName, Default: m.IsDefault, HasPrice: m.HasPrice, InputPerMTok: m.InputPerMtok, OutputPerMTok: m.OutputPerMtok}
			if c := m.Capabilities; c != nil {
				lm.Tools, lm.Images, lm.Thinking, lm.Context = c.Tools, c.Images, c.Thinking, int(c.Context)
			}
			pm.Models = append(pm.Models, lm)
		}
		out.Providers = append(out.Providers, pm)
	}
	return out, nil
}
