// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"time"

	"github.com/retail-cortex/blitz/pkg/api"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/images"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Conversions from internal/app's types to the API's messages.

func timestamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func sessionMsg(s api.SessionInfo) *pb.SessionInfo {
	out := &pb.SessionInfo{
		Id: s.ID, Title: s.Title, Agent: s.Agent, Workspace: s.Workspace, Snapshot: s.Snapshot, From: s.From,
		MovedFrom: s.MovedFrom, MovedAt: int32(s.MovedAt), Origin: s.Origin, Model: s.Model,
		Worktree: s.Worktree, WorktreePath: s.WorktreePath, WorktreeBranch: s.WorktreeBranch,
		PrNumber: int32(s.PRNumber), WatchPr: s.WatchPR,
		Pinned: s.Pinned, Lifecycle: s.Lifecycle, SnoozeUntil: timestamp(s.SnoozeUntil),
		MessageCount: int32(s.MessageCount), Created: timestamp(s.Created), Updated: timestamp(s.Updated),
	}
	for _, m := range s.Messages {
		out.Messages = append(out.Messages, &pb.Message{Role: m.Role, Text: m.Text, Time: timestamp(m.Time), Kind: m.Kind})
	}
	for _, sk := range s.Skills {
		out.Skills = append(out.Skills, &pb.SkillUsageSummary{
			Name: sk.Name, SkillType: int32(sk.Type), AppliedType: int32(sk.AppliedType),
			Activations: int32(sk.Activations), RefsRead: int32(sk.RefsRead),
			ScriptsRun: int32(sk.ScriptsRun), Failures: int32(sk.Failures), Meta: sk.Meta,
		})
	}
	return out
}

func modelPreviewMsg(p api.ModelPreview) *pb.ModelPreview {
	return &pb.ModelPreview{
		Model: p.Model, Tokens: p.Tokens, CostUsd: p.CostUSD, Priced: p.Priced,
		Compacts: p.Compacts, Unseen: p.Unseen, NoTools: p.NoTools, ActivePin: p.ActivePin,
	}
}

func sessionMsgs(list []api.SessionInfo) []*pb.SessionInfo {
	out := make([]*pb.SessionInfo, len(list))
	for i, s := range list {
		out[i] = sessionMsg(s)
	}
	return out
}

func usageMsg(u api.Usage) *pb.Usage {
	return &pb.Usage{
		Calls: int32(u.Calls), Input: u.Input, Cached: u.Cached, CacheWrite: u.CacheWrite, Output: u.Output,
		LastPrompt: u.LastPrompt, CostUsd: u.CostUSD, Priced: u.Priced,
		SearchQueries: int32(u.SearchQueries), SearchCostUsd: u.SearchCostUSD,
		Reasoning: u.Reasoning, Unpriced: int32(u.Unpriced),
	}
}

func usageGroupsMsg(gs []api.Group) []*pb.UsageGroup {
	out := make([]*pb.UsageGroup, len(gs))
	for i, g := range gs {
		out[i] = &pb.UsageGroup{Name: g.Name, Usage: usageMsg(g.Usage)}
	}
	return out
}

func usageCallMsg(c api.Call) *pb.UsageCall {
	m := &pb.UsageCall{Api: c.API, Provider: c.Provider, Model: c.Model, Purpose: c.Purpose, Task: c.Task, Usage: usageMsg(c.Usage)}
	if !c.Time.IsZero() {
		m.Time = timestamppb.New(c.Time)
	}
	if p := c.Price; p != nil {
		m.Price = &pb.Price{Input: p.Input, CachedInput: p.CachedInput, CacheWrite: p.CacheWrite, Output: p.Output}
	}
	return m
}

func savedMsg(s api.Saved) *pb.Saved {
	out := &pb.Saved{Path: s.Path}
	if s.Err != nil {
		out.Error = s.Err.Error()
	}
	return out
}

func agentMsg(a api.AgentInfo) *pb.AgentInfo {
	return &pb.AgentInfo{Name: a.Name, DisplayName: a.DisplayName, Description: a.Description, Active: a.Active, PinnedModel: a.PinnedModel, OrgLock: a.OrgLock}
}

