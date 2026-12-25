// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/retail-cortex/blitz/pkg/observability"
	"github.com/retail-cortex/blitz/pkg/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type discardLogs struct{}

func (discardLogs) Export(context.Context, []sdklog.Record) error { return nil }
func (discardLogs) Shutdown(context.Context) error                { return nil }
func (discardLogs) ForceFlush(context.Context) error              { return nil }

// testTelemetry is shared by every test in the process: the ADK binds its
// tracer to the first provider installed (see observability.NewTelemetry).
var testTelemetry = sync.OnceValues(func() (*observability.Telemetry, *tracetest.InMemoryExporter) {
	spans := tracetest.NewInMemoryExporter()
	return observability.NewTelemetry(config.TelemetryConfig{Enabled: true}, "test", redact.New(), spans, discardLogs{}), spans
})

// A real run through the ADK must produce one trace rooted at our turn span,
// with the ADK's model and tool spans nested inside, and no file content.
func TestTurnTraceNestsADKSpansWithoutContent(t *testing.T) {
	const content = "TOP-SECRET-FILE-CONTENT"
	f := newEngineWith(t, fixtureOpts{},
		toolCall("read_file", map[string]any{"path": "notes.txt"}),
		textContent("done"))
	f.llm.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 10}
	require.NoError(t, os.WriteFile(filepath.Join(f.cfg.Tools.WorkspaceDir, "notes.txt"), []byte(content), 0o600))

	tel, spans := testTelemetry()
	spans.Reset()

	got, err := functionResponses(t, f.eng, "s", "read my notes")
	require.NoError(t, err)
	c, _ := got["read_file"]["content"].(string)
	require.Contains(t, c, content, "tool did not run as expected: %v", got)
	tel.Flush(context.Background()) // not Shutdown: it clears the in-memory exporter

	byName := map[string]tracetest.SpanStub{}
	parent := map[string]string{} // span ID -> parent span ID
	idName := map[string]string{}
	for _, s := range spans.GetSpans() {
		t.Run(s.Name, func(t *testing.T) {
			byName[s.Name] = s
			idName[s.SpanContext.SpanID().String()] = s.Name
			parent[s.SpanContext.SpanID().String()] = s.Parent.SpanID().String()
			for _, kv := range s.Attributes {
				assert.NotContains(t, kv.Value.String(), content, "span %q attribute %s carries file content", s.Name, kv.Key)
			}
		})
	}
	t.Logf("spans: %v", idName)
	turn, ok := byName["turn"]
	require.True(t, ok, "no turn span; got %v", idName)
	tool, ok := byName["execute_tool read_file"]
	require.True(t, ok, "no execute_tool span; got %v", idName)
	require.Equal(t, turn.SpanContext.TraceID(), tool.SpanContext.TraceID(), "tool span is in a different trace from the turn")
	// Walk up from the tool span: it must reach the turn span.
	id, hops := tool.SpanContext.SpanID().String(), 0
	for id != turn.SpanContext.SpanID().String() {
		id = parent[id]
		require.NotEmpty(t, id, "the tool span is not nested under the turn span")
		require.LessOrEqual(t, hops, 10, "the tool span is not nested under the turn span")
		hops++
	}
	for _, kv := range tool.Attributes {
		assert.NotEqual(t, attribute.Key("gcp.vertex.agent.tool_call_args"), kv.Key, "tool content attribute %s exported", kv.Key)
		assert.NotEqual(t, attribute.Key("gcp.vertex.agent.tool_response"), kv.Key, "tool content attribute %s exported", kv.Key)
	}
	calls := false
	for _, kv := range turn.Attributes {
		if kv.Key == "model_calls" && kv.Value.AsInt64() == 2 {
			calls = true
		}
	}
	assert.True(t, calls, "turn span model_calls != 2: %v", turn.Attributes)
}

func turnSpans(spans *tracetest.InMemoryExporter) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range spans.GetSpans() {
		if s.Name == "turn" {
			out = append(out, s)
		}
	}
	return out
}

func attr(s tracetest.SpanStub, key string) attribute.Value {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value
		}
	}
	return attribute.Value{}
}

