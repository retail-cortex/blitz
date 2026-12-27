// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/audit"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// scriptedTierLLM serves scripted replies while capturing every request, active
// tier, and optionally omitting ModelVersion to test afterModel pricing fallback.
type scriptedTierLLM struct {
	name             string
	omitModelVersion bool
	usage            *genai.GenerateContentResponseUsageMetadata
	replies          []*genai.Content

	mu       sync.Mutex
	idx      int
	calls    int
	tiers    []string
	requests []*model.LLMRequest
}

func (s *scriptedTierLLM) Name() string                     { return s.name }
func (s *scriptedTierLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (s *scriptedTierLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	s.mu.Lock()
	s.calls++
	if req != nil {
		s.requests = append(s.requests, req)
	}
	s.tiers = append(s.tiers, activeTierFrom(ctx))
	c := s.replies[min(s.idx, len(s.replies)-1)]
	s.idx++
	mv := s.name
	if s.omitModelVersion {
		mv = ""
	}
	usage := s.usage
	s.mu.Unlock()
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{
			Content:       c,
			ModelVersion:  mv,
			TurnComplete:  true,
			UsageMetadata: usage,
		}, nil)
	}
}

func (s *scriptedTierLLM) snapshot() (calls int, seenTiers []string, reqs []*model.LLMRequest) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, append([]string(nil), s.tiers...), append([]*model.LLMRequest(nil), s.requests...)
}

func collectToolResponses(t *testing.T, eng *Engine, sessionID, prompt string, opts ...ExecOption) ([]*genai.FunctionResponse, error) {
	t.Helper()
	var resps []*genai.FunctionResponse
	err := eng.Execute(context.Background(), sessionID, prompt, func(ev *session.Event) error {
		if ev == nil || ev.Content == nil {
			return nil
		}
		for _, p := range ev.Content.Parts {
			if p != nil && p.FunctionResponse != nil {
				resps = append(resps, p.FunctionResponse)
			}
		}
		return nil
	}, opts...)
	return resps, err
}

func newChurnTestEngine(t *testing.T, cfg *config.Config, base model.LLM, auditLogger *audit.Logger, opts ...Option) *Engine {
	t.Helper()
	if cfg.Tools.WorkspaceDir == "" {
		cfg.Tools.WorkspaceDir = t.TempDir()
	}
	eng := newEscalationTestEngine(t, cfg, base, opts...)
	if auditLogger != nil {
		eng.toolReg.Hooks().SetAudit(auditLogger)
	}
	return eng
}

func newTieredChurnEngine(
	t *testing.T,
	ws string,
	escalateAfter int,
	light, frontier model.LLM,
	auditLogger *audit.Logger,
	pricing map[string]config.ModelPrice,
	extraOpts ...Option,
) *Engine {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = ws
	cfg.LLM.Provider = "openai"
	cfg.Tiers.Enabled = true
	if escalateAfter > 0 {
		cfg.Tiers.EscalateAfterFailures = escalateAfter
	}
	if pricing != nil {
		cfg.Pricing = pricing
	}
	opts := append([]Option{
		WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
			switch ref {
			case "gpt-5-mini":
				return light, nil
			case "gpt-5.4-pro":
				return frontier, nil
			default:
				return NewMockLLM(ref), nil
			}
		}),
	}, extraOpts...)
	return newChurnTestEngine(t, cfg, light, auditLogger, opts...)
}

func hasArchivedObservation(req *model.LLMRequest, toolName string) bool {
	if req == nil {
		return false
	}
	for _, c := range req.Contents {
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			if p == nil || p.FunctionResponse == nil || p.FunctionResponse.Name != toolName {
				continue
			}
			if id, _ := p.FunctionResponse.Response["observation_id"].(string); strings.HasPrefix(id, "obs_") {
				return true
			}
		}
	}
	return false
}

