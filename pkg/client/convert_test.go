// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A notice from the service reaches the front end as api.Event.Notice.
func TestNoticeFromTheService(t *testing.T) {
	got, ok := event(&pb.TurnEvent{Kind: &pb.TurnEvent_Notice{Notice: &pb.Notice{Text: "Couldn't save this message", Error: true}}})
	require.True(t, ok)
	assert.Equal(t, &api.Notice{Text: "Couldn't save this message", Error: true}, got.Notice)
}

// The chat's suggestion to reflect reaches the front end as api.Event.Reflect.
func TestReflectDueFromTheService(t *testing.T) {
	got, ok := event(&pb.TurnEvent{Kind: &pb.TurnEvent_ReflectDue{ReflectDue: &pb.ReflectDue{Patterns: 6, Score: 8}}})
	require.True(t, ok)
	assert.Equal(t, &api.ReflectDue{Patterns: 6, Score: 8}, got.Reflect)
}

// An answer's sources reach the front end as api.Event.Citations (spec_056 CA-84).
func TestCitationsFromTheService(t *testing.T) {
	got, ok := event(&pb.TurnEvent{Kind: &pb.TurnEvent_Citations{Citations: &pb.Citations{Items: []*pb.Citation{{Title: "Blitz", Url: "https://b", Text: "an agent"}}}}})
	require.True(t, ok)
	assert.Equal(t, []api.Citation{{Title: "Blitz", URL: "https://b", Text: "an agent"}}, got.Citations)
}

// Each typed error the service reports comes back as api's error, with
// its data; an unknown reason keeps the service's message.
func TestErrorsFromTheService(t *testing.T) {
	for reason, check := range map[string]func(*testing.T, error){
		"UNKNOWN_AGENT": func(t *testing.T, err error) {
			var e *api.UnknownAgentError
			require.ErrorAs(t, err, &e)
			assert.Equal(t, "v", e.Name)
		},
		"RESUME_FAILED": func(t *testing.T, err error) {
			var e *api.ResumeError
			assert.ErrorAs(t, err, &e)
		},
		"UNKNOWN_SETTING": func(t *testing.T, err error) {
			var e *api.UnknownSettingError
			require.ErrorAs(t, err, &e)
			assert.Equal(t, "v", e.Key)
		},
		"PROMPT_BLOCKED": func(t *testing.T, err error) {
			var e *api.BlockedError
			require.ErrorAs(t, err, &e)
			assert.Equal(t, "v", e.Reason)
		},
		"UNKNOWN_RUN": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrUnknownRun)
			assert.EqualError(t, err, "the message", "the service's message")
		},
		"WORKER_EXISTS": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrWorkerExists)
		},
		"OUTPUT_LIMIT": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrOutputLimit)
		},
		"NO_EMBEDDINGS": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrNoEmbeddings)
		},
		"APPROVALS_STILL_SAVED": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrApprovalsStillSaved)
			assert.EqualError(t, err, "the message")
		},
		"SANDBOX_UNAVAILABLE": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrSandboxUnavailable)
		},
		"WORKER_INVALID": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrWorkerInvalid)
			assert.EqualError(t, err, "the message", "the service's message, with the problems")
		},
		// N26 api-client-config#9: reasons the service sends that had no sentinel.
		"SESSION_OPEN": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrSessionOpen)
		},
		"SESSION_NOT_FOUND": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrSessionNotFound)
		},
		"UNSUPPORTED_MEDIA": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, api.ErrUnsupportedMedia)
		},
		"MANAGED": func(t *testing.T, err error) {
			assert.ErrorIs(t, err, config.ErrManaged)
		},
		"SOMETHING_NEW": func(t *testing.T, err error) {
			assert.EqualError(t, err, "the message")
		},
	} {
		t.Run(reason, func(t *testing.T) {
			err := errorFromInfo(&pb.ErrorInfo{Reason: reason, Message: "the message", Metadata: map[string]string{"name": "v", "key": "v", "reason": "v"}})
			check(t, err)
		})
	}
	assert.NoError(t, errorFromInfo(nil))
}

// A cancelled or timed-out call keeps its context error, so the CLI
// exits as interrupted; other codes keep the service's message.
func TestErrorsByCode(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"cancelled here", connect.NewError(connect.CodeCanceled, context.Canceled), context.Canceled},
		{"cancelled by the service", connect.NewError(connect.CodeCanceled, errors.New("stopped")), context.Canceled},
		{"out of time", connect.NewError(connect.CodeDeadlineExceeded, context.DeadlineExceeded), context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.ErrorIs(t, fromAPI(tc.err), tc.want)
		})
	}
	assert.EqualError(t, fromAPI(connect.NewError(connect.CodeInternal, errors.New("broke"))), "broke")
	assert.NoError(t, fromAPI(nil))
	plain := errors.New("not connect")
	assert.Same(t, plain, fromAPI(plain))
}