// Turns of a session are separate traces chained by links to the previous
// turn, and the chain continues after a resume in a new process.
func TestTurnsChainAcrossResume(t *testing.T) {
	tel, spans := testTelemetry()
	spans.Reset()
	dir := t.TempDir()

	store, _ := session.NewStorage(dir)
	rec, _ := store.CreateSession("", "chain", "conductor")
	f := newEngineWith(t, fixtureOpts{opts: []Option{WithTurnStore(store)}}, textContent("one"), textContent("two"))
	for _, p := range []string{"first", "second"} {
		t.Run(p, func(t *testing.T) {
			_, err := collect(t, f.eng, rec.ID, p)
			require.NoError(t, err)
		})
	}

	// A later process: new storage and engine, same session.
	store2, _ := session.NewStorage(dir)
	_, err := store2.Load(rec.ID)
	require.NoError(t, err)
	f2 := newEngineWith(t, fixtureOpts{opts: []Option{WithTurnStore(store2)}}, textContent("three"))
	_, err = collect(t, f2.eng, rec.ID, "third")
	require.NoError(t, err)
	tel.Flush(context.Background())

	turns := turnSpans(spans)
	require.Len(t, turns, 3, "want 3 turn spans, got %d", len(turns))
	for i, s := range turns {
		got := attr(s, "gen_ai.conversation.id").AsString()
		assert.Equal(t, rec.ID, got, "turn %d: conversation id %q", i+1, got)
		assert.Equal(t, int64(i+1), attr(s, "turn.index").AsInt64(), "turn %d: turn.index", i+1)
		assert.False(t, s.Parent.IsValid(), "turn %d is not a trace root", i+1)
		if i == 0 {
			assert.Len(t, s.Links, 0, "first turn has links: %v", s.Links)
			continue
		}
		prev := turns[i-1].SpanContext
		assert.NotEqual(t, prev.TraceID(), s.SpanContext.TraceID(), "turn %d shares a trace with the previous turn", i+1)
		assert.Len(t, s.Links, 1, "turn %d does not link to turn %d: %+v", i+1, i, s.Links)
		assert.Equal(t, prev.SpanID(), s.Links[0].SpanContext.SpanID(), "turn %d does not link to turn %d: %+v", i+1, i, s.Links)
		assert.Equal(t, prev.TraceID(), s.Links[0].SpanContext.TraceID(), "turn %d does not link to turn %d: %+v", i+1, i, s.Links)
	}
}

type countingStore struct{ sets int }

func (c *countingStore) LastTurn(string) (string, int) { return "", 0 }
func (c *countingStore) SetLastTurn(string, string, int) error {
	c.sets++
	return nil
}

// With telemetry off spans carry no trace context, so nothing is saved.
func TestTurnNotRecordedWithoutTrace(t *testing.T) {
	store := &countingStore{}
	e := &Engine{turns: store}
	e.recordTurn(context.Background(), "s", trace.SpanFromContext(context.Background()), 1)
	require.Equal(t, 0, store.sets, "turn recorded without a trace")
}