func countAuditDenials(auditDir, decision, toolName string) int {
	entries := audit.Read(auditDir, "", time.Now().Add(-time.Hour))
	n := 0
	for _, e := range entries {
		if e.Kind == audit.KindDenial && e.Decision == decision && e.Tool == toolName {
			n++
		}
	}
	return n
}

// TestDuplicateLookupClassification verifies pureLookupTools classification,
// canonical key normalization, recordDuplicateCall, duplicateRefusal, and
// clearFailures (Implements: HE-07a).
func TestDuplicateLookupClassification(t *testing.T) {
	cases := []struct {
		name     string
		tool     string
		args1    map[string]any
		args2    map[string]any
		wantPure bool
	}{
		{"search_workspace is pure lookup", "search_workspace", map[string]any{"query": "auth", "limit": 5}, map[string]any{"limit": 5, "query": "auth"}, true},
		{"grep is pure lookup", "grep", map[string]any{"query": "TODO"}, map[string]any{"query": "TODO"}, true},
		{"read_file is pure lookup", "read_file", map[string]any{"path": "a.go"}, map[string]any{"path": "a.go"}, true},
		{"list_files nil and empty args normalize identically", "list_files", nil, map[string]any{}, true},
		{"inspect_table is pure lookup", "inspect_table", map[string]any{"path": "data.csv"}, map[string]any{"path": "data.csv"}, true},
		{"web_fetch external network tool is excluded", "web_fetch", map[string]any{"url": "https://example.com"}, map[string]any{"url": "https://example.com"}, false},
		{"web_search external network tool is excluded", "web_search", map[string]any{"query": "status"}, map[string]any{"query": "status"}, false},
		{"list_mcp_resources external MCP tool is excluded", "list_mcp_resources", map[string]any{"server": "srv"}, map[string]any{"server": "srv"}, false},
		{"read_mcp_resource external MCP tool is excluded", "read_mcp_resource", map[string]any{"uri": "res://1"}, map[string]any{"uri": "res://1"}, false},
		{"task_output polling tool is excluded", "task_output", map[string]any{"task_id": "1"}, map[string]any{"task_id": "1"}, false},
		{"list_tasks is excluded", "list_tasks", nil, nil, false},
		{"list_jobs is excluded", "list_jobs", nil, nil, false},
		{"todo is excluded", "todo", map[string]any{"items": []any{}}, map[string]any{"items": []any{}}, false},
		{"ask_user_question is excluded", "ask_user_question", map[string]any{"question": "ok?"}, map[string]any{"question": "ok?"}, false},
		{"invoke_agent is excluded", "invoke_agent", map[string]any{"agent_name": "seeker", "prompt": "check"}, map[string]any{"agent_name": "seeker", "prompt": "check"}, false},
		{"create_file mutating tool is excluded", "create_file", map[string]any{"path": "a.txt", "content": "x"}, map[string]any{"path": "a.txt", "content": "x"}, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &runState{sessionID: "s1"}
			ctx := context.WithValue(context.Background(), runStateKey{}, st)

			n1 := recordDuplicateCall(ctx, tc.tool, tc.args1)
			refAfter1 := duplicateRefusal(ctx, tc.tool, tc.args2)
			n2 := recordDuplicateCall(ctx, tc.tool, tc.args2)
			refAfter2 := duplicateRefusal(ctx, tc.tool, tc.args1)

			if !tc.wantPure {
				assert.Equal(t, 0, n1)
				assert.Equal(t, 0, n2)
				assert.Nil(t, refAfter1)
				assert.Nil(t, refAfter2)
				return
			}
			assert.Equal(t, 1, n1)
			assert.Nil(t, refAfter1, "refusal must not fire before duplicateWarnAt calls complete")
			assert.Equal(t, 2, n2)
			require.NotNil(t, refAfter2, "3rd identical call must be refused")
			assert.Contains(t, refAfter2["error"], "refused:")
			assert.Contains(t, refAfter2["error"], tc.tool)

			// clearFailures clears both failures and duplicates.
			_ = repeatedFailure(ctx, tc.tool, tc.args1, "boom")
			clearFailures(ctx)
			assert.Nil(t, duplicateRefusal(ctx, tc.tool, tc.args1))
			assert.Nil(t, repeatedRefusal(ctx, tc.tool, tc.args1))
		})
	}
}