// Messages the service leaves out convert to zero values, and every
// field it sends arrives.
func TestConversions(t *testing.T) {
	assert.Equal(t, api.SessionInfo{}, session(nil))
	assert.Equal(t, api.Usage{}, usage(nil))
	assert.Equal(t, api.ModelSettingsInfo{}, modelSettingsInfo(nil))
	assert.Equal(t, api.TaskInfo{}, taskInfo(nil))
	assert.Equal(t, api.ProjectSettings{State: api.TrustNone}, projectSettings(nil))
	assert.EqualError(t, saved(&pb.Saved{Path: "p", Error: "read-only"}).Err, "read-only")

	sk := skill(&pb.SkillInfo{Name: "s", Tools: []*pb.SkillTool{{Name: "t"}}, Scripts: []*pb.SkillScript{{Name: "run.py", Language: "python"}}})
	require.Len(t, sk.Tools, 1)
	require.Len(t, sk.Scripts, 1)
	assert.Equal(t, "python", sk.Scripts[0].Language)

	_, ok := event(&pb.TurnEvent{Kind: &pb.TurnEvent_Accepted{Accepted: &pb.Accepted{}}})
	assert.False(t, ok, "not a model event")

	for k, want := range map[pb.ActionKind]api.ActionKind{
		pb.ActionKind_ACTION_KIND_COMMAND:     api.ActionCommand,
		pb.ActionKind_ACTION_KIND_WRITE:       api.ActionWrite,
		pb.ActionKind_ACTION_KIND_DELETE:      api.ActionDelete,
		pb.ActionKind_ACTION_KIND_NETWORK:     api.ActionNetwork,
		pb.ActionKind_ACTION_KIND_MCP:         api.ActionMCP,
		pb.ActionKind_ACTION_KIND_UNSPECIFIED: "",
	} {
		t.Run(k.String(), func(t *testing.T) {
			assert.Equal(t, want, actionKind(k))
		})
	}
	for d, want := range map[api.Decision]pb.Decision{
		api.DecisionOnce:    pb.Decision_DECISION_ONCE,
		api.DecisionSession: pb.Decision_DECISION_SESSION,
		api.DecisionAlways:  pb.Decision_DECISION_ALWAYS,
		api.DecisionDeny:    pb.Decision_DECISION_DENY,
	} {
		t.Run(d.String(), func(t *testing.T) {
			assert.Equal(t, want, decisionMsg(d))
		})
	}
}

// A database's and a query's blocks go to the service with their
// connection and SQL (spec_059_data DAT-41, DAT-42).
func TestDataContextMsgs(t *testing.T) {
	got := contextMsgs([]api.ContextBlock{{Kind: "data_query", Title: "shop · top", Text: "{}", Connection: "shop", Statement: "SELECT 1"}})
	require.Len(t, got, 1)
	assert.Equal(t, "shop", got[0].Connection)
	assert.Equal(t, "SELECT 1", got[0].Statement)
}

// A question's explained choices come from the API (APR-40b).
func TestChoicesOf(t *testing.T) {
	assert.Equal(t, []api.Choice{{Label: "Vite", Summary: "s", Details: "d", Why: "w"}}, choicesOf([]*pb.QuestionChoice{{Label: "Vite", Summary: "s", Details: "d", Why: "w"}}))
	assert.Nil(t, choicesOf(nil))
}

func TestSessionSkillsOf(t *testing.T) {
	got := session(&pb.SessionInfo{
		Id: "s1",
		Skills: []*pb.SkillUsageSummary{
			{Name: "go", SkillType: 2, AppliedType: 2, Activations: 1, RefsRead: 2},
			{Name: "suite", SkillType: 3, AppliedType: 3, Activations: 2, RefsRead: 1, ScriptsRun: 3, Failures: 1, Meta: true},
		},
	})
	assert.Equal(t, []api.SkillSummary{
		{Name: "go", Type: 2, AppliedType: 2, Activations: 1, RefsRead: 2},
		{Name: "suite", Type: 3, AppliedType: 3, Activations: 2, RefsRead: 1, ScriptsRun: 3, Failures: 1, Meta: true},
	}, got.Skills)
}

