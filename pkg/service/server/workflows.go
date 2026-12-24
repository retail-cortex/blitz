// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/flows"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// Studio's workflows (spec_043_workflows).

func workflowMsg(f flows.Flow) *pb.WorkflowFile {
	m := &pb.WorkflowFile{Name: f.Name, Path: f.Path, Description: f.Description, Problem: f.Problem, Mode: f.Mode, SchedulePermissions: flows.SchedulePermissions(f), Triggers: f.Triggers}
	for _, n := range f.Nodes {
		pn := &pb.FlowNode{Id: n.ID, Type: n.Type, Title: n.Title, X: n.Position.X, Y: n.Position.Y, Agent: n.Agent, Skills: n.Skills,
			Instructions: n.Instructions, Rules: n.Rules, Skill: n.Skill, Script: n.ScriptName, Args: n.Args, Path: n.Path, Timeout: n.Timeout}
		for _, fl := range n.Fields {
			pn.Fields = append(pn.Fields, &pb.FlowField{Name: fl.Name, Type: fl.Type, Description: fl.Description})
		}
		if n.Retry != nil {
			pn.RetryAttempts, pn.RetryDelay = int32(n.Retry.Attempts), n.Retry.Delay
		}
		pn.Server, pn.Tool, pn.Url, pn.Method, pn.Body, pn.Connector = n.Server, n.Tool, n.URL, n.Method, n.Body, n.Connector
		pn.ArgumentsJson, pn.JsonBody = jsonText(n.Arguments), jsonText(n.JSON)
		pn.Workflow, pn.ForEach, pn.Concurrency = n.Workflow, n.ForEach, int32(n.Concurrency)
		pn.Wait, pn.Until = n.Wait, n.Until
		pn.Connection, pn.SavedQuery, pn.Sql, pn.Describe, pn.Output = n.Connection, n.SavedQuery, n.SQL, n.Describe, n.Output
		if len(n.Params) > 0 {
			pn.ParamsJson = jsonText(n.Params)
		}
		pn.ChunkRows, pn.MaxRows, pn.MaxBytes = int32(n.ChunkRows), int32(n.MaxRows), int32(n.MaxBytes)
		pn.FailWhenCut, pn.AllowWrites, pn.MaxCost = n.FailWhenCut, n.AllowWrites, n.MaxCost
		if n.Form != nil {
			data, _ := json.MarshalIndent(n.Form, "", "  ")
			pn.FormJson = string(data)
		}
		for _, p := range n.Query {
			pn.Query = append(pn.Query, &pb.FlowPair{Name: p.Name, Value: p.Value})
		}
		for _, p := range n.Headers {
			pn.Headers = append(pn.Headers, &pb.FlowPair{Name: p.Name, Value: p.Value})
		}
		if a := n.Auth; a != nil {
			pn.Auth = &pb.FlowAuth{Type: a.Type, Token: a.Token, Username: a.Username, Password: a.Password, Name: a.Name, Value: a.Value, In: a.In,
				TokenUrl: a.TokenURL, ClientId: a.ClientID, ClientSecret: a.ClientSecret, Scopes: a.Scopes, Audience: a.Audience}
		}
		m.Nodes = append(m.Nodes, pn)
	}
	for _, e := range f.Edges {
		m.Edges = append(m.Edges, &pb.FlowEdge{From: e.From, To: e.To, When: e.When, If: e.If, Default: e.Default, Error: e.Error, Label: e.Label})
	}
	return m
}

// jsonText is v as JSON text ("" for nothing).
func jsonText(v any) string {
	if v == nil {
		return ""
	}
	if m, ok := v.(map[string]any); ok && len(m) == 0 {
		return ""
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return ""
	}
	return string(data)
}