// TestUsageChargeCacheMissEvent verifies Charge emits a cache_miss trace span
// event on a multi-turn session when input >= 1024, cached == 0, and
// cache_write > 0 (indicating an unexpected prefix break), and does not on
// the first call or when cache hits occur.
func TestUsageChargeCacheMissEvent(t *testing.T) {
	tel, spans := testTelemetry()
	spans.Reset()

	tr := NewUsageTracker(nil)
	ctx, span := otel.Tracer(observability.ServiceName).Start(context.Background(), "cache-miss-test")

	// Call 1 (prevCalls == 0): cold start, no cache_miss event.
	tr.Charge(ctx, Charge{
		Session:     "s-miss",
		Model:       "claude-opus-5",
		Purpose:     api.PurposeTurn,
		Usage:       &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 2000, CandidatesTokenCount: 50},
		CacheWrites: 2000,
	})
	// Call 2 (prevCalls == 1, cached > 0): cache hit, no cache_miss event.
	tr.Charge(ctx, Charge{
		Session: "s-miss",
		Model:   "claude-opus-5",
		Purpose: api.PurposeTurn,
		Usage:   &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 2200, CachedContentTokenCount: 2000, CandidatesTokenCount: 50},
	})
	// Call 3 (prevCalls == 2, input >= 1024, cached == 0, cache_write > 0): unexpected cache miss!
	tr.Charge(ctx, Charge{
		Session:     "s-miss",
		Model:       "claude-opus-5",
		Purpose:     api.PurposeTurn,
		Usage:       &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 2400, CandidatesTokenCount: 50},
		CacheWrites: 2400,
	})
	// Also exercise RecordCall with cache writes and cache hits.
	tr.RecordCall(ctx, "s-rec", "claude-opus-5", &genai.GenerateContentResponseUsageMetadata{
		PromptTokenCount:        1500,
		CachedContentTokenCount: 1000,
		CandidatesTokenCount:    40,
	}, 500)

	span.End()
	tel.Flush(context.Background())

	var missEvents []sdktrace.Event
	for _, s := range spans.GetSpans() {
		if s.Name == "cache-miss-test" {
			for _, ev := range s.Events {
				if ev.Name == "cache_miss" {
					missEvents = append(missEvents, ev)
				}
			}
		}
	}
	require.Len(t, missEvents, 1, "expected exactly one cache_miss event on call 3")
	var gotModel string
	var gotPrev, gotInput, gotWrite int64
	for _, kv := range missEvents[0].Attributes {
		switch string(kv.Key) {
		case "model":
			gotModel = kv.Value.AsString()
		case "prev_calls":
			gotPrev = kv.Value.AsInt64()
		case "input_tokens":
			gotInput = kv.Value.AsInt64()
		case "cache_write_tokens":
			gotWrite = kv.Value.AsInt64()
		}
	}
	assert.Equal(t, "claude-opus-5", gotModel)
	assert.Equal(t, int64(2), gotPrev)
	assert.Equal(t, int64(2400), gotInput)
	assert.Equal(t, int64(2400), gotWrite)
}

// TestUsageChargeTierSwitchCacheTax verifies Charge emits a structured
// tier.switch_cache_tax span event whenever a conversational turn switches
// models and incurs uncached prefill tokens (cache creation + uncached input),
// ignoring same-model calls and out-of-band non-turn calls, and isolating
// detection per cache scope (Implements: TIER-13).
func TestUsageChargeTierSwitchCacheTax(t *testing.T) {
	tel, spans := testTelemetry()
	spans.Reset()

	tr := NewUsageTracker(nil)
	ctx, span := otel.Tracer(observability.ServiceName).Start(context.Background(), "switch-cache-tax-test")

	// 1. Initial call on Mid: no prior model, no switch tax event.
	tr.Charge(ctx, Charge{
		Session:     "s-switch",
		Model:       "claude-sonnet-5",
		Purpose:     api.PurposeTurn,
		Usage:       &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 3000, CandidatesTokenCount: 100},
		CacheWrites: 2500,
	})
	// 2. Same model call: no switch tax event.
	tr.Charge(ctx, Charge{
		Session: "s-switch",
		Model:   "claude-sonnet-5",
		Purpose: api.PurposeTurn,
		Usage:   &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 3200, CachedContentTokenCount: 3000, CandidatesTokenCount: 80},
	})
	// 3. Out-of-band review call on another model: must not emit switch tax or overwrite turn model.
	tr.Charge(ctx, Charge{
		Session: "s-switch",
		Model:   "claude-haiku-4-5",
		Purpose: api.PurposeReview,
		Usage:   &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1200, CandidatesTokenCount: 20},
	})
	// 4. Cross-model switch to Frontier with uncached prefill (3500 cache write + 1000 uncached input = 4500).
	tr.Charge(ctx, Charge{
		Session:     "s-switch",
		Model:       "claude-opus-5",
		Purpose:     api.PurposeTurn,
		Usage:       &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 5000, CachedContentTokenCount: 500, CandidatesTokenCount: 150},
		CacheWrites: 3500,
	})
	// 5. Sub-agent scope starts on Mid (first call in its scope -> no event), then promotes to Frontier.
	tr.Charge(ctx, Charge{
		Session:     "s-switch",
		Scope:       "subagent-coder-1",
		Model:       "claude-sonnet-5",
		Purpose:     api.PurposeTurn,
		Usage:       &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 2000, CandidatesTokenCount: 50},
		CacheWrites: 2000,
	})
	tr.Charge(ctx, Charge{
		Session:     "s-switch",
		Scope:       "subagent-coder-1",
		Model:       "claude-opus-5",
		Purpose:     api.PurposeTurn,
		Usage:       &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 2800, CandidatesTokenCount: 90},
		CacheWrites: 2200,
	})
	tr.Forget("subagent-coder-1")

	span.End()
	tel.Flush(context.Background())

	var events []sdktrace.Event
	for _, s := range spans.GetSpans() {
		if s.Name == "switch-cache-tax-test" {
			for _, ev := range s.Events {
				if ev.Name == "tier.switch_cache_tax" {
					events = append(events, ev)
				}
			}
		}
	}
	require.Len(t, events, 2, "expected one event for main session switch and one for sub-agent promotion")

	readAttrs := func(ev sdktrace.Event) (from, to string, write, uncached, total int64) {
		for _, kv := range ev.Attributes {
			switch string(kv.Key) {
			case "from_model":
				from = kv.Value.AsString()
			case "to_model":
				to = kv.Value.AsString()
			case "cache_creation_tokens":
				write = kv.Value.AsInt64()
			case "uncached_input_tokens":
				uncached = kv.Value.AsInt64()
			case "total_uncached_prefill_tokens":
				total = kv.Value.AsInt64()
			}
		}
		return
	}

	from, to, write, uncached, total := readAttrs(events[0])
	assert.Equal(t, "claude-sonnet-5", from)
	assert.Equal(t, "claude-opus-5", to)
	assert.Equal(t, int64(3500), write)
	assert.Equal(t, int64(1000), uncached)
	assert.Equal(t, int64(4500), total)

	from, to, write, uncached, total = readAttrs(events[1])
	assert.Equal(t, "claude-sonnet-5", from)
	assert.Equal(t, "claude-opus-5", to)
	assert.Equal(t, int64(2200), write)
	assert.Equal(t, int64(600), uncached)
	assert.Equal(t, int64(2800), total)
}