func sampleReasoningPB(t *testing.T, start time.Time) *pb.GetReasoningResponse {
	t.Helper()
	args, err := structpb.NewStruct(map[string]any{"skill_name": "go"})
	require.NoError(t, err)
	res, err := structpb.NewStruct(map[string]any{"ok": true})
	require.NoError(t, err)
	pbUsage := &pb.Usage{Calls: 2, Input: 100, Output: 50, CostUsd: 0.02, Priced: true}
	return &pb.GetReasoningResponse{
		Turn: -1, Global: true, Cut: true,
		Turns: []*pb.ReasoningTurn{{
			Index: 0, Prompt: "fix tests", Start: timestamppb.New(start),
			Calls: 2, Thoughts: 1, Usage: pbUsage,
			Skills: 1, SkillNames: []string{"go"}, Tiers: []string{"mid", "frontier"},
		}},
		Nodes: []*pb.ReasoningNode{
			{
				Id: "n0", Parent: "n_call", Kind: api.NodeSkill, TurnIndex: 1,
				Title: "go", Text: "instructions", Author: "coder", Status: api.NodeOK,
				Start: timestamppb.New(start), DurationMs: 250, Args: args, Result: res,
				SkillName: "go", SkillType: 3, SkillAppliedType: 2, SkillAction: api.SkillActionActivate,
				SkillMeta: true, RefsAvailable: 4, RefsRead: 2, ScriptsAvailable: 1, ScriptsRun: 0,
			},
			{
				Id: "n1", Parent: "n_turn", Kind: api.NodeCall, TurnIndex: 0,
				Provider: "anthropic", Model: "claude", Usage: pbUsage, Hidden: true,
				Tier: "frontier", Effort: "high", Escalated: true, RoutingNote: "escalated after 2 failures",
			},
		},
		Skills: []*pb.ReasoningSkillSummary{{
			Name: "go", SkillType: 3, AppliedType: 2, Meta: true,
			Activations: 1, Mentions: 2, Commands: 1,
			RefsAvailable: 4, RefsRead: 2, ScriptsAvailable: 1, ScriptsRun: 1, Failures: 1,
			Agents: []string{"coder"}, Turns: []int32{0, 1},
			CallsAfter: 3, FailuresAfter: 1, CostAfterUsd: 0.05,
		}},
		Routing: &pb.ReasoningRoutingSummary{
			ByTier:             []*pb.TierUsage{{Tier: "mid", Usage: pbUsage}},
			Escalations:        1,
			Fallbacks:          2,
			DynamicEffortCalls: 3,
		},
	}
}

func sampleReasoningWant(start time.Time) api.Reasoning {
	wantUsage := api.Usage{Calls: 2, Input: 100, Output: 50, CostUSD: 0.02, Priced: true}
	return api.Reasoning{
		Turn: -1, Global: true, Cut: true,
		Turns: []api.ReasoningTurn{{
			Index: 0, Prompt: "fix tests", Start: start, Calls: 2, Thoughts: 1, Usage: wantUsage,
			Skills: 1, SkillNames: []string{"go"}, Tiers: []string{"mid", "frontier"},
		}},
		Nodes: []api.ReasoningNode{
			{
				ID: "n0", Parent: "n_call", Kind: api.NodeSkill, TurnIndex: 1,
				Title: "go", Text: "instructions", Author: "coder", Status: api.NodeOK,
				Start: start, Duration: 250 * time.Millisecond,
				Args: map[string]any{"skill_name": "go"}, Result: map[string]any{"ok": true},
				SkillName: "go", SkillType: 3, SkillAppliedType: 2, SkillAction: api.SkillActionActivate,
				SkillMeta: true, RefsAvailable: 4, RefsRead: 2, ScriptsAvailable: 1, ScriptsRun: 0,
			},
			{
				ID: "n1", Parent: "n_turn", Kind: api.NodeCall, TurnIndex: 0,
				Provider: "anthropic", Model: "claude", Usage: &wantUsage, Hidden: true,
				Tier: "frontier", Effort: "high", Escalated: true, RoutingNote: "escalated after 2 failures",
			},
		},
		Skills: []api.ReasoningSkillSummary{{
			Name: "go", SkillType: 3, AppliedType: 2, Meta: true,
			Activations: 1, Mentions: 2, Commands: 1,
			RefsAvailable: 4, RefsRead: 2, ScriptsAvailable: 1, ScriptsRun: 1, Failures: 1,
			Agents: []string{"coder"}, Turns: []int{0, 1},
			CallsAfter: 3, FailuresAfter: 1, CostAfterUSD: 0.05,
		}},
		Routing: api.ReasoningRoutingSummary{
			ByTier:             []api.TierUsage{{Tier: "mid", Usage: wantUsage}},
			Escalations:        1,
			Fallbacks:          2,
			DynamicEffortCalls: 3,
		},
	}
}

func TestReasoningOf(t *testing.T) {
	assert.Equal(t, api.Reasoning{}, reasoningOf(nil))

	start := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	got := reasoningOf(sampleReasoningPB(t, start))
	assert.Equal(t, sampleReasoningWant(start), got)
}
