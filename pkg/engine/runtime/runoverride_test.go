// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/tiers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

// A run with its own model answers on it and is priced by it; the engine's
// model is untouched for the next run.
func TestWithModelRunsOnlyThatRunOnTheModel(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{}, textContent("from main"))
	sonnet := NewMockLLM("claude-sonnet-5", textContent("from sonnet"))
	sonnet.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 1_000_000}

	_, err := functionResponses(t, f.eng, "s", "hi", WithModel(sonnet))
	require.NoError(t, err)
	require.Equal(t, 1, sonnet.Calls(), "override %d calls, main %d", sonnet.Calls(), f.llm.Calls())
	require.Equal(t, 0, f.llm.Calls(), "override %d calls, main %d", sonnet.Calls(), f.llm.Calls())
	want := config.DefaultPricingAt(time.Now())["claude-sonnet-5"].InputPerMTok
	u := f.eng.Usage("s")
	require.LessOrEqual(t, abs(u.CostUSD-want), 1e-9, "cost $%v, want $%v (sonnet input for 1M tokens)", u.CostUSD, want)
	require.NotEqual(t, "claude-sonnet-5", f.eng.ModelName(), "the override changed the engine's model")
	_, err = collect(t, f.eng, "s", "again")
	require.NoError(t, err, "next run: main %d, override %d, err", f.llm.Calls(), sonnet.Calls())
	require.Equal(t, 1, f.llm.Calls(), "next run: main %d, override %d, err %v", f.llm.Calls(), sonnet.Calls(), err)
	require.Equal(t, 1, sonnet.Calls(), "next run: main %d, override %d, err %v", f.llm.Calls(), sonnet.Calls(), err)
}

// A run with its own agent answers as that agent; the active agent stays.
func TestWithAgentRunsAsThatAgent(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{}, textContent("sentinel here"))
	var authors []string
	err := f.eng.Execute(context.Background(), "s", "check", func(ev *session.Event) error {
		if ev.Content != nil && ev.Author != "user" {
			authors = append(authors, ev.Author)
		}
		return nil
	}, WithAgent("sentinel"))
	require.NoError(t, err)
	require.NotEqual(t, 0, len(authors), "authors %v, want sentinel", authors)
	require.Equal(t, "sentinel", authors[len(authors)-1], "authors %v, want sentinel", authors)
	require.Equal(t, "conductor", f.eng.ActiveAgent(), "active agent changed to %s", f.eng.ActiveAgent())
	require.Error(t, f.eng.Execute(context.Background(), "s", "x", nil, WithAgent("nobody")), "ran as an unknown agent")
}

// After a turn, the next one is still the agent the run asks for: a run's
// own agent (a command's) or the active one after a switch, not the agent
// that answered last.
func TestTheAskedAgentAnswersAfterHistory(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{}, textContent("one"), textContent("two"), textContent("three"), textContent("four"))
	last := func(opts ...ExecOption) string {
		t.Helper()
		var authors []string
		require.NoError(t, f.eng.Execute(context.Background(), "s", "x", func(ev *session.Event) error {
			if ev.Content != nil && ev.Author != "user" {
				authors = append(authors, ev.Author)
			}
			return nil
		}, opts...))
		require.NotEmpty(t, authors)
		return authors[len(authors)-1]
	}
	tests := []struct {
		name string
		run  func() string
		want string
	}{
		{"the first turn", func() string { return last() }, "conductor"},
		{"a command's agent, after conductor answered", func() string { return last(WithAgent("sentinel")) }, "sentinel"},
		{"the active agent again, after sentinel answered", func() string { return last() }, "conductor"},
		{"after a switch", func() string {
			require.NoError(t, f.eng.SetActiveAgent(context.Background(), "sentinel"))
			return last()
		}, "sentinel"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.run())
		})
	}
}

// transfer_to_agent hands the rest of the turn to another agent; the next
// turn is the active agent's again.
func TestTransferLastsTheTurn(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{},
		toolCall("transfer_to_agent", map[string]any{"agent_name": "sentinel"}), textContent("sentinel here"),
		textContent("conductor again"))
	authors := func(prompt string) []string {
		t.Helper()
		var out []string
		require.NoError(t, f.eng.Execute(context.Background(), "s", prompt, func(ev *session.Event) error {
			if ev.Content != nil && ev.Author != "user" {
				out = append(out, ev.Author)
			}
			return nil
		}))
		return out
	}
	first := authors("test this")
	require.NotEmpty(t, first)
	assert.Equal(t, "sentinel", first[len(first)-1], "sentinel answers after the transfer: %v", first)
	assert.Equal(t, []string{"conductor"}, authors("thanks"), "the next turn is the active agent's")
}