// TestDuplicateLookupEdgeCases covers nil runState, corrupt map entries,
// escalateToolIssue without runState, and invoke_agent plan-mode clearing
// semantics (Implements: HE-07a).
func TestDuplicateLookupEdgeCases(t *testing.T) {
	cfg := config.DefaultConfig()
	eng := newEscalationTestEngine(t, cfg, NewMockLLM("gpt-5"))

	t.Run("nil state and unexpected map value fail safe", func(t *testing.T) {
		ctx := context.Background()
		assert.Equal(t, 0, recordDuplicateCall(ctx, "grep", map[string]any{"query": "x"}))
		assert.Nil(t, duplicateRefusal(ctx, "grep", map[string]any{"query": "x"}))
		ac := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-nil"}
		assert.Empty(t, eng.escalateToolIssue(ac, "grep", nil, "err", ""))

		st := &runState{}
		st.duplicates.Store(canonicalCallKey("grep", map[string]any{"query": "x"}), "bad-type")
		sctx := context.WithValue(ctx, runStateKey{}, st)
		assert.Nil(t, duplicateRefusal(sctx, "grep", map[string]any{"query": "x"}))
	})

	t.Run("invoke_agent clears duplicates only outside plan mode", func(t *testing.T) {
		cases := []struct {
			name         string
			planOnly     bool
			gatePlanning bool
			wantRefused  bool
		}{
			{"outside plan mode clears duplicates", false, false, false},
			{"inside planOnly preserves duplicates", true, false, true},
			{"inside PlanGate planning preserves duplicates", false, true, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				st := &runState{sessionID: "s-inv", planOnly: tc.planOnly}
				ctx := context.WithValue(context.Background(), runStateKey{}, st)
				if tc.gatePlanning {
					ctx = tools.WithPlanGate(ctx, tools.NewPlanGate(true))
				}
				ac := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-inv"}
				args := map[string]any{"query": "alpha"}

				assert.Equal(t, 1, recordDuplicateCall(ac, "grep", args))
				assert.Equal(t, 2, recordDuplicateCall(ac, "grep", args))
				require.NotNil(t, duplicateRefusal(ac, "grep", args))

				_, err := eng.afterTool(ac, stubTool{"invoke_agent"}, map[string]any{"agent_name": "architect"}, map[string]any{"response": "done"}, nil)
				require.NoError(t, err)
				assert.Equal(t, tc.wantRefused, duplicateRefusal(ac, "grep", args) != nil)
			})
		}
	})
}

func writeLargeNeedleFile(t *testing.T, dir string) {
	t.Helper()
	var sb strings.Builder
	for i := range 60 {
		fmt.Fprintf(&sb, "line-%02d: needle payload %s\n", i, strings.Repeat("x", 60))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "big.txt"), []byte(sb.String()), 0o644))
}

func executeCollectingConductorText(t *testing.T, eng *Engine, sessionID, prompt string) (string, []*genai.FunctionResponse, error) {
	t.Helper()
	var finalText string
	var resps []*genai.FunctionResponse
	err := eng.Execute(context.Background(), sessionID, prompt, func(ev *session.Event) error {
		if ev == nil || ev.Content == nil {
			return nil
		}
		for _, p := range ev.Content.Parts {
			if p == nil {
				continue
			}
			if p.FunctionResponse != nil {
				resps = append(resps, p.FunctionResponse)
			}
			if !ev.Partial && p.Text != "" && ev.Author == "conductor" {
				finalText = p.Text
			}
		}
		return nil
	})
	return finalText, resps, err
}