// workflowOf is a workflow from the canvas, or what's wrong with its JSON.
func workflowOf(m *pb.WorkflowFile) (flows.Flow, []string) {
	f := flows.Flow{Name: m.GetName(), Description: m.GetDescription(), Mode: m.GetMode(), Triggers: m.GetTriggers()}
	var probs []string
	for _, n := range m.GetNodes() {
		fn, nodeProbs := flowNodeOf(n)
		probs = append(probs, nodeProbs...)
		f.Nodes = append(f.Nodes, fn)
	}
	for _, e := range m.GetEdges() {
		f.Edges = append(f.Edges, flows.Edge{From: e.GetFrom(), To: e.GetTo(), When: e.GetWhen(), If: e.GetIf(), Default: e.GetDefault(), Error: e.GetError(), Label: e.GetLabel()})
	}
	return f, probs
}

func flowNodeOf(n *pb.FlowNode) (flows.Node, []string) {
	fn := flows.Node{ID: n.GetId(), Type: n.GetType(), Title: n.GetTitle(), Position: flows.Position{X: n.GetX(), Y: n.GetY()}, Agent: n.GetAgent(), Skills: n.GetSkills(),
		Instructions: n.GetInstructions(), Rules: n.GetRules(), Skill: n.GetSkill(), ScriptName: n.GetScript(), Args: n.GetArgs(), Path: n.GetPath(), Timeout: n.GetTimeout()}
	for _, fl := range n.GetFields() {
		fn.Fields = append(fn.Fields, flows.Field{Name: fl.GetName(), Type: fl.GetType(), Description: fl.GetDescription()})
	}
	if n.GetRetryAttempts() > 1 {
		fn.Retry = &flows.Retry{Attempts: int(n.GetRetryAttempts()), Delay: n.GetRetryDelay()}
	}
	fn.Server, fn.Tool, fn.URL, fn.Method, fn.Body, fn.Connector = n.GetServer(), n.GetTool(), n.GetUrl(), n.GetMethod(), n.GetBody(), n.GetConnector()
	fn.Workflow, fn.ForEach, fn.Concurrency = n.GetWorkflow(), n.GetForEach(), int(n.GetConcurrency())
	fn.Wait, fn.Until = n.GetWait(), n.GetUntil()
	fn.Connection, fn.SavedQuery, fn.SQL, fn.Describe, fn.Output = n.GetConnection(), n.GetSavedQuery(), n.GetSql(), n.GetDescribe(), n.GetOutput()
	fn.ChunkRows, fn.MaxRows, fn.MaxBytes = int(n.GetChunkRows()), int(n.GetMaxRows()), int(n.GetMaxBytes())
	fn.FailWhenCut, fn.AllowWrites, fn.MaxCost = n.GetFailWhenCut(), n.GetAllowWrites(), n.GetMaxCost()
	probs := decodeFlowNodeJSON(n, &fn)
	for _, p := range n.GetQuery() {
		fn.Query = append(fn.Query, flows.Pair{Name: p.GetName(), Value: p.GetValue()})
	}
	for _, p := range n.GetHeaders() {
		fn.Headers = append(fn.Headers, flows.Pair{Name: p.GetName(), Value: p.GetValue()})
	}
	if a := n.GetAuth(); a != nil && a.GetType() != "" {
		fn.Auth = &flows.Auth{Type: a.GetType(), Token: a.GetToken(), Username: a.GetUsername(), Password: a.GetPassword(), Name: a.GetName(), Value: a.GetValue(), In: a.GetIn(),
			TokenURL: a.GetTokenUrl(), ClientID: a.GetClientId(), ClientSecret: a.GetClientSecret(), Scopes: a.GetScopes(), Audience: a.GetAudience()}
	}
	return fn, probs
}

func decodeFlowNodeJSON(n *pb.FlowNode, fn *flows.Node) []string {
	var probs []string
	if msg := unmarshalFlowJSON(n.GetId(), n.GetParamsJson(), "the parameters aren't a JSON array", &fn.Params); msg != "" {
		probs = append(probs, msg)
	}
	if s := strings.TrimSpace(n.GetFormJson()); s != "" {
		fn.Form = &flows.Form{}
		if err := json.Unmarshal([]byte(s), fn.Form); err != nil {
			probs = append(probs, fmt.Sprintf("step %s: the form isn't A2UI JSON: %v", n.GetId(), err))
		}
	}
	if msg := unmarshalFlowJSON(n.GetId(), n.GetArgumentsJson(), "the arguments aren't a JSON object", &fn.Arguments); msg != "" {
		probs = append(probs, msg)
	}
	if msg := unmarshalFlowJSON(n.GetId(), n.GetJsonBody(), "the JSON body isn't JSON", &fn.JSON); msg != "" {
		probs = append(probs, msg)
	}
	return probs
}