// The override runs the root agent even when it is pinned, and unpinned
// sub-agents; a pinned sub-agent keeps its own model.
func TestWithModelKeepsOtherAgentsPins(t *testing.T) {
	haiku := NewMockLLM("claude-haiku-4-5", textContent("sentinel review"))
	pinnedRoot := NewMockLLM("pinned-root")
	f := newEngineWith(t, fixtureOpts{opts: []Option{WithAgentModel("sentinel", haiku), WithAgentModel("conductor", pinnedRoot)}})
	sonnet := NewMockLLM("claude-sonnet-5",
		toolCall("invoke_agent", map[string]any{"agent_name": "sentinel", "prompt": "review"}),
		toolCall("invoke_agent", map[string]any{"agent_name": "seeker", "prompt": "look"}),
		textContent("seeker answer"),
		textContent("done"))

	_, err := functionResponses(t, f.eng, "s", "go", WithModel(sonnet))
	require.NoError(t, err)
	require.Equal(t, 0, pinnedRoot.Calls(), "pinned root agent ran on its pin (%d calls), not the override", pinnedRoot.Calls())
	require.Equal(t, 1, haiku.Calls(), "pinned sub-agent got %d calls, want 1", haiku.Calls())
	// Root: invoke sentinel, invoke seeker, final answer; seeker: one answer.
	require.Equal(t, 4, sonnet.Calls(), "override got %d calls, want 4", sonnet.Calls())
}

type tierCallRecord struct {
	modelName string
	tier      string
}

type treeTierSpyLLM struct {
	name      string
	mu        sync.Mutex
	idx       int
	responses []*genai.Content
	logMu     *sync.Mutex
	log       *[]tierCallRecord
	inputs    *[]string
}

func (m *treeTierSpyLLM) Name() string                     { return m.name }
func (m *treeTierSpyLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (m *treeTierSpyLLM) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	m.logMu.Lock()
	*m.log = append(*m.log, tierCallRecord{modelName: m.name, tier: activeTierFrom(ctx)})
	if m.inputs != nil && req != nil && len(req.Contents) > 0 && len(req.Contents[0].Parts) > 0 {
		*m.inputs = append(*m.inputs, req.Contents[0].Parts[0].Text)
	}
	m.logMu.Unlock()

	m.mu.Lock()
	var resp *genai.Content
	if m.idx < len(m.responses) {
		resp = m.responses[m.idx]
		m.idx++
	} else {
		resp = textContent("from:" + m.name)
	}
	m.mu.Unlock()

	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{
			Content:      resp,
			ModelVersion: m.name,
			TurnComplete: true,
		}, nil)
	}
}

const customUntieredAgentMD = "---\nname: custom\ndisplay_name: Custom\ndescription: Untiered custom agent\ntools: []\n---\nHelp.\n"

func writeCustomUntieredAgent(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "custom.md"), []byte(customUntieredAgentMD), 0o644))
	return dir
}

// TestTransferToAgentTierRouting verifies that transfer_to_agent sub-agents in
// buildTreeLocked resolve their own tier models when tiering is enabled instead
// of inheriting the root agent's tier model (Implements: TIER-03, TIER-04, TIER-11).
func TestTransferToAgentTierRouting(t *testing.T) {
	var logMu sync.Mutex
	var calls []tierCallRecord
	newSpy := func(name string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls}
	}

	base := &settingsModel{
		inner:      newSpy("gemini-4-neon", textContent("arbiter answered"), textContent("custom answered")),
		provider:   "gemini",
		configured: "gemini",
	}
	f := newEngineWith(t, fixtureOpts{
		agentDir: writeCustomUntieredAgent(t),
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
		},
		opts: []Option{
			WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
				switch ref {
				case "gemini-3.8-flash":
					return newSpy("gemini-3.8-flash",
						toolCall("transfer_to_agent", map[string]any{"agent_name": "architect"}),
						toolCall("transfer_to_agent", map[string]any{"agent_name": "arbiter"}),
						toolCall("transfer_to_agent", map[string]any{"agent_name": "custom"}),
					), nil
				case "gemini-4-hydrogen":
					return newSpy("gemini-4-hydrogen", textContent("architect answered")), nil
				default:
					return newSpy(ref), nil
				}
			}),
		},
	})
	require.NoError(t, f.eng.SetModel(context.Background(), base))

	_, err := collect(t, f.eng, "s-1", "build feature")
	require.NoError(t, err)
	_, err = collect(t, f.eng, "s-2", "evaluate")
	require.NoError(t, err)
	_, err = collect(t, f.eng, "s-3", "custom work")
	require.NoError(t, err)

	assert.Equal(t, []tierCallRecord{
		{modelName: "gemini-3.8-flash", tier: tiers.Lightweight},
		{modelName: "gemini-4-hydrogen", tier: tiers.Mid},
		{modelName: "gemini-3.8-flash", tier: tiers.Lightweight},
		{modelName: "gemini-4-neon", tier: tiers.Frontier},
		{modelName: "gemini-3.8-flash", tier: tiers.Lightweight},
		{modelName: "gemini-4-neon", tier: ""},
	}, calls)
}