func modelSettingsMsg(s config.ModelSettings) *pb.ModelSettings {
	out := &pb.ModelSettings{Temperature: s.Temperature, TopP: s.TopP}
	if s.MaxTokens != nil {
		v := int32(*s.MaxTokens)
		out.MaxTokens = &v
	}
	if s.Seed != nil {
		v := int32(*s.Seed)
		out.Seed = &v
	}
	out.ReasoningEffort = s.ReasoningEffort
	if s.ThinkingBudget != nil {
		v := int32(*s.ThinkingBudget)
		out.ThinkingBudget = &v
	}
	return out
}

func modelSettingsInfoMsg(i api.ModelSettingsInfo) *pb.ModelSettingsInfo {
	return &pb.ModelSettingsInfo{
		Model: i.Model, Provider: i.Provider, Settings: modelSettingsMsg(i.Settings),
		GlobalTemperature: i.GlobalTemperature, GlobalMaxTokens: int32(i.GlobalMaxTokens),
	}
}

func skillMsg(s api.SkillInfo) *pb.SkillInfo {
	out := &pb.SkillInfo{
		Name: s.Name, Description: s.Description, Version: s.Version, License: s.License, Category: s.Category,
		Compatibility: s.Compatibility, Tags: s.Tags, Hash: s.Hash, Tier: s.Tier, Bypass: s.Bypass,
		Network: s.Network, NeedsNetwork: s.NeedsNetwork, Env: s.Env, Withheld: s.Withheld, Blocked: s.Blocked,
		Dir: s.Dir, Kind: s.Kind, Agents: s.Agents, Members: s.Members, References: s.References, Project: s.Project, PackageFiles: s.PackageFiles, NeedsReview: s.NeedsReview,
		Triggers: s.Triggers, Scenarios: int32(s.Scenarios), IgnoredFrontmatter: s.IgnoredFrontmatter, // Implements: SK-10a, SK-100
	}
	for _, t := range s.Tools {
		out.Tools = append(out.Tools, &pb.SkillTool{Name: t.Name, Scopes: t.Scopes, Why: t.Why})
	}
	for _, sc := range s.Scripts {
		out.Scripts = append(out.Scripts, &pb.SkillScript{
			Name: sc.Name, Language: sc.Language, Source: sc.Source, Timeout: durationpb.New(sc.Timeout),
			Deps: sc.Deps, Allowed: sc.Allowed, Reasons: sc.Reasons, Found: sc.Found,
		})
	}
	return out
}

func skillMsgs(list []api.SkillInfo) []*pb.SkillInfo {
	out := make([]*pb.SkillInfo, len(list))
	for i, s := range list {
		out[i] = skillMsg(s)
	}
	return out
}

// acceptedMediaMsg is what a model takes, with each type's extensions.
func acceptedMediaMsg(list []runtime.Accept) []*pb.AcceptedMedia {
	var out []*pb.AcceptedMedia
	for _, a := range list {
		m := &pb.AcceptedMedia{Kind: string(a.Kind), MimeTypes: a.MIMEs, MaxBytes: a.MaxBytes}
		for _, mime := range a.MIMEs {
			if t, ok := images.MediaOf(mime); ok {
				m.Extensions = append(m.Extensions, t.Exts...)
			}
		}
		out = append(out, m)
	}
	return out
}

func imageMsg(img *images.Image) *pb.Image {
	if img == nil {
		return nil
	}
	return &pb.Image{
		Id: img.SHA256, Name: img.Name, MimeType: img.MIME, Width: int32(img.Width), Height: int32(img.Height),
		Size: int64(max(len(img.Data), img.Size)), Resized: img.Resized, Pages: int32(img.Pages),
		Kind: string(img.Kind), Seconds: img.Seconds,
	}
}

func approvalMsg(a api.Approval) *pb.Approval {
	return &pb.Approval{Key: a.Key, Kind: a.Kind, Subject: a.Subject, Dir: a.Dir, Always: a.Always, Added: timestamp(a.Added)}
}

// structMsg converts tool arguments or results; values JSON can't carry
// are dropped rather than failing the event.
func structMsg(m map[string]any) *structpb.Struct {
	if m == nil {
		return nil
	}
	s, err := structpb.NewStruct(m)
	if err != nil {
		return nil
	}
	return s
}

