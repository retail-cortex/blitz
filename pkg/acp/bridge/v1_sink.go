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

package bridge

import (
	"context"
	"errors"

	acp "github.com/coder/acp-go-sdk"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// v1Sink implements TurnEventSink for an active ACP v1 Prompt call
// (Implements: ACP-05, ACP-06).
type v1Sink struct {
	agent     *v1Agent
	sessionID acp.SessionId
	cwd       string
}

func (s *v1Sink) OnText(ctx context.Context, text string, thought bool) error {
	if thought {
		s.agent.sendUpdate(ctx, s.sessionID, acp.UpdateAgentThoughtText(text))
		return nil
	}
	s.agent.sendUpdate(ctx, s.sessionID, acp.UpdateAgentMessageText(text))
	return nil
}

func (s *v1Sink) OnToolCall(ctx context.Context, ev ToolCallEvent) error {
	kind := inferToolKind(ev.Name)
	title := formatToolTitle(ev.Name, ev.Args)
	locs := extractToolLocations(s.cwd, ev.Args)

	opts := []acp.ToolCallStartOpt{
		acp.WithStartName(ev.Name),
		acp.WithStartKind(kind),
		acp.WithStartStatus(acp.ToolCallStatusInProgress),
	}
	if len(locs) > 0 {
		opts = append(opts, acp.WithStartLocations(locs))
	}
	if len(ev.Args) > 0 {
		opts = append(opts, acp.WithStartRawInput(ev.Args))
	}
	s.agent.sendUpdate(ctx, s.sessionID, acp.StartToolCall(acp.ToolCallId(ev.ID), title, opts...))
	return nil
}

func (s *v1Sink) OnToolResult(ctx context.Context, ev ToolResultEvent) error {
	status := acp.ToolCallStatusCompleted
	if isToolError(ev.Result) {
		status = acp.ToolCallStatusFailed
	}
	opts := []acp.ToolCallUpdateOpt{
		acp.WithUpdateStatus(status),
	}
	if content := extractToolResultContent(s.cwd, ev.Result); len(content) > 0 {
		opts = append(opts, acp.WithUpdateContent(content))
	}
	if len(ev.Result) > 0 {
		opts = append(opts, acp.WithUpdateRawOutput(ev.Result))
	}
	s.agent.sendUpdate(ctx, s.sessionID, acp.UpdateToolCall(acp.ToolCallId(ev.ID), opts...))
	return nil
}

func (s *v1Sink) OnTasks(ctx context.Context, tasks []TaskItem) error {
	entries := make([]acp.PlanEntry, 0, len(tasks))
	for _, t := range tasks {
		entries = append(entries, acp.PlanEntry{
			Content:  t.Content,
			Priority: acp.PlanEntryPriorityMedium,
			Status:   toACPPlanStatus(t.Status),
		})
	}
	s.agent.sendUpdate(ctx, s.sessionID, acp.UpdatePlan(entries...))
	return nil
}

func (s *v1Sink) OnNotice(_ context.Context, ev NoticeEvent) error {
	s.agent.logger.Info("blitz turn notice", "session_id", string(s.sessionID), "text", ev.Text, "error", ev.Error)
	return nil
}

func (s *v1Sink) OnUsage(ctx context.Context, usage TurnUsage) error {
	if usage.ContextUsed == 0 && usage.ContextSize == 0 && usage.CostUSD == 0 {
		return nil
	}
	upd := &acp.SessionUsageUpdate{
		Used: usage.ContextUsed,
		Size: usage.ContextSize,
	}
	if usage.Priced && usage.CostUSD > 0 {
		upd.Cost = &acp.Cost{Amount: usage.CostUSD, Currency: "USD"}
	}
	s.agent.sendUpdate(ctx, s.sessionID, acp.SessionUpdate{UsageUpdate: upd})
	return nil
}

// RequestApproval bridges a blitzd ApprovalRequest to ACP's
// session/request_permission, failing closed (DECISION_DENY) on any error,
// cancellation, or unrecognized outcome (Implements: ACP-06).
func (s *v1Sink) RequestApproval(ctx context.Context, ev ApprovalEvent) (pb.Decision, error) {
	conn := s.agent.connection()
	if conn == nil {
		return pb.Decision_DECISION_DENY, errors.New("no active ACP connection")
	}
	req := buildPermissionRequest(s.sessionID, s.cwd, ev)
	resp, err := conn.RequestPermission(ctx, req)
	if err != nil {
		return pb.Decision_DECISION_DENY, err
	}
	if resp.Outcome.Selected == nil {
		return pb.Decision_DECISION_DENY, nil
	}
	switch string(resp.Outcome.Selected.OptionId) {
	case "allow_once":
		return pb.Decision_DECISION_ONCE, nil
	case "allow_session":
		return pb.Decision_DECISION_SESSION, nil
	case "allow_always":
		return pb.Decision_DECISION_ALWAYS, nil
	default:
		return pb.Decision_DECISION_DENY, nil
	}
}

// AskQuestion bridges a blitzd Question to ACP's elicitation/create when the
// client advertises form elicitation support, and returns cleanly without
// hanging when unsupported (Implements: ACP-06).
func (s *v1Sink) AskQuestion(ctx context.Context, ev QuestionEvent) (string, error) {
	if !s.agent.supportsFormElicitation() {
		return "", nil
	}
	conn := s.agent.connection()
	if conn == nil {
		return "", errors.New("no active ACP connection")
	}
	req := buildElicitationRequest(s.sessionID, ev)
	resp, err := conn.CreateElicitation(ctx, req)
	if err != nil {
		return "", err
	}
	return extractElicitationAnswer(resp), nil
}