// TestTransferToAgentFlashWorkspaceModel verifies that even when the base
// workspace model already equals the root agent's tier (flash), transfer_to_agent
// sub-agents still resolve to their own mid/frontier tiers (Implements: TIER-03, TIER-04).
func TestTransferToAgentFlashWorkspaceModel(t *testing.T) {
	var logMu sync.Mutex
	var calls []tierCallRecord
	newSpy := func(name string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls}
	}

	flash := &settingsModel{
		inner:      newSpy("gemini-3.8-flash", toolCall("transfer_to_agent", map[string]any{"agent_name": "architect"})),
		provider:   "gemini",
		configured: "gemini",
	}
	f := newEngineWith(t, fixtureOpts{
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
		},
		opts: []Option{
			WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
				return newSpy(ref, textContent("mid answered")), nil
			}),
		},
	})
	require.NoError(t, f.eng.SetModel(context.Background(), flash))

	_, err := collect(t, f.eng, "s-flash-base", "write code")
	require.NoError(t, err)

	assert.Equal(t, []tierCallRecord{
		{modelName: "gemini-3.8-flash", tier: tiers.Lightweight},
		{modelName: "gemini-4-hydrogen", tier: tiers.Mid},
	}, calls)
}

// TestTransferToAgentWithModelPrecedence verifies that WithModel overrides
// tiering and WithConversationModel for root and unpinned transfer_to_agent
// sub-agents while preserving explicit agent pins (Implements: TIER-03).
func TestTransferToAgentWithModelPrecedence(t *testing.T) {
	var logMu sync.Mutex
	var calls []tierCallRecord
	newSpy := func(name string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls}
	}

	pinnedSentinel := newSpy("pinned-sentinel", textContent("sentinel pinned"))
	f := newEngineWith(t, fixtureOpts{
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
		},
		opts: []Option{
			WithAgentModel("sentinel", pinnedSentinel),
			WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
				return newSpy(ref), nil
			}),
		},
	})
	convOpus := &settingsModel{inner: newSpy("claude-opus-5"), provider: "anthropic", configured: "anthropic"}

	explicit := newSpy("explicit-run-model",
		toolCall("transfer_to_agent", map[string]any{"agent_name": "architect"}),
		textContent("architect on explicit"),
	)
	_, err := functionResponses(t, f.eng, "s-explicit", "override", WithModel(explicit), WithConversationModel(convOpus))
	require.NoError(t, err)

	explicitPinned := newSpy("explicit-run-model-2",
		toolCall("transfer_to_agent", map[string]any{"agent_name": "sentinel"}),
		textContent("done"),
	)
	_, err = functionResponses(t, f.eng, "s-explicit-pin", "override-pin", WithModel(explicitPinned))
	require.NoError(t, err)

	assert.Equal(t, []tierCallRecord{
		{modelName: "explicit-run-model", tier: ""},
		{modelName: "explicit-run-model", tier: ""},
		{modelName: "explicit-run-model-2", tier: ""},
		{modelName: "pinned-sentinel", tier: ""},
	}, calls)
}