type multiChunkModel struct {
	name string
}

func (m multiChunkModel) Name() string                     { return m.name }
func (m multiChunkModel) Capabilities() model.Capabilities { return model.Capabilities{} }
func (m multiChunkModel) GenerateContent(_ context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if !yield(&model.LLMResponse{Partial: true, Content: genai.NewContentFromText("hel", genai.RoleModel)}, nil) {
			return
		}
		yield(&model.LLMResponse{Partial: false, Content: genai.NewContentFromText("hello", genai.RoleModel)}, nil)
	}
}

func TestSettingsModelRecordsTTFT(t *testing.T) {
	sm := &settingsModel{inner: multiChunkModel{name: "claude-opus-5"}, provider: "anthropic"}
	req := &model.LLMRequest{Contents: []*genai.Content{genai.NewContentFromText("hi", genai.RoleUser)}}
	var count int
	for resp, err := range sm.GenerateContent(context.Background(), req, true) {
		require.NoError(t, err)
		require.NotNil(t, resp)
		count++
	}
	assert.Equal(t, 2, count)
}

type recordingSkillStore struct {
	mu      sync.Mutex
	records []struct {
		sessionID string
		delta     session.SkillUsageDelta
	}
}

func (r *recordingSkillStore) RecordSkillUsage(sessionID string, delta session.SkillUsageDelta) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, struct {
		sessionID string
		delta     session.SkillUsageDelta
	}{sessionID: sessionID, delta: delta})
	return nil
}