func assertRootChurnResponses(t *testing.T, resps []*genai.FunctionResponse, advisorReply string) {
	t.Helper()
	require.Len(t, resps, 4)
	assert.NotContains(t, resps[0].Response, "repeated_call")
	assert.NotContains(t, resps[0].Response, "error")
	assert.Contains(t, resps[1].Response["repeated_call"], "succeeded 2 times")
	assert.NotContains(t, resps[1].Response, "frontier_escalation")
	assert.Contains(t, resps[2].Response["error"], "refused:")
	assert.Equal(t, advisorReply, resps[2].Response["frontier_escalation"])
	assert.Contains(t, resps[3].Response["error"], "refused:")
	assert.NotContains(t, resps[3].Response, "frontier_escalation")
}

// TestRootAgentDuplicateChurnPromotesToFrontier verifies end-to-end on the root
// conductor runner:
//  1. 1st identical grep succeeds cleanly.
//  2. 2nd identical grep warns (repeated_call) and increments tierFailures.
//  3. 3rd identical grep is refused in beforeTool (with audit denial) and fires
//     Stage 1 Frontier Advisor (frontier_escalation).
//  4. 4th identical grep is refused in beforeTool and fires Stage 2 live
//     Frontier promotion on root conductor, resetting churn state.
//  5. 5th turn executes on the promoted Frontier model with pruned/archived
//     history (via activeModelKey cross-model switch) and Frontier usage pricing
//     even when ModelVersion is omitted (Implements: HE-07a, TIER-05, TIER-11, TIER-13).
func TestRootAgentDuplicateChurnPromotesToFrontier(t *testing.T) {
	const (
		advisorReply  = "Stop repeating grep; synthesize big.txt directly."
		promotedReply = "Recovered directly on promoted Frontier root."
	)
	ws := t.TempDir()
	writeLargeNeedleFile(t, ws)

	auditDir := t.TempDir()
	auditLogger, err := audit.Open(auditDir, redact.New())
	require.NoError(t, err)

	grepArgs := map[string]any{"query": "needle"}
	lightLLM := &scriptedTierLLM{
		name:  "gpt-5-mini",
		usage: &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1000, CandidatesTokenCount: 100},
		replies: []*genai.Content{
			toolCall("grep", grepArgs),
			toolCall("grep", grepArgs),
			toolCall("grep", grepArgs),
			toolCall("grep", grepArgs),
			textContent("unexpected lightweight reply after promotion"),
		},
	}
	frontierLLM := &scriptedTierLLM{
		name:             "gpt-5.4-pro",
		omitModelVersion: true,
		usage:            &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10_000, CandidatesTokenCount: 1_000},
		replies:          []*genai.Content{textContent(advisorReply), textContent(promotedReply)},
	}
	pricing := map[string]config.ModelPrice{
		"gpt-5-mini":  {InputPerMTok: 1, OutputPerMTok: 2},
		"gpt-5.4-pro": {InputPerMTok: 100, OutputPerMTok: 200},
	}

	var notices []string
	eng := newTieredChurnEngine(t, ws, 2, lightLLM, frontierLLM, auditLogger, pricing,
		WithNotice(func(msg string) { notices = append(notices, msg) }),
	)

	finalText, resps, err := executeCollectingConductorText(t, eng, "sess-root-churn", "inspect needle in big.txt")
	require.NoError(t, err)
	assert.Equal(t, promotedReply, finalText)
	assertRootChurnResponses(t, resps, advisorReply)

	lightCalls, _, _ := lightLLM.snapshot()
	frontierCalls, frontierTiers, frontierReqs := frontierLLM.snapshot()
	assert.Equal(t, 4, lightCalls)
	assert.Equal(t, 2, frontierCalls)
	assert.Equal(t, []string{tiers.Frontier, tiers.Frontier}, frontierTiers)

	joinedNotices := strings.Join(notices, "\n")
	assert.Contains(t, joinedNotices, "Advisor consulted lightweight → frontier")
	assert.Contains(t, joinedNotices, "Promoted lightweight → frontier")
	assert.Equal(t, 2, countAuditDenials(auditDir, "duplicate-call", "grep"))

	require.Len(t, frontierReqs, 2)
	assert.True(t, hasArchivedObservation(frontierReqs[1], "grep"), "promoted Frontier turn must receive pruned/archived prior grep observation via activeModelKey switch")

	sessUsage := eng.Usage("sess-root-churn")
	assert.True(t, sessUsage.Priced)
	assert.Greater(t, sessUsage.CostUSD, 1.0, "post-promotion turn must be priced at Frontier gpt-5.4-pro rates, not pre-promotion gpt-5-mini")
}