// TestTransferToAgentConversationModelAndPins verifies that WithConversationModel
// routes tiered sub-agents relative to the conversation model's provider, keeps
// [agent_models] pins, and uses conversation model for untiered agents instead
// of falling back to workspace_model (Implements: TIER-03, TIER-04).
func TestTransferToAgentConversationModelAndPins(t *testing.T) {
	var logMu sync.Mutex
	var calls []tierCallRecord
	newSpy := func(name string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls}
	}

	pinnedSentinel := newSpy("pinned-sentinel", textContent("sentinel pinned"))
	f := newEngineWith(t, fixtureOpts{
		agentDir: writeCustomUntieredAgent(t),
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
		},
		opts: []Option{
			WithAgentModel("sentinel", pinnedSentinel),
			WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
				switch ref {
				case "anthropic/claude-haiku-4-5":
					return newSpy(ref,
						toolCall("transfer_to_agent", map[string]any{"agent_name": "architect"}),
						toolCall("transfer_to_agent", map[string]any{"agent_name": "sentinel"}),
						toolCall("transfer_to_agent", map[string]any{"agent_name": "custom"}),
					), nil
				case "anthropic/claude-sonnet-5":
					return newSpy(ref, textContent("architect sonnet")), nil
				default:
					return newSpy(ref), nil
				}
			}),
		},
	})
	convOpus := &settingsModel{inner: newSpy("claude-opus-5", textContent("custom opus")), provider: "anthropic", configured: "anthropic"}

	_, err := functionResponses(t, f.eng, "s-1", "code", WithConversationModel(convOpus))
	require.NoError(t, err)
	_, err = functionResponses(t, f.eng, "s-2", "audit", WithConversationModel(convOpus))
	require.NoError(t, err)
	_, err = functionResponses(t, f.eng, "s-3", "custom", WithConversationModel(convOpus))
	require.NoError(t, err)

	assert.Equal(t, []tierCallRecord{
		{modelName: "anthropic/claude-haiku-4-5", tier: tiers.Lightweight},
		{modelName: "anthropic/claude-sonnet-5", tier: tiers.Mid},
		{modelName: "anthropic/claude-haiku-4-5", tier: tiers.Lightweight},
		{modelName: "pinned-sentinel", tier: ""},
		{modelName: "anthropic/claude-haiku-4-5", tier: tiers.Lightweight},
		{modelName: "claude-opus-5", tier: ""},
	}, calls)
}

type escalationTransferCase struct {
	name             string
	targetAgent      string
	pinTarget        bool
	baseModelName    string
	wantEscalation   string
	wantNoticeSubstr string
	wantAdvisorInput string
}

func runEscalationTransferCase(t *testing.T, tc escalationTransferCase) {
	t.Helper()
	var logMu sync.Mutex
	var calls []tierCallRecord
	var frontierInputs []string
	newSpy := func(name string, inputs *[]string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls, inputs: inputs}
	}

	var notices []string
	var opts []Option
	if tc.pinTarget {
		pinned := newSpy("pinned-sentinel", nil,
			toolCall("read_file", map[string]any{"path": "does-not-exist.txt"}),
			textContent("sentinel done"),
		)
		opts = append(opts, WithAgentModel("sentinel", pinned))
	}

	base := &settingsModel{
		inner: newSpy(tc.baseModelName, &frontierInputs,
			toolCall("read_file", map[string]any{"path": "does-not-exist.txt"}),
			textContent("arbiter done"),
		),
		provider:   "gemini",
		configured: "gemini",
	}
	frontierAdvisor := newSpy("gemini-4-neon", &frontierInputs, textContent("Check missing path."))

	opts = append(opts,
		WithNotice(func(msg string) { notices = append(notices, msg) }),
		WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
			switch ref {
			case "gemini-3.8-flash":
				return newSpy("gemini-3.8-flash", nil,
					toolCall("transfer_to_agent", map[string]any{"agent_name": tc.targetAgent}),
				), nil
			case "gemini-4-hydrogen":
				return newSpy("gemini-4-hydrogen", nil,
					toolCall("read_file", map[string]any{"path": "does-not-exist.txt"}),
					textContent("architect done"),
				), nil
			case "gemini-4-neon":
				return frontierAdvisor, nil
			default:
				return newSpy(ref, nil), nil
			}
		}),
	)

	f := newEngineWith(t, fixtureOpts{
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
			c.Tiers.EscalateAfterFailures = 1
		},
		opts: opts,
	})
	require.NoError(t, f.eng.SetModel(context.Background(), base))

	resps, err := functionResponses(t, f.eng, "s-esc", "investigate")
	require.NoError(t, err)
	rfResp := resps["read_file"]
	require.NotNil(t, rfResp)
	if tc.wantEscalation == "" {
		assert.NotContains(t, rfResp, "frontier_escalation")
		assert.Empty(t, notices)
		return
	}
	assert.Equal(t, tc.wantEscalation, rfResp["frontier_escalation"])
	require.Len(t, notices, 1)
	assert.Contains(t, notices[0], tc.wantNoticeSubstr)
	assert.Contains(t, strings.Join(frontierInputs, "\n"), tc.wantAdvisorInput)
}