func eventMsg(e api.Event) *pb.TurnEvent {
	out := &pb.TurnEvent{Author: e.Author}
	if !setCoreEventKind(out, e) {
		setMetaEventKind(out, e)
	}
	return out
}

func setCoreEventKind(out *pb.TurnEvent, e api.Event) bool {
	switch {
	case e.Text != nil:
		out.Kind = &pb.TurnEvent_Text{Text: &pb.Text{Text: e.Text.Text, Partial: e.Text.Partial, Repeat: e.Text.Repeat, Thought: e.Text.Thought}}
	case e.ToolCall != nil:
		out.Kind = &pb.TurnEvent_ToolCall{ToolCall: &pb.ToolCall{Id: e.ToolCall.ID, Name: e.ToolCall.Name, Args: structMsg(e.ToolCall.Args), Partial: e.ToolCall.Partial}}
	case e.ToolResult != nil:
		out.Kind = &pb.TurnEvent_ToolResult{ToolResult: &pb.ToolResult{Id: e.ToolResult.ID, Name: e.ToolResult.Name, Result: structMsg(e.ToolResult.Result)}}
	case e.Tasks != nil:
		tasks := &pb.Tasks{}
		for _, t := range e.Tasks {
			tasks.Items = append(tasks.Items, &pb.Task{Content: t.Content, Status: t.Status})
		}
		out.Kind = &pb.TurnEvent_Tasks{Tasks: tasks}
	case e.File != nil:
		f := e.File
		out.Kind = &pb.TurnEvent_ModelFile{ModelFile: &pb.ModelFile{Uri: f.URI, Name: f.Name, MimeType: f.MIME, Path: f.Path, Size: f.Size}}
	default:
		return false
	}
	return true
}

func setMetaEventKind(out *pb.TurnEvent, e api.Event) {
	switch {
	case e.Reflect != nil:
		out.Kind = &pb.TurnEvent_ReflectDue{ReflectDue: &pb.ReflectDue{Patterns: int32(e.Reflect.Patterns), Score: int32(e.Reflect.Score)}}
	case e.SelfImprove != nil:
		si := e.SelfImprove
		out.Kind = &pb.TurnEvent_SelfImproveDue{SelfImproveDue: &pb.SelfImproveDue{
			Target: si.Target, Reason: si.Reason, Patterns: int32(si.Patterns),
			CodingModel: si.CodingModel, ExpandModel: si.ExpandModel, JudgeModel: si.JudgeModel,
			EstCostUsd: si.EstCostUSD, MaxCostUsd: si.MaxCostUSD, Command: si.Command,
		}}
	case len(e.Citations) > 0:
		cites := &pb.Citations{}
		for _, c := range e.Citations {
			cites.Items = append(cites.Items, &pb.Citation{Title: c.Title, Url: c.URL, Text: c.Text})
		}
		out.Kind = &pb.TurnEvent_Citations{Citations: cites}
	case e.Notice != nil:
		out.Kind = &pb.TurnEvent_Notice{Notice: &pb.Notice{Text: e.Notice.Text, Error: e.Notice.Error, Transient: e.Notice.Transient}}
	case e.Step != nil:
		s := e.Step
		out.Kind = &pb.TurnEvent_FlowStep{FlowStep: &pb.FlowStep{Workflow: s.Workflow, Id: s.ID, Title: s.Title, Type: s.Type, Index: int32(s.Index), Count: int32(s.Count), Status: s.Status, Output: s.Output, Error: s.Error, Run: s.Run}}
	}
}

func actionKind(k api.ActionKind) pb.ActionKind {
	switch k {
	case api.ActionCommand:
		return pb.ActionKind_ACTION_KIND_COMMAND
	case api.ActionWrite:
		return pb.ActionKind_ACTION_KIND_WRITE
	case api.ActionDelete:
		return pb.ActionKind_ACTION_KIND_DELETE
	case api.ActionNetwork:
		return pb.ActionKind_ACTION_KIND_NETWORK
	case api.ActionMCP:
		return pb.ActionKind_ACTION_KIND_MCP
	}
	return pb.ActionKind_ACTION_KIND_UNSPECIFIED
}

