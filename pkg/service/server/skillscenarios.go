// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/durationpb"
)

// A skill's scenarios and trying it (spec_013_skills SK-111, SK-112).
// Scenarios run through RunEval, as the eval "skill:<name>".

func scenarioMsg(sc skills.Scenario) *pb.SkillScenario {
	return &pb.SkillScenario{Name: sc.Name, Description: sc.Description, Prompt: sc.Prompt, Executes: sc.Executes, ExpectedSkills: sc.ExpectedSkills, Threshold: sc.Threshold, Outcome: sc.Outcome, Path: sc.Path, Problem: sc.Problem}
}

func scenarioOf(m *pb.SkillScenario) skills.Scenario {
	return skills.Scenario{Name: m.GetName(), Description: m.GetDescription(), Prompt: m.GetPrompt(), Executes: m.GetExecutes(), ExpectedSkills: m.GetExpectedSkills(), Threshold: m.GetThreshold(), Outcome: m.GetOutcome()}
}

// scenarioErr maps a scenario call's errors.
func scenarioErr(err error) error {
	switch {
	case errors.Is(err, skills.ErrUnknownScenario):
		return apiError(connect.CodeNotFound, "SCENARIO_NOT_FOUND", err)
	case errors.Is(err, engine.ErrNoPrompt):
		return invalid(err)
	case errors.Is(err, skills.ErrUnknownSkill):
		return skillErr(err)
	}
	return err
}

func (h workspaceService) ListSkillScenarios(ctx context.Context, r req[pb.ListSkillScenariosRequest]) (*connect.Response[pb.ListSkillScenariosResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	list, err := w.SkillScenarios(r.Msg.Skill)
	if err != nil {
		return nil, scenarioErr(err)
	}
	out := &pb.ListSkillScenariosResponse{}
	for _, sc := range list {
		out.Scenarios = append(out.Scenarios, scenarioMsg(sc))
	}
	return ok(out)
}

func (h workspaceService) SaveSkillScenario(ctx context.Context, r req[pb.SaveSkillScenarioRequest]) (*connect.Response[pb.SaveSkillScenarioResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if r.Msg.Scenario == nil {
		return nil, invalid(errors.New("scenario is required"))
	}
	saved, problems, err := w.SaveSkillScenario(r.Msg.Skill, scenarioOf(r.Msg.Scenario), r.Msg.PreviousName)
	if err != nil {
		return nil, scenarioErr(err)
	}
	if len(problems) > 0 {
		return ok(&pb.SaveSkillScenarioResponse{Problems: problems})
	}
	return ok(&pb.SaveSkillScenarioResponse{Scenario: scenarioMsg(saved)})
}

func (h workspaceService) DeleteSkillScenario(ctx context.Context, r req[pb.DeleteSkillScenarioRequest]) (*connect.Response[pb.DeleteSkillScenarioResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.DeleteSkillScenario(r.Msg.Skill, r.Msg.Name); err != nil {
		return nil, scenarioErr(err)
	}
	return ok(&pb.DeleteSkillScenarioResponse{})
}

// DraftSkillScenarios drafts positive-trigger, negative-trigger, and outcome
// scenarios for a skill's .agents/skills/<name>/scenarios/*.md without saving
// them (Implements: SKEV-02).
func (h workspaceService) DraftSkillScenarios(ctx context.Context, r req[pb.DraftSkillScenariosRequest]) (*connect.Response[pb.DraftSkillScenariosResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	existing := make([]skills.Scenario, 0, len(r.Msg.Existing))
	for _, sc := range r.Msg.Existing {
		existing = append(existing, scenarioOf(sc))
	}
	d, err := w.DraftSkillScenarios(ctx, r.Msg.Skill, r.Msg.Request, existing)
	if err != nil {
		return nil, scenarioErr(err)
	}
	out := &pb.DraftSkillScenariosResponse{Problem: d.Problem}
	for _, sc := range d.Scenarios {
		out.Scenarios = append(out.Scenarios, scenarioMsg(sc))
	}
	return ok(out)
}

func (h workspaceService) TrySkill(ctx context.Context, r req[pb.TrySkillRequest]) (*connect.Response[pb.TrySkillResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	t, err := w.TrySkill(ctx, r.Msg.Skill, r.Msg.Agent, r.Msg.Prompt, r.Msg.Force)
	if err != nil {
		return nil, scenarioErr(err)
	}
	return ok(&pb.TrySkillResponse{Agent: t.Agent, Output: t.Output, SkillsUsed: t.SkillsUsed, Triggered: t.Triggered, Forced: t.Forced, Refusals: t.Refusals, CostUsd: t.CostUSD, Duration: durationpb.New(t.Duration)})
}