// TestTransferToAgentEscalationUsesSubagentTier verifies that afterTool
// waterfall escalation resolves the active sub-agent's own tier via
// tierCtxForAgent after transfer_to_agent rather than inheriting conductor's
// lightweight tier (Implements: TIER-03, TIER-05, TIER-11, TIER-13).
func TestTransferToAgentEscalationUsesSubagentTier(t *testing.T) {
	cases := []escalationTransferCase{
		{
			name:             "architect mid escalates with from_tier=mid",
			targetAgent:      "architect",
			baseModelName:    "gemini-4-pro-base",
			wantEscalation:   "Check missing path.",
			wantNoticeSubstr: "mid → frontier",
			wantAdvisorInput: "from mid tier",
		},
		{
			name:          "arbiter frontier does not falsely escalate",
			targetAgent:   "arbiter",
			baseModelName: "gemini-4-neon",
		},
		{
			name:          "pinned sub-agent does not escalate",
			targetAgent:   "sentinel",
			pinTarget:     true,
			baseModelName: "gemini-4-neon",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runEscalationTransferCase(t, tc)
		})
	}
}

// TestTransferToAgentPinnedRootRoutesSubagent verifies that when the root
// agent is pinned via [agent_models], Execute clears any stale inherited tier
// and unpinned transfer_to_agent sub-agents still route to their configured tier
// (Implements: TIER-03, TIER-04).
func TestTransferToAgentPinnedRootRoutesSubagent(t *testing.T) {
	var logMu sync.Mutex
	var calls []tierCallRecord
	newSpy := func(name string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls}
	}

	pinnedRoot := newSpy("pinned-conductor",
		toolCall("transfer_to_agent", map[string]any{"agent_name": "architect"}),
	)
	f := newEngineWith(t, fixtureOpts{
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
		},
		opts: []Option{
			WithAgentModel("conductor", pinnedRoot),
			WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
				return newSpy(ref, textContent("architect mid answer")), nil
			}),
		},
	})

	// Seed a stale activeTier on the caller's ctx; Execute must clear it to ""
	// for the pinned root agent while routing architect to mid.
	ctx := withActiveTier(context.Background(), tiers.Frontier)
	var authors []string
	err := f.eng.Execute(ctx, "s-pin-root", "build", func(ev *session.Event) error {
		if ev.Content != nil && ev.Author != "user" {
			authors = append(authors, ev.Author)
		}
		return nil
	})
	require.NoError(t, err)
	assert.Contains(t, authors, "architect")
	assert.Equal(t, []tierCallRecord{
		{modelName: "pinned-conductor", tier: ""},
		{modelName: "gemini-4-hydrogen", tier: tiers.Mid},
	}, calls)
}

// TestTransferToAgentTierBuilderErrorFailsOpen verifies that when tierBuilder
// fails for a transfer_to_agent sub-agent's tier model, the sub-agent fails
// open to the active fallback model without failing the turn, and runnerFor
// normalizes whitespace/case on subtask tier overrides (Implements: TIER-04, TIER-11).
func TestTransferToAgentTierBuilderErrorFailsOpen(t *testing.T) {
	var logMu sync.Mutex
	var calls []tierCallRecord
	newSpy := func(name string, resps ...*genai.Content) model.LLM {
		return &treeTierSpyLLM{name: name, responses: resps, logMu: &logMu, log: &calls}
	}

	base := &settingsModel{
		inner:      newSpy("gemini-4-neon", textContent("fallback architect"), textContent("override mid")),
		provider:   "gemini",
		configured: "gemini",
	}
	f := newEngineWith(t, fixtureOpts{
		cfg: func(c *config.Config) {
			c.LLM.Provider = "gemini"
			c.Tiers.Enabled = true
		},
		opts: []Option{
			WithTierBuilder(func(_ context.Context, ref string) (model.LLM, error) {
				if ref == "gemini-4-hydrogen" {
					return nil, errors.New("mid model temporarily unavailable")
				}
				return newSpy(ref, toolCall("transfer_to_agent", map[string]any{"agent_name": "architect"})), nil
			}),
		},
	})
	require.NoError(t, f.eng.SetModel(context.Background(), base))

	_, err := collect(t, f.eng, "s-fail-open", "implement")
	require.NoError(t, err)

	// Also verify runnerFor normalizes st.tierOverride (" MID ") and fails open.
	_, err = functionResponses(t, f.eng, "s-override", "subtask", WithTierOverride(" MID "))
	require.NoError(t, err)

	assert.Equal(t, []tierCallRecord{
		{modelName: "gemini-3.8-flash", tier: tiers.Lightweight},
		{modelName: "gemini-4-neon", tier: tiers.Mid},
		{modelName: "gemini-4-neon", tier: tiers.Mid},
	}, calls)
}