// TestAlternatingDuplicateLoopEscalatesAndPromotes verifies that an A/B
// alternating duplicate loop (search_workspace("A"), search_workspace("B"),
// search_workspace("A"), search_workspace("B"), search_workspace("A")) triggers
// Stage 1 Frontier Advisor on the 2nd warning and Stage 2 Frontier promotion on
// the subsequent refusal (Implements: HE-07a, TIER-05, TIER-11).
func TestAlternatingDuplicateLoopEscalatesAndPromotes(t *testing.T) {
	const advisorReply = "You already found alpha and beta; answer now."
	ws := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "alpha.txt"), []byte("alpha token\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(ws, "beta.txt"), []byte("beta token\n"), 0o644))

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = ws
	cfg.LLM.Provider = "openai"
	cfg.Tiers.Enabled = true
	cfg.Tiers.EscalateAfterFailures = 2

	argsA := map[string]any{"query": "alpha"}
	argsB := map[string]any{"query": "beta"}
	lightLLM := &scriptedTierLLM{
		name: "gpt-5-mini",
		replies: []*genai.Content{
			toolCall("search_workspace", argsA), // 1: A (1st) -> clean
			toolCall("search_workspace", argsB), // 2: B (1st) -> clean
			toolCall("search_workspace", argsA), // 3: A (2nd) -> warn, tierFailures=1
			toolCall("search_workspace", argsB), // 4: B (2nd) -> warn, tierFailures=2 -> Stage 1 Advisor!
			toolCall("search_workspace", argsA), // 5: A (3rd) -> refused -> Stage 2 Promote!
			textContent("unexpected lightweight fallback"),
		},
	}
	frontierLLM := &scriptedTierLLM{
		name:    "gpt-5.4-pro",
		replies: []*genai.Content{textContent(advisorReply), textContent("Frontier broke the A/B loop.")},
	}

	eng := newChurnTestEngine(t, cfg, lightLLM, nil,
		WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
			if ref == "gpt-5.4-pro" {
				return frontierLLM, nil
			}
			return lightLLM, nil
		}),
	)
	eng.toolReg.SetSearcher(func(_ context.Context, q api.SearchQuery) (api.SearchResult, error) {
		return api.SearchResult{
			Hits: []api.SearchHit{{Source: api.SearchFiles, Ref: q.Text + ".txt", Line: 1, Snippet: q.Text + " token"}},
		}, nil
	})

	resps, err := collectToolResponses(t, eng, "sess-ab", "find alpha and beta")
	require.NoError(t, err)
	require.Len(t, resps, 5)

	assert.NotContains(t, resps[0].Response, "repeated_call")
	assert.NotContains(t, resps[1].Response, "repeated_call")
	assert.Contains(t, resps[2].Response["repeated_call"], "succeeded 2 times")
	assert.NotContains(t, resps[2].Response, "frontier_escalation")
	assert.Contains(t, resps[3].Response["repeated_call"], "succeeded 2 times")
	assert.Equal(t, advisorReply, resps[3].Response["frontier_escalation"])
	assert.Contains(t, resps[4].Response["error"], "refused:")

	lightCalls, _, _ := lightLLM.snapshot()
	frontierCalls, frontierTiers, _ := frontierLLM.snapshot()
	assert.Equal(t, 5, lightCalls)
	assert.Equal(t, 2, frontierCalls, "Stage 1 Advisor + Stage 2 promoted turn")
	assert.Equal(t, []string{tiers.Frontier, tiers.Frontier}, frontierTiers)
}