func unmarshalFlowJSON(stepID, raw, label string, dst any) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if err := json.Unmarshal([]byte(s), dst); err != nil {
		return fmt.Sprintf("step %s: %s: %v", stepID, label, err)
	}
	return ""
}

func (h workspaceService) ListWorkflows(ctx context.Context, r req[pb.ListWorkflowsRequest]) (*connect.Response[pb.ListWorkflowsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	out := &pb.ListWorkflowsResponse{Dir: w.ProjectWorkflowsDir()}
	for _, f := range w.Workflows() {
		out.Workflows = append(out.Workflows, workflowMsg(f))
	}
	return ok(out)
}

func (h workspaceService) SaveWorkflow(ctx context.Context, r req[pb.SaveWorkflowRequest]) (*connect.Response[pb.SaveWorkflowResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if r.Msg.Workflow == nil {
		return nil, invalid(errors.New("workflow is required"))
	}
	f, bad := workflowOf(r.Msg.Workflow)
	if len(bad) > 0 {
		return ok(&pb.SaveWorkflowResponse{Problems: bad})
	}
	saved, problems, err := w.SaveWorkflow(f, r.Msg.PreviousName)
	if errors.Is(err, flows.ErrUnknown) {
		return nil, apiError(connect.CodeNotFound, "WORKFLOW_NOT_FOUND", err)
	} else if err != nil {
		return nil, err
	}
	if len(problems) > 0 {
		return ok(&pb.SaveWorkflowResponse{Problems: problems})
	}
	return ok(&pb.SaveWorkflowResponse{Workflow: workflowMsg(saved)})
}

func (h workspaceService) DeleteWorkflow(ctx context.Context, r req[pb.DeleteWorkflowRequest]) (*connect.Response[pb.DeleteWorkflowResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.DeleteWorkflow(r.Msg.Name); err != nil {
		return nil, apiError(connect.CodeNotFound, "WORKFLOW_NOT_FOUND", err)
	}
	return ok(&pb.DeleteWorkflowResponse{})
}

// RunGitHook runs the workflows that run on a git hook (spec_043 WF-32),
// for `blitz hook run`: UNKNOWN_HOOK for an event none can run on.
func (h workspaceService) RunGitHook(ctx context.Context, r req[pb.RunGitHookRequest]) (*connect.Response[pb.RunGitHookResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	results, err := w.RunGitHook(ctx, r.Msg.Event, r.Msg.Input)
	if errors.Is(err, engine.ErrUnknownHook) {
		return nil, apiError(connect.CodeInvalidArgument, "UNKNOWN_HOOK", err, "event", r.Msg.Event)
	}
	if err != nil {
		return nil, err
	}
	out := &pb.RunGitHookResponse{}
	for _, x := range results {
		out.Results = append(out.Results, &pb.HookResult{Workflow: x.Workflow, Version: x.Version, Passed: x.Passed, Output: x.Output, Error: x.Error})
	}
	return ok(out)
}

// ValidateAssets checks the workspace's assets (spec_065 PK-14).
func (h workspaceService) ValidateAssets(ctx context.Context, r req[pb.ValidateAssetsRequest]) (*connect.Response[pb.ValidateAssetsResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	found, _ := w.ValidateAssets(ctx) // the engine's checks report, never fail
	out := &pb.ValidateAssetsResponse{}
	for _, f := range found {
		out.Findings = append(out.Findings, &pb.AssetFinding{Asset: f.Key, Problems: f.Problems, Warnings: f.Warnings})
	}
	return ok(out)
}
