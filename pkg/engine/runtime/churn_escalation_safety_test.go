// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

// gatedAdvisorLLM blocks on a channel during GenerateContent so tests can
// deterministically exercise concurrent failures while Stage 1 Advisor is in flight.
type gatedAdvisorLLM struct {
	name      string
	started   chan struct{}
	release   chan struct{}
	calls     atomic.Int32
	failFirst atomic.Bool
	reply     string
}

func (g *gatedAdvisorLLM) Name() string                     { return g.name }
func (g *gatedAdvisorLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (g *gatedAdvisorLLM) GenerateContent(_ context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	n := g.calls.Add(1)
	if n == 1 && g.started != nil {
		close(g.started)
	}
	if g.release != nil {
		<-g.release
	}
	return func(yield func(*model.LLMResponse, error) bool) {
		if g.failFirst.Swap(false) {
			yield(nil, errors.New("advisor temporarily unavailable"))
			return
		}
		yield(&model.LLMResponse{
			Content:      textContent(g.reply),
			ModelVersion: g.name,
			TurnComplete: true,
		}, nil)
	}
}

// TestInspectTableRepeatedCallsPreserveChurnState verifies that inspect_table
// (which is in pureLookupTools even though PlanAllows("inspect_table") is false)
// warns on the 2nd call, is refused on the 3rd call, and does NOT wipe
// st.duplicates, st.failures, or st.tierFailures (Implements: HE-07a, TIER-05).
func TestInspectTableRepeatedCallsPreserveChurnState(t *testing.T) {
	assert.False(t, PlanAllows("inspect_table"))
	assert.True(t, pureLookupTools["inspect_table"])

	cfg := config.DefaultConfig()
	eng := newChurnTestEngine(t, cfg, NewMockLLM("gpt-5"), nil)

	st := &runState{sessionID: "s-table"}
	ctx := context.WithValue(context.Background(), runStateKey{}, st)
	ac := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-table"}

	// Seed prior failure and duplicate state that a pure lookup must preserve.
	priorArgs := map[string]any{"query": "needle"}
	assert.Equal(t, 1, recordDuplicateCall(ac, "grep", priorArgs))
	assert.Equal(t, 1, repeatedFailure(ac, "read_file", map[string]any{"path": "missing.txt"}, "not found"))
	st.tierFailures.Store(1)

	tableTool := stubTool{"inspect_table"}
	tableArgs := map[string]any{"path": "data.csv"}

	// 1st inspect_table: clean, must NOT clear prior duplicates/failures/tierFailures.
	ref, err := eng.beforeTool(ac, tableTool, tableArgs)
	require.NoError(t, err)
	assert.Nil(t, ref)
	out1, err := eng.afterTool(ac, tableTool, tableArgs, map[string]any{"total": 10}, nil)
	require.NoError(t, err)
	assert.Nil(t, out1)
	assert.Equal(t, int64(1), st.tierFailures.Load(), "inspect_table must not reset tierFailures")
	_, priorDupKept := st.duplicates.Load(canonicalCallKey("grep", priorArgs))
	assert.True(t, priorDupKept, "inspect_table must not wipe st.duplicates")
	_, priorFailKept := st.failures.Load(canonicalCallKey("read_file", map[string]any{"path": "missing.txt"}))
	assert.True(t, priorFailKept, "inspect_table must not wipe st.failures")

	// 2nd inspect_table: warns with repeated_call and increments tierFailures.
	ref, err = eng.beforeTool(ac, tableTool, tableArgs)
	require.NoError(t, err)
	assert.Nil(t, ref)
	out2, err := eng.afterTool(ac, tableTool, tableArgs, map[string]any{"total": 10}, nil)
	require.NoError(t, err)
	require.NotNil(t, out2)
	assert.Contains(t, out2["repeated_call"], "succeeded 2 times")
	assert.Equal(t, int64(2), st.tierFailures.Load())

	// 3rd inspect_table: refused in beforeTool.
	ref, err = eng.beforeTool(ac, tableTool, tableArgs)
	require.NoError(t, err)
	require.NotNil(t, ref)
	assert.Contains(t, ref["error"], "refused:")
	assert.Contains(t, ref["error"], "inspect_table")
}

// TestMaybeEscalateFailuresParallelBatchConcurrency verifies that concurrent
// tool failures in the same parallel batch observe escalationAdvising instead
// of prematurely jumping to Stage 2 promotion, and that a failed Advisor call
// resets escalationAdvising back to escalationNone for retry (Implements: TIER-05, TIER-11).
func TestMaybeEscalateFailuresParallelBatchConcurrency(t *testing.T) {
	t.Run("parallel batch stays in escalationAdvising and does not prematurely promote", func(t *testing.T) {
		advisor := &gatedAdvisorLLM{
			name:    "gpt-5.4-pro",
			started: make(chan struct{}),
			release: make(chan struct{}),
			reply:   "Check the error carefully.",
		}
		eng := newTieredChurnEngine(t, t.TempDir(), 2, NewMockLLM("gpt-5-mini"), advisor, nil, nil)

		var promoteCalls atomic.Int32
		st := &runState{
			sessionID:    "s-parallel",
			promoteModel: func(model.LLM) { promoteCalls.Add(1) },
		}
		midCtx := withActiveTier(context.WithValue(context.Background(), runStateKey{}, st), tiers.Mid)

		var wg sync.WaitGroup
		var firstDiag string
		wg.Go(func() {
			firstDiag = eng.maybeEscalateFailures(midCtx, st, 2)
		})

		<-advisor.started
		assert.Equal(t, escalationAdvising, st.escalationStage.Load())
		assert.False(t, st.escalated(), "in-flight advising must not report escalated yet")

		// Concurrent failure in the same batch must see escalationAdvising and return "" without promoting.
		secondDiag := eng.maybeEscalateFailures(midCtx, st, 3)
		assert.Empty(t, secondDiag)
		assert.Equal(t, int32(0), promoteCalls.Load(), "concurrent batch failure must not prematurely promote")
		assert.Equal(t, escalationAdvising, st.escalationStage.Load())

		close(advisor.release)
		wg.Wait()

		assert.Equal(t, advisor.reply, firstDiag)
		assert.Equal(t, int32(1), advisor.calls.Load())
		assert.Equal(t, int32(0), promoteCalls.Load())
		assert.Equal(t, escalationAdvised, st.escalationStage.Load())
		assert.True(t, st.escalated())

		// A subsequent failure after Stage 1 completes promotes cleanly to Stage 2.
		assert.Empty(t, eng.maybeEscalateFailures(midCtx, st, 4))
		assert.Equal(t, int32(1), promoteCalls.Load())
		assert.Equal(t, escalationPromoted, st.escalationStage.Load())
	})

	t.Run("failed advisor rolls back escalationAdvising to escalationNone", func(t *testing.T) {
		advisor := &gatedAdvisorLLM{
			name:  "gpt-5.4-pro",
			reply: "Recovered on retry.",
		}
		advisor.failFirst.Store(true)
		eng := newTieredChurnEngine(t, t.TempDir(), 2, NewMockLLM("gpt-5-mini"), advisor, nil, nil)

		st := &runState{sessionID: "s-retry"}
		midCtx := withActiveTier(context.WithValue(context.Background(), runStateKey{}, st), tiers.Mid)

		assert.Empty(t, eng.maybeEscalateFailures(midCtx, st, 2))
		assert.Equal(t, escalationNone, st.escalationStage.Load(), "failed advisor must roll back to escalationNone")
		assert.False(t, st.escalated())

		got := eng.maybeEscalateFailures(midCtx, st, 3)
		assert.Equal(t, advisor.reply, got)
		assert.Equal(t, escalationAdvised, st.escalationStage.Load())
		assert.True(t, st.escalated())
		assert.Equal(t, int32(2), advisor.calls.Load())
	})
}

// TestPostPromotionPricingAndTierForPinnedTransferTarget verifies that after a
// root agent promotes to Frontier, afterModel pricing and resolveAgentCtxTier
// only treat agents that were actually promoted as Frontier, preserving the
// pinned/untiered model and tier of transfer_to_agent targets (Implements: TIER-03, TIER-13).
func TestPostPromotionPricingAndTierForPinnedTransferTarget(t *testing.T) {
	light := NewMockLLM("gpt-5-mini")
	pinned := NewMockLLM("pinned-custom-model")
	frontier := NewMockLLM("gpt-5.4-pro")
	pricing := map[string]config.ModelPrice{
		"gpt-5-mini":          {InputPerMTok: 1, OutputPerMTok: 2},
		"pinned-custom-model": {InputPerMTok: 5, OutputPerMTok: 10},
		"gpt-5.4-pro":         {InputPerMTok: 100, OutputPerMTok: 200},
	}

	eng := newTieredChurnEngine(t, t.TempDir(), 2, light, frontier, nil, pricing)
	require.NoError(t, eng.PinModel(context.Background(), "architect", pinned))

	st := &runState{sessionID: "s-root"}
	st.resolvedTiers = eng.resolvedTiers(st)
	_, _, _, _, err := eng.runnerFor(context.Background(), st, true)
	require.NoError(t, err)
	require.NotNil(t, st.promoteModel)
	st.promoteModel(frontier)

	ctx := context.WithValue(context.Background(), runStateKey{}, st)
	conductorCtx := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-promoted"}
	architectCtx := fakeAgentCtx{ctx: ctx, agentName: "architect", sessionID: "s-pinned"}
	arbiterCtx := fakeAgentCtx{ctx: ctx, agentName: "arbiter", sessionID: "s-arbiter"}

	tier, explicit := resolveAgentCtxTier(conductorCtx)
	assert.Equal(t, tiers.Frontier, tier)
	assert.True(t, explicit)
	assert.True(t, st.agentPromoted("conductor"))

	tier, explicit = resolveAgentCtxTier(architectCtx)
	assert.Empty(t, tier, "pinned transfer target must not be clobbered to Frontier tier")
	assert.True(t, explicit)
	assert.False(t, st.agentPromoted("architect"))

	tier, explicit = resolveAgentCtxTier(arbiterCtx)
	assert.Equal(t, tiers.Frontier, tier)
	assert.True(t, explicit)
	assert.False(t, st.agentPromoted("arbiter"))

	// afterModel with omitted ModelVersion charges architect at pinned-custom-model
	// ($0.06 for 10k in / 1k out) and conductor at promoted gpt-5.4-pro ($1.20).
	usage := &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 10_000, CandidatesTokenCount: 1_000}
	resp := &model.LLMResponse{Content: textContent("ok"), TurnComplete: true, UsageMetadata: usage}

	st.sessionID = "s-pinned-usage"
	pinnedCallCtx := fakeAgentCtx{ctx: ctx, agentName: "architect", sessionID: "s-pinned-usage"}
	_, err = eng.afterModel(pinnedCallCtx, resp, nil)
	require.NoError(t, err)
	assert.InDelta(t, 0.06, eng.Usage("s-pinned-usage").CostUSD, 1e-6)

	st.sessionID = "s-promoted-usage"
	promotedCallCtx := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-promoted-usage"}
	_, err = eng.afterModel(promotedCallCtx, resp, nil)
	require.NoError(t, err)
	assert.InDelta(t, 1.20, eng.Usage("s-promoted-usage").CostUSD, 1e-6)
}