// TestStateChangingToolClearsDuplicates verifies that a successful
// state-changing tool clears st.duplicates so subsequent identical lookups
// succeed cleanly without warning or refusal (Implements: HE-07a).
func TestStateChangingToolClearsDuplicates(t *testing.T) {
	ws := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(ws, "a.txt"), []byte("alpha\n"), 0o644))

	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = ws

	grepArgs := map[string]any{"query": "alpha"}
	llm := &scriptedTierLLM{
		name: "gpt-5",
		replies: []*genai.Content{
			toolCall("grep", grepArgs),
			toolCall("grep", grepArgs), // 2nd -> repeated_call warning
			toolCall("create_file", map[string]any{"path": "b.txt", "content": "alpha too\n"}),
			toolCall("grep", grepArgs), // cleared by create_file -> clean again!
			textContent("done"),
		},
	}
	eng := newChurnTestEngine(t, cfg, llm, nil)

	resps, err := collectToolResponses(t, eng, "sess-clear", "grep, edit, grep")
	require.NoError(t, err)
	require.Len(t, resps, 4)

	assert.NotContains(t, resps[0].Response, "repeated_call")
	assert.Contains(t, resps[1].Response["repeated_call"], "succeeded 2 times")
	assert.NotContains(t, resps[2].Response, "error")
	assert.NotContains(t, resps[3].Response, "repeated_call", "state-changing create_file must clear duplicate counter")
	assert.NotContains(t, resps[3].Response, "error")
}

// TestNonPureToolsNotBlockedAsDuplicates verifies that non-pure tools such as
// todo and list_tasks are never warned or refused as duplicates (Implements: HE-07a).
func TestNonPureToolsNotBlockedAsDuplicates(t *testing.T) {
	cfg := config.DefaultConfig()
	todoArgs := map[string]any{
		"items": []any{map[string]any{"content": "step 1", "status": "in_progress"}},
	}
	llm := &scriptedTierLLM{
		name: "gpt-5",
		replies: []*genai.Content{
			toolCall("todo", todoArgs),
			toolCall("todo", todoArgs),
			toolCall("todo", todoArgs),
			toolCall("list_tasks", map[string]any{}),
			toolCall("list_tasks", map[string]any{}),
			toolCall("list_tasks", map[string]any{}),
			textContent("all done"),
		},
	}
	eng := newChurnTestEngine(t, cfg, llm, nil)

	resps, err := collectToolResponses(t, eng, "sess-nonpure", "track progress")
	require.NoError(t, err)
	require.Len(t, resps, 6)
	for i, r := range resps {
		assert.NotContains(t, r.Response, "repeated_call", "call %d (%s) must not warn", i, r.Name)
		assert.NotContains(t, r.Response, "error", "call %d (%s) must not be refused", i, r.Name)
	}
}