func decision(d pb.Decision) api.Decision {
	switch d {
	case pb.Decision_DECISION_ONCE:
		return api.DecisionOnce
	case pb.Decision_DECISION_SESSION:
		return api.DecisionSession
	case pb.Decision_DECISION_ALWAYS:
		return api.DecisionAlways
	}
	return api.DecisionDeny
}

func processMsg(p api.ProcessInfo) *pb.Process {
	return &pb.Process{
		Id: int32(p.ID), Command: p.Command, Running: p.Running, ExitCode: int32(p.ExitCode), RuntimeMs: p.RuntimeMs,
		SessionId: p.Session, CpuPercent: p.CPUPercent, MemoryBytes: p.MemoryBytes, Measured: p.Measured, Flags: p.Flags, IdleMs: p.IdleMs,
	}
}

func projectMsg(p api.ProjectSettings) *pb.ProjectSettings {
	list := func(in []api.ProjectItem) []*pb.ProjectItem {
		out := make([]*pb.ProjectItem, len(in))
		for i, it := range in {
			out[i] = &pb.ProjectItem{File: it.File, Kind: it.Kind, Key: it.Key, Value: it.Value, Reason: it.Reason}
		}
		return out
	}
	return &pb.ProjectSettings{
		Files: p.Files, State: p.State, Hash: p.Hash, Loaded: p.Loaded,
		Applied: list(p.Applied), Pending: list(p.Pending), Ignored: list(p.Ignored), Problems: p.Problems,
	}
}

func taskMsg(t api.TaskInfo) *pb.BackgroundTask {
	m := &pb.BackgroundTask{
		Id: t.ID, Agent: t.Agent, Prompt: t.Prompt, SessionId: t.Session, State: t.State,
		Started: timestamppb.New(t.Started), Result: t.Result, Error: t.Error, Usage: usageMsg(t.Usage),
		Worktree: t.Worktree, Branch: t.Branch,
	}
	if !t.Ended.IsZero() {
		m.Ended = timestamppb.New(t.Ended)
	}
	return m
}

// approvalRequestMsg is an approval request as the API's, asked as id.
func approvalRequestMsg(id string, req api.ApprovalRequest) *pb.ApprovalRequest {
	return &pb.ApprovalRequest{RequestId: id, Tool: req.Tool, Kind: actionKind(req.Kind), Detail: req.Detail, Diff: req.Diff, ScopeLabel: req.KeyLabel,
		Key: req.Key, Targets: req.Targets, MustAsk: req.MustAsk, ReviewerDenied: req.ReviewerDenied}
}

// contextBlocks is what the user added to a turn from elsewhere.
func contextBlocks(list []*pb.ContextBlock) []api.ContextBlock {
	var out []api.ContextBlock
	for _, c := range list {
		if c == nil {
			continue
		}
		out = append(out, api.ContextBlock{Kind: c.Kind, URL: c.Url, Title: c.Title, HTML: c.Html, Text: c.Text, Connection: c.Connection, Statement: c.Statement})
	}
	return out
}

// taskRequestMsg is a task's approval request or question, as a turn's
// are, with who asks.
func taskRequestMsg(r api.TaskRequest) *pb.TaskEvent {
	if a := r.Approval; a != nil {
		m := approvalRequestMsg(r.ID, *a)
		m.Agent, m.TaskId = r.Agent, r.TaskID
		return &pb.TaskEvent{Kind: &pb.TaskEvent_ApprovalRequest{ApprovalRequest: m}}
	}
	return &pb.TaskEvent{Kind: &pb.TaskEvent_Question{Question: &pb.Question{RequestId: r.ID, Question: r.Question, Options: r.Options, Agent: r.Agent, TaskId: r.TaskID, MultiSelect: r.MultiSelect, Choices: choiceMsgs(r.Choices), Order: r.Order, Secret: r.Secret}}}
}

func taskEventMsg(ev api.SessionEvent) *pb.TaskEvent {
	switch {
	case ev.Task != nil:
		return &pb.TaskEvent{Kind: &pb.TaskEvent_Task{Task: taskMsg(*ev.Task)}}
	case ev.Request != nil:
		return taskRequestMsg(*ev.Request)
	}
	return &pb.TaskEvent{Kind: &pb.TaskEvent_Resolved{Resolved: ev.Resolved}}
}