// TestWebFetchNotBlockedAsDuplicateLookup verifies that external/mutable network
// tools like web_fetch are never warned or refused as duplicate pure lookups
// (Implements: HE-07a).
func TestWebFetchNotBlockedAsDuplicateLookup(t *testing.T) {
	eng := newChurnTestEngine(t, config.DefaultConfig(), NewMockLLM("gpt-5"), nil)
	st := &runState{sessionID: "s-web"}
	ac := fakeAgentCtx{
		ctx:       context.WithValue(context.Background(), runStateKey{}, st),
		agentName: "conductor",
		sessionID: "s-web",
	}
	wf := stubTool{"web_fetch"}
	args := map[string]any{"url": "https://example.com/status"}

	for i := range 4 {
		ref, err := eng.beforeTool(ac, wf, args)
		require.NoError(t, err)
		assert.Nil(t, ref, "web_fetch call %d must not be refused as duplicate", i+1)
		out, err := eng.afterTool(ac, wf, args, map[string]any{"status": 503, "content": "retry"}, nil)
		require.NoError(t, err)
		assert.Nil(t, out, "web_fetch call %d must not attach repeated_call warning", i+1)
	}
}

// TestRefusedDuplicateSkillSkipsSkillMetrics verifies that duplicate-refused
// activate_skill calls do not pollute skill failure metrics in afterTool
// (Implements: HE-07a).
func TestRefusedDuplicateSkillSkipsSkillMetrics(t *testing.T) {
	eng := newChurnTestEngine(t, config.DefaultConfig(), NewMockLLM("gpt-5"), nil)
	recStore := &recordingSkillStore{}
	eng.skillUsage = recStore

	st := &runState{sessionID: "s-skill"}
	ac := fakeAgentCtx{
		ctx:       context.WithValue(context.Background(), runStateKey{}, st),
		agentName: "conductor",
		sessionID: "s-skill",
	}
	skillTool := stubTool{"activate_skill"}
	args := map[string]any{"skill_name": "go"}

	// Two successful activations record 2 ok activations.
	for range 2 {
		ref, err := eng.beforeTool(ac, skillTool, args)
		require.NoError(t, err)
		assert.Nil(t, ref)
		_, err = eng.afterTool(ac, skillTool, args, map[string]any{"instructions": "ok"}, nil)
		require.NoError(t, err)
	}
	require.Len(t, recStore.records, 2)
	assert.Equal(t, 0, recStore.records[0].delta.Failures)
	assert.Equal(t, 0, recStore.records[1].delta.Failures)

	// 3rd identical call is refused by duplicateRefusal; afterTool must skip recordSkillTool.
	ref, err := eng.beforeTool(ac, skillTool, args)
	require.NoError(t, err)
	require.NotNil(t, ref)
	_, err = eng.afterTool(ac, skillTool, args, ref, nil)
	require.NoError(t, err)
	assert.Len(t, recStore.records, 2, "refused duplicate activate_skill must not record a skill failure")
}