// TestHardChurnCircuitBreakerInBeforeModel verifies that when tiering is
// disabled or the agent is already on Frontier, repeating refused calls
// maxConsecutiveChurnRefusals times aborts cleanly in beforeModel, while a
// non-duplicate success resets the counter (Implements: HE-07a).
func TestHardChurnCircuitBreakerInBeforeModel(t *testing.T) {
	cases := []struct {
		name        string
		tierEnabled bool
		opts        []ExecOption
	}{
		{"tiering disabled", false, nil},
		{"already on frontier tier", true, []ExecOption{WithTierOverride(tiers.Frontier)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(ws, "a.txt"), []byte("hello\n"), 0o644))

			cfg := config.DefaultConfig()
			cfg.Tools.WorkspaceDir = ws
			cfg.LLM.Provider = "openai"
			cfg.Tiers.Enabled = tc.tierEnabled

			grepArgs := map[string]any{"query": "hello"}
			replies := make([]*genai.Content, 0, duplicateWarnAt+maxConsecutiveChurnRefusals+1)
			for range duplicateWarnAt + maxConsecutiveChurnRefusals {
				replies = append(replies, toolCall("grep", grepArgs))
			}
			replies = append(replies, textContent("should never be reached"))

			llm := &scriptedTierLLM{name: "gpt-5.4-pro", replies: replies}
			eng := newChurnTestEngine(t, cfg, llm, nil,
				WithTierBuilder(func(_ context.Context, _ string) (model.LLM, error) { return llm, nil }),
			)

			resps, err := collectToolResponses(t, eng, "sess-hardstop", "spin forever", tc.opts...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), fmt.Sprintf("stopped: agent repeated refused tool calls %d times without progress", maxConsecutiveChurnRefusals))
			assert.Len(t, resps, duplicateWarnAt+maxConsecutiveChurnRefusals)

			calls, _, _ := llm.snapshot()
			assert.Equal(t, duplicateWarnAt+maxConsecutiveChurnRefusals, calls, "beforeModel must stop before issuing another LLM call")
		})
	}

	t.Run("non-duplicate success resets consecutiveRefusals", func(t *testing.T) {
		ws := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(ws, "a.txt"), []byte("alpha\nbeta\n"), 0o644))

		cfg := config.DefaultConfig()
		cfg.Tools.WorkspaceDir = ws

		argsA := map[string]any{"query": "alpha"}
		argsB := map[string]any{"query": "beta"}
		replies := []*genai.Content{
			toolCall("grep", argsA),
			toolCall("grep", argsA),
			toolCall("grep", argsA),
			toolCall("grep", argsA),
			toolCall("grep", argsA),
			toolCall("grep", argsB), // clean non-duplicate resets consecutiveRefusals to 0
			toolCall("grep", argsA),
			toolCall("grep", argsA),
			toolCall("grep", argsA),
			textContent("recovered without hitting hard stop"),
		}
		llm := &scriptedTierLLM{name: "gpt-5", replies: replies}
		eng := newChurnTestEngine(t, cfg, llm, nil)

		_, err := collectToolResponses(t, eng, "sess-reset", "alternate")
		require.NoError(t, err)
	})
}

// TestRepeatedFailureRefusalPromotesRootToFrontier verifies that repeatedRefusal
// on failed tool calls in beforeTool also feeds escalateToolIssue, fires Stage 1
// Advisor, and promotes the root conductor to Frontier on Stage 2
// (Implements: HE-07a, TIER-05, TIER-11).
func TestRepeatedFailureRefusalPromotesRootToFrontier(t *testing.T) {
	const (
		advisorReply    = "File does-not-exist.txt is missing; list_files first."
		refusalExpected = "refused: this exact call has already failed 3 times"
	)
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = t.TempDir()
	cfg.LLM.Provider = "openai"
	cfg.Tiers.Enabled = true
	cfg.Tiers.EscalateAfterFailures = 4

	missing := map[string]any{"path": "does-not-exist.txt"}
	lightLLM := &scriptedTierLLM{
		name: "gpt-5-mini",
		replies: []*genai.Content{
			toolCall("read_file", missing), // fail 1
			toolCall("read_file", missing), // fail 2
			toolCall("read_file", missing), // fail 3 (repeated_failure warning)
			toolCall("read_file", missing), // refused by repeatedRefusal -> tierFailures=4 -> Stage 1 Advisor!
			toolCall("read_file", missing), // refused by repeatedRefusal -> Stage 2 Promote!
			textContent("unexpected lightweight fallback"),
		},
	}
	frontierLLM := &scriptedTierLLM{
		name:    "gpt-5.4-pro",
		replies: []*genai.Content{textContent(advisorReply), textContent("Frontier handled missing file cleanly.")},
	}

	eng := newChurnTestEngine(t, cfg, lightLLM, nil,
		WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
			if ref == "gpt-5.4-pro" {
				return frontierLLM, nil
			}
			return lightLLM, nil
		}),
	)

	resps, err := collectToolResponses(t, eng, "sess-repfail", "read missing file")
	require.NoError(t, err)
	require.Len(t, resps, 5)

	assert.Contains(t, resps[2].Response["repeated_failure"], "failed 3 times")
	assert.Contains(t, resps[3].Response["error"], refusalExpected)
	assert.Equal(t, advisorReply, resps[3].Response["frontier_escalation"])
	assert.Contains(t, resps[4].Response["error"], refusalExpected)

	lightCalls, _, _ := lightLLM.snapshot()
	frontierCalls, frontierTiers, _ := frontierLLM.snapshot()
	assert.Equal(t, 5, lightCalls)
	assert.Equal(t, 2, frontierCalls)
	assert.Equal(t, []string{tiers.Frontier, tiers.Frontier}, frontierTiers)
}