// choiceMsgs are a question's explained options for the API (APR-40b).
func choiceMsgs(list []api.Choice) []*pb.QuestionChoice {
	var out []*pb.QuestionChoice
	for _, c := range list {
		out = append(out, &pb.QuestionChoice{Label: c.Label, Summary: c.Summary, Details: c.Details, Why: c.Why})
	}
	return out
}

// reasoningMsg is a session's turns and its reasoning graph
// (spec_066_reasoning).
func reasoningMsg(r api.Reasoning) *pb.GetReasoningResponse {
	out := &pb.GetReasoningResponse{
		Turn:    int32(r.Turn),
		Cut:     r.Cut,
		Global:  r.Global,
		Routing: reasoningRoutingMsg(r.Routing),
	}
	for _, t := range r.Turns {
		out.Turns = append(out.Turns, &pb.ReasoningTurn{
			Index: int32(t.Index), Prompt: t.Prompt, Start: timestamp(t.Start),
			Calls: int32(t.Calls), Thoughts: int32(t.Thoughts), Usage: usageMsg(t.Usage),
			Skills: int32(t.Skills), SkillNames: t.SkillNames, Tiers: t.Tiers,
		})
	}
	for _, n := range r.Nodes {
		m := &pb.ReasoningNode{
			Id: n.ID, Parent: n.Parent, Kind: n.Kind, TurnIndex: int32(n.TurnIndex),
			Title: n.Title, Text: n.Text, Author: n.Author,
			Provider: n.Provider, Model: n.Model, Tool: n.Tool, Args: structMsg(n.Args), Result: structMsg(n.Result),
			Status: n.Status, Start: timestamp(n.Start), DurationMs: n.Duration.Milliseconds(), Hidden: n.Hidden,
			SkillName: n.SkillName, SkillType: int32(n.SkillType), SkillAppliedType: int32(n.SkillAppliedType),
			SkillAction: n.SkillAction, SkillMeta: n.SkillMeta,
			RefsAvailable: int32(n.RefsAvailable), RefsRead: int32(n.RefsRead),
			ScriptsAvailable: int32(n.ScriptsAvailable), ScriptsRun: int32(n.ScriptsRun),
			Tier: n.Tier, Effort: n.Effort, Escalated: n.Escalated, RoutingNote: n.RoutingNote,
		}
		if n.Usage != nil {
			m.Usage = usageMsg(*n.Usage)
		}
		out.Nodes = append(out.Nodes, m)
	}
	for _, sk := range r.Skills {
		var turns []int32
		for _, t := range sk.Turns {
			turns = append(turns, int32(t))
		}
		out.Skills = append(out.Skills, &pb.ReasoningSkillSummary{
			Name: sk.Name, SkillType: int32(sk.SkillType), AppliedType: int32(sk.AppliedType),
			Meta: sk.Meta, Activations: int32(sk.Activations), Mentions: int32(sk.Mentions),
			Commands: int32(sk.Commands), RefsAvailable: int32(sk.RefsAvailable), RefsRead: int32(sk.RefsRead),
			ScriptsAvailable: int32(sk.ScriptsAvailable), ScriptsRun: int32(sk.ScriptsRun),
			Failures: int32(sk.Failures), Agents: sk.Agents, Turns: turns,
			CallsAfter: int32(sk.CallsAfter), FailuresAfter: int32(sk.FailuresAfter),
			CostAfterUsd: sk.CostAfterUSD,
		})
	}
	return out
}

func reasoningRoutingMsg(rt api.ReasoningRoutingSummary) *pb.ReasoningRoutingSummary {
	out := &pb.ReasoningRoutingSummary{
		Escalations:        int32(rt.Escalations),
		Fallbacks:          int32(rt.Fallbacks),
		DynamicEffortCalls: int32(rt.DynamicEffortCalls),
	}
	for _, tu := range rt.ByTier {
		out.ByTier = append(out.ByTier, &pb.TierUsage{Tier: tu.Tier, Usage: usageMsg(tu.Usage)})
	}
	return out
}