// TestPruneHorizonAdvanceClearsDuplicates verifies that beforeModel clears
// st.duplicates when pruneHorizonFor advances cut or switchCut, while keeping
// st.duplicates intact on warm turns with an unchanged horizon (Implements: HE-07a).
func TestPruneHorizonAdvanceClearsDuplicates(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	eng := newChurnTestEngine(t, config.DefaultConfig(), NewMockLLM("gpt-5"), nil)
	eng.now = func() time.Time { return now }

	st := &runState{sessionID: "s-prune", models: map[string]string{"conductor": "gpt-5"}}
	ctx := context.WithValue(context.Background(), runStateKey{}, st)
	ac := fakeAgentCtx{ctx: ctx, agentName: "conductor", sessionID: "s-prune"}
	req := &model.LLMRequest{
		Model: "gpt-5",
		Contents: []*genai.Content{
			genai.NewContentFromText("turn 1", genai.RoleUser),
			genai.NewContentFromText("turn 2", genai.RoleModel),
		},
	}

	grepArgs := map[string]any{"query": "alpha"}
	assert.Equal(t, 1, recordDuplicateCall(ac, "grep", grepArgs))
	assert.Equal(t, 2, recordDuplicateCall(ac, "grep", grepArgs))
	require.NotNil(t, duplicateRefusal(ac, "grep", grepArgs))

	// Warm turns (cut == 0): duplicates stay intact.
	_, err := eng.beforeModel(ac, req)
	require.NoError(t, err)
	now = now.Add(10 * time.Second)
	_, err = eng.beforeModel(ac, req)
	require.NoError(t, err)
	assert.NotNil(t, duplicateRefusal(ac, "grep", grepArgs), "warm turn must not clear st.duplicates")

	// Idle past warmCacheWindow advances cut > 0: duplicates must clear.
	now = now.Add(warmCacheWindow + time.Second)
	_, err = eng.beforeModel(ac, req)
	require.NoError(t, err)
	assert.Nil(t, duplicateRefusal(ac, "grep", grepArgs), "advancing prune cut must clear st.duplicates")

	// Re-arm duplicates; subsequent warm turn with unchanged cut keeps them.
	assert.Equal(t, 1, recordDuplicateCall(ac, "grep", grepArgs))
	assert.Equal(t, 2, recordDuplicateCall(ac, "grep", grepArgs))
	now = now.Add(10 * time.Second)
	_, err = eng.beforeModel(ac, req)
	require.NoError(t, err)
	assert.NotNil(t, duplicateRefusal(ac, "grep", grepArgs), "unchanged prune cut must preserve st.duplicates")

	// Cross-model switch advances switchCut > 0: duplicates must clear.
	req.Model = "gpt-5.4-pro"
	_, err = eng.beforeModel(ac, req)
	require.NoError(t, err)
	assert.Nil(t, duplicateRefusal(ac, "grep", grepArgs), "advancing switchCut must clear st.duplicates")
}

// TestPlanRefusalLoopHitsHardStop verifies that repeating a tool refused by
// planRefusal increments consecutiveRefusals once repeatedFailure reaches
// repeatWarnAt and triggers the maxConsecutiveChurnRefusals stop in beforeModel
// (Implements: HE-07a).
func TestPlanRefusalLoopHitsHardStop(t *testing.T) {
	totalCalls := (repeatWarnAt - 1) + maxConsecutiveChurnRefusals
	replies := make([]*genai.Content, 0, totalCalls+1)
	args := map[string]any{"path": "blocked.txt", "content": "nope"}
	for range totalCalls {
		replies = append(replies, toolCall("create_file", args))
	}
	replies = append(replies, textContent("should never be reached"))

	llm := &scriptedTierLLM{name: "gpt-5", replies: replies}
	eng := newChurnTestEngine(t, config.DefaultConfig(), llm, nil)

	resps, err := collectToolResponses(t, eng, "sess-plan-loop", "edit in plan mode", WithPlanOnly())
	require.Error(t, err)
	assert.Contains(t, err.Error(), fmt.Sprintf("stopped: agent repeated refused tool calls %d times without progress", maxConsecutiveChurnRefusals))
	assert.Len(t, resps, totalCalls)
}