// TestRootEscalationActiveModelKeyAndTransfer verifies that st.activeModel
// tracks per-agent escalators without breaking transfer_to_agent for
// non-escalated (frontier) agents, and that promoteModel(nil) is safe
// (Implements: TIER-05, TIER-11, TIER-13).
func TestRootEscalationActiveModelKeyAndTransfer(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Tools.WorkspaceDir = t.TempDir()
	cfg.LLM.Provider = "openai"
	cfg.Tiers.Enabled = true

	light := NewMockLLM("gpt-5-mini")
	mid := NewMockLLM("gpt-5")
	frontier := NewMockLLM("gpt-5.4-pro")

	eng := newChurnTestEngine(t, cfg, mid, nil,
		WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
			switch ref {
			case "gpt-5-mini":
				return light, nil
			case "gpt-5.4-pro":
				return frontier, nil
			default:
				return mid, nil
			}
		}),
	)

	st := &runState{sessionID: "s-tree"}
	st.resolvedTiers = eng.resolvedTiers(st)
	_, active, _, rootTier, err := eng.runnerFor(context.Background(), st, true)
	require.NoError(t, err)
	assert.Equal(t, "conductor", active)
	assert.Equal(t, tiers.Lightweight, rootTier)
	require.NotNil(t, st.promoteModel)
	require.NotNil(t, st.activeModel)

	ctx := context.WithValue(context.Background(), runStateKey{}, st)
	conductorCtx := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-tree"}
	arbiterCtx := fakeAgentCtx{ctx: ctx, agentName: "arbiter", sessionID: "s-tree"}

	assert.Equal(t, "openai/gpt-5-mini", eng.activeModelKey(conductorCtx, nil))
	assert.Equal(t, "openai/gpt-5.4-pro", eng.activeModelKey(arbiterCtx, nil))

	st.promoteModel(nil)
	assert.False(t, st.promotedToFrontier.Load())
	assert.False(t, st.agentPromoted("conductor"))
	assert.Equal(t, "openai/gpt-5-mini", eng.activeModelKey(conductorCtx, nil))

	st.promoteModel(frontier)
	assert.True(t, st.promotedToFrontier.Load())
	assert.True(t, st.agentPromoted("conductor"))
	assert.False(t, st.agentPromoted("arbiter"))
	promotedName, ok := st.promotedModel("conductor")
	assert.True(t, ok)
	assert.Equal(t, "gpt-5.4-pro", promotedName)
	_, arbiterPromoted := st.promotedModel("arbiter")
	assert.False(t, arbiterPromoted)
	assert.Equal(t, "openai/gpt-5.4-pro", eng.activeModelKey(conductorCtx, nil))
	assert.Equal(t, "openai/gpt-5.4-pro", eng.activeModelKey(arbiterCtx, nil))
}