func TestAfterToolRecordsSkillUsage(t *testing.T) {
	skillRoot := t.TempDir()
	skillDir := filepath.Join(skillRoot, "refskill")
	require.NoError(t, os.MkdirAll(filepath.Join(skillDir, "references"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: refskill\ndescription: has ref\n---\nInstructions.\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(skillDir, "references", "guide.md"), []byte("Guide content."), 0o644))

	store, err := session.NewStorage(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { store.Release() })
	rec, err := store.CreateSession("s-skill-tools", "Skill tools", "conductor")
	require.NoError(t, err)
	require.NoError(t, store.AddMessage("user", "use refskill"))

	f := newEngineWith(t, fixtureOpts{
		opts: []Option{WithSkillUsageStore(store)},
	},
		toolCall("activate_skill", map[string]any{"skill_name": "refskill"}),
		toolCall("read_skill_file", map[string]any{"skill_name": "refskill", "path": "references/guide.md"}),
		toolCall("read_skill_file", map[string]any{"skill_name": "refskill", "path": "references/missing.md"}),
		textContent("done"),
	)
	require.NoError(t, f.eng.skillProv.DiscoverExternal([]string{skillRoot}))

	_, err = collect(t, f.eng, rec.ID, "use refskill")
	require.NoError(t, err)

	active := store.Active()
	require.NotNil(t, active)
	require.Len(t, active.Skills, 1)
	assert.Equal(t, session.SkillSummary{
		Name:        "refskill",
		Type:        skills.SkillTypeReferences,
		AppliedType: skills.SkillTypeReferences,
		Activations: 1,
		RefsRead:    1,
		Failures:    1,
	}, active.Skills[0])
}

func TestRecordSkillToolUnit(t *testing.T) {
	recStore := &recordingSkillStore{}
	prov, err := skills.NewProvider()
	require.NoError(t, err)
	eng := &Engine{skillProv: prov, skillUsage: recStore}

	st := &runState{sessionID: "s-unit"}
	st.promotedToFrontier.Store(true)
	baseCtx := withActiveTier(context.WithValue(context.Background(), runStateKey{}, st), tiers.Mid)
	actx := fakeAgentCtx{ctx: baseCtx, agentName: "architect", sessionID: "s-unit"}

	tests := []struct {
		name      string
		tool      string
		args      map[string]any
		result    map[string]any
		decision  string
		wantDelta *session.SkillUsageDelta
	}{
		{
			name:     "non-skill tool ignored",
			tool:     "read_file",
			args:     map[string]any{"path": "a.go"},
			decision: "ok",
		},
		{
			name:     "empty skill name ignored",
			tool:     "activate_skill",
			args:     map[string]any{},
			decision: "ok",
		},
		{
			name:      "failed activate_skill records failure",
			tool:      "activate_skill",
			args:      map[string]any{"skill_name": "ghost"},
			decision:  "error",
			wantDelta: &session.SkillUsageDelta{Name: "ghost", Failures: 1},
		},
		{
			name:      "run_skill_script ok",
			tool:      "run_skill_script",
			args:      map[string]any{"skill": "deploy", "script": "check"},
			result:    map[string]any{"exit_code": 0},
			decision:  "ok",
			wantDelta: &session.SkillUsageDelta{Name: "deploy", Type: skills.SkillTypeScripts, AppliedType: skills.SkillTypeScripts, ScriptsRun: 1},
		},
		{
			name:      "run_skill_script nonzero exit counts run and failure",
			tool:      "run_skill_script",
			args:      map[string]any{"skill": "deploy", "script": "check"},
			result:    map[string]any{"exit_code": 1},
			decision:  "exit",
			wantDelta: &session.SkillUsageDelta{Name: "deploy", AppliedType: skills.SkillTypeScripts, ScriptsRun: 1, Failures: 1},
		},
		{
			name:      "run_skill_script timed out counts run and failure",
			tool:      "run_skill_script",
			args:      map[string]any{"skill": "deploy", "script": "check"},
			result:    map[string]any{"timed_out": true},
			decision:  "ok",
			wantDelta: &session.SkillUsageDelta{Name: "deploy", AppliedType: skills.SkillTypeScripts, ScriptsRun: 1, Failures: 1},
		},
		{
			name:      "run_skill_script refused before running counts failure only",
			tool:      "run_skill_script",
			args:      map[string]any{"skill": "deploy", "script": "check"},
			result:    map[string]any{"error": "blocked"},
			decision:  "error",
			wantDelta: &session.SkillUsageDelta{Name: "deploy", Failures: 1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := len(recStore.records)
			eng.recordSkillTool(actx, tc.tool, tc.args, tc.result, tc.decision)
			if tc.wantDelta == nil {
				assert.Len(t, recStore.records, before)
				return
			}
			require.Len(t, recStore.records, before+1)
			got := recStore.records[len(recStore.records)-1]
			assert.Equal(t, "s-unit", got.sessionID)
			assert.Equal(t, *tc.wantDelta, got.delta)
		})
	}
}
