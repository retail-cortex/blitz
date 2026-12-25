// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package runtime

import (
	"context"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/agents"
	"github.com/retail-cortex/blitz/pkg/engine/skills"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/session"
	"google.golang.org/genai"
)

func TestEngineExecution(t *testing.T) {
	ctx := context.Background()
	cfg := config.DefaultConfig()

	agentReg, err := agents.NewRegistry()
	require.NoError(t, err, "failed to create agent registry")

	skillProv, err := skills.NewProvider()
	require.NoError(t, err, "failed to create skill provider")

	toolReg, err := tools.NewRegistry(cfg, agentReg, skillProv)
	require.NoError(t, err, "failed to create tool registry")

	mockModel := NewMockLLM("mock-model",
		genai.NewContentFromText("Wrote the code.", genai.RoleModel),
	)

	eng, err := NewEngine(ctx, cfg, agentReg, skillProv, toolReg, mockModel)
	require.NoError(t, err, "failed to create engine")

	assert.Equal(t, "conductor", eng.ActiveAgent(), "expected active agent 'conductor', got '%s'", eng.ActiveAgent())

	var observedTexts []string
	err = eng.Execute(ctx, "session-1", "Write a hello world program", func(ev *session.Event) error {
		if ev.Content != nil {
			for _, part := range ev.Content.Parts {
				if part.Text != "" {
					observedTexts = append(observedTexts, part.Text)
				}
			}
		}
		return nil
	})

	require.NoError(t, err, "engine execution failed")

	joined := strings.Join(observedTexts, " ")
	assert.Contains(t, joined, "Wrote the code.", "expected output to contain 'Wrote the code.', got: %s", joined)

	// Test switching agent to fabricator
	err = eng.SetActiveAgent(ctx, "fabricator")
	require.NoError(t, err, "failed to switch agent to fabricator")
	assert.Equal(t, "fabricator", eng.ActiveAgent(), "expected active agent 'fabricator', got '%s'", eng.ActiveAgent())
}

// A specialist that loads skills sees the skills offered to it; one that
// can't, sees none (and the primary agent's index is the same list).
func TestSkillIndex(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Skills.Enabled = true
	agentReg, err := agents.NewRegistry()
	require.NoError(t, err)
	skillProv, err := skills.NewProvider()
	require.NoError(t, err)
	toolReg, err := tools.NewRegistry(cfg, agentReg, skillProv)
	require.NoError(t, err)
	eng, err := NewEngine(context.Background(), cfg, agentReg, skillProv, toolReg, NewMockLLM("mock-model"))
	require.NoError(t, err)

	architect, _ := agentReg.Get("architect")
	text := eng.subInstruction(architect)
	assert.Contains(t, text, "## Available Agent Skills:")
	for _, name := range []string{"**go**", "**python**", "**typescript**", "**react**", "**sql**", "**playwright**"} {
		assert.Contains(t, text, name)
	}
	sentinel, _ := agentReg.Get("sentinel")
	sentinelText := eng.subInstruction(sentinel)
	assert.Contains(t, sentinelText, "## Available Agent Skills:")
	for _, name := range []string{"**code-review**", "**playwright**", "**testing-tdd**", "**go**", "**python**", "**typescript**", "**react**", "**r**", "**sql**"} {
		assert.Contains(t, sentinelText, name)
	}
	seeker, _ := agentReg.Get("seeker")
	assert.NotContains(t, eng.subInstruction(seeker), "## Available Agent Skills:", "seeker can't activate skills")
	for _, name := range []string{"**go**", "**typescript**", "**sql**"} {
		assert.Contains(t, eng.skillIndex("conductor"), name)
	}

	// Every skill declared in a built-in agent's frontmatter skills: list
	// must exist in the built-in skill provider and be offered to that agent.
	for _, spec := range agentReg.List() {
		for _, dep := range spec.Skills {
			sk, ok := skillProv.Get(dep.Name)
			require.True(t, ok, "agent %s declares unknown skill %s", spec.Name, dep.Name)
			assert.True(t, sk.OfferedTo(spec.Name), "agent %s declares skill %s, which is not offered to it", spec.Name, dep.Name)
		}
		if len(spec.Skills) > 0 {
			assert.Contains(t, spec.Tools, "activate_skill", "agent %s declares skills without activate_skill tool", spec.Name)
		}
	}

	cfg.Skills.Enabled = false
	assert.Empty(t, eng.skillIndex("conductor"))
}

func TestRunStateChildInheritsConversationModel(t *testing.T) {
	convLLM := NewMockLLM("conversation-model")
	parent := &runState{
		sessionID:         "sess-1",
		conversationModel: convLLM,
	}
	child := parent.child(10)
	assert.Equal(t, "sess-1", child.sessionID)
	assert.Same(t, convLLM, child.conversationModel)
	assert.Equal(t, 10, child.maxTurns)
}

func TestReasoningOnlyFinishRecovery(t *testing.T) {
	thoughtOnly := func(s string) *genai.Content {
		return &genai.Content{
			Role:  genai.RoleModel,
			Parts: []*genai.Part{{Text: s, Thought: true}},
		}
	}
	sigOnly := &genai.Content{
		Role:  genai.RoleModel,
		Parts: []*genai.Part{{ThoughtSignature: []byte("sig-only")}},
	}
	thoughtPlusWhitespace := func(s string) *genai.Content {
		return &genai.Content{
			Role: genai.RoleModel,
			Parts: []*genai.Part{
				{Text: s, Thought: true},
				{Text: "   \n"},
			},
		}
	}
	thoughtPlusText := &genai.Content{
		Role: genai.RoleModel,
		Parts: []*genai.Part{
			{Text: "plan", Thought: true},
			{Text: "Final answer."},
		},
	}

	tests := []struct {
		name        string
		responses   []*genai.Content
		maxTurns    int
		wantCalls   int
		wantVisible string
		wantErrIs   error
	}{
		{
			name:        "thought-only finish recovers to visible answer on retry",
			responses:   []*genai.Content{thoughtOnly("thinking..."), textContent("Recovered answer.")},
			wantCalls:   2,
			wantVisible: "Recovered answer.",
		},
		{
			name:        "thought signature only recovers on retry",
			responses:   []*genai.Content{sigOnly, textContent("Visible after sig.")},
			wantCalls:   2,
			wantVisible: "Visible after sig.",
		},
		{
			name:        "thought plus whitespace-only text recovers via Engine guard",
			responses:   []*genai.Content{thoughtPlusWhitespace("thinking..."), textContent("Recovered from whitespace.")},
			wantCalls:   2,
			wantVisible: "Recovered from whitespace.",
		},
		{
			name:        "exhausts maxReasoningRecoveries cleanly without infinite loop",
			responses:   []*genai.Content{thoughtPlusWhitespace("t1"), thoughtPlusWhitespace("t2"), thoughtPlusWhitespace("t3"), textContent("should not reach")},
			wantCalls:   1 + maxReasoningRecoveries,
			wantVisible: "",
		},
		{
			name:      "maxTurns stops recovery",
			responses: []*genai.Content{thoughtOnly("t1"), thoughtOnly("t2"), textContent("should not reach")},
			maxTurns:  2,
			wantCalls: 2,
			wantErrIs: api.ErrMaxTurns,
		},
		{
			name:        "normal visible text does not trigger recovery",
			responses:   []*genai.Content{thoughtPlusText, textContent("extra")},
			wantCalls:   1,
			wantVisible: "Final answer.",
		},
		{
			name: "tool call does not trigger recovery",
			responses: []*genai.Content{
				{
					Role: genai.RoleModel,
					Parts: []*genai.Part{
						{Text: "thinking before tool", Thought: true},
						{FunctionCall: &genai.FunctionCall{Name: "list_files", Args: map[string]any{"path": "."}}},
					},
				},
				textContent("Listed."),
			},
			wantCalls:   2,
			wantVisible: "Listed.",
		},
		{
			name: "tool call followed by thought-only finish recovers to visible answer",
			responses: []*genai.Content{
				{
					Role:  genai.RoleModel,
					Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: "list_files", Args: map[string]any{"path": "."}}}},
				},
				thoughtOnly("analyzing tool result..."),
				textContent("All done after tool."),
			},
			wantCalls:   3,
			wantVisible: "All done after tool.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newEngineWith(t, fixtureOpts{}, tt.responses...)
			f.llm.Usage = &genai.GenerateContentResponseUsageMetadata{PromptTokenCount: 100, CandidatesTokenCount: 20}
			var opts []ExecOption
			if tt.maxTurns > 0 {
				opts = append(opts, WithMaxTurns(tt.maxTurns))
			}
			var visible []string
			err := f.eng.Execute(context.Background(), "s-rec", "go", func(ev *session.Event) error {
				if ev != nil && ev.Author != "user" && !ev.Partial && ev.Content != nil {
					for _, p := range ev.Content.Parts {
						if p != nil && !p.Thought && strings.TrimSpace(p.Text) != "" {
							visible = append(visible, p.Text)
						}
					}
				}
				return nil
			}, opts...)
			if tt.wantErrIs != nil {
				require.ErrorIs(t, err, tt.wantErrIs)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, tt.wantCalls, f.llm.Calls())
			assert.Equal(t, tt.wantVisible, strings.Join(visible, ""))
			u := f.eng.Usage("s-rec")
			assert.Equal(t, tt.wantCalls, u.Calls, "usage must account for recovery calls too")
		})
	}
}

func TestRunStateFailuresAndTouchedFiles(t *testing.T) {
	t.Run("failure history bounding and accessors", func(t *testing.T) {
		st := &runState{}
		assert.Empty(t, st.lastFailureSummary())
		assert.Nil(t, st.recentFailures())

		// Empty summary is ignored.
		st.recordFailure("")
		assert.Empty(t, st.lastFailureSummary())
		assert.Nil(t, st.recentFailures())

		// Exceeding maxFailureHistory retains only the most recent entries.
		for i := range maxFailureHistory + 3 {
			st.recordFailure("fail-" + string(rune('a'+i)))
		}
		got := st.recentFailures()
		require.Len(t, got, maxFailureHistory)
		assert.Equal(t, "fail-d", got[0])
		assert.Equal(t, got[len(got)-1], st.lastFailureSummary())
	})

	t.Run("touched files deduplication and filtering", func(t *testing.T) {
		st := &runState{}
		assert.Nil(t, st.touchedFileList())

		// Empty call is a no-op.
		st.recordTouchedFiles()
		assert.Nil(t, st.touchedFileList())

		st.recordTouchedFiles("", "   ", ".", "./a.go", "a.go", "dir/../b.go", "c.go")
		assert.Equal(t, []string{"a.go", "b.go", "c.go"}, st.touchedFileList())
	})
}

func TestEngineRecallObservationFallbacks(t *testing.T) {
	f := newEngineWith(t, fixtureOpts{opts: []Option{WithObservationDir(t.TempDir())}}, textContent("ok"))
	obsOwner := f.eng.obs.Archive("owner-sess", "from owner")
	obsADK := f.eng.obs.Archive("adk-sess", "from adk")
	obsParent := f.eng.obs.Archive("parent-sess", "from parent")

	tests := []struct {
		name      string
		nilObs    bool
		ctx       context.Context
		sessionID string
		obsID     string
		wantText  string
		wantErr   string
	}{
		{
			name:      "nil observation archive returns error",
			nilObs:    true,
			ctx:       context.Background(),
			sessionID: "s1",
			obsID:     obsOwner,
			wantErr:   "observation archive is not initialized",
		},
		{
			name:      "falls back to OwnerSession from context",
			ctx:       tools.WithOwnerSession(context.Background(), "owner-sess"),
			sessionID: "sub-sess",
			obsID:     obsOwner,
			wantText:  "from owner",
		},
		{
			name: "falls back to runState adkSessionID",
			ctx: context.WithValue(context.Background(), runStateKey{}, &runState{
				sessionID:    "sub-sess",
				adkSessionID: "adk-sess",
			}),
			sessionID: "sub-sess",
			obsID:     obsADK,
			wantText:  "from adk",
		},
		{
			name: "falls back through parent runState chain to sessionID",
			ctx: context.WithValue(
				tools.WithOwnerSession(context.Background(), "sub-sess"),
				runStateKey{},
				&runState{
					sessionID: "sub-sess",
					parent:    &runState{sessionID: "parent-sess"},
				},
			),
			sessionID: "sub-sess",
			obsID:     obsParent,
			wantText:  "from parent",
		},
		{
			name: "miss across all candidates returns original error",
			ctx: context.WithValue(
				tools.WithOwnerSession(context.Background(), "owner-sess"),
				runStateKey{},
				&runState{sessionID: "sub-sess", adkSessionID: "adk-sess", parent: &runState{sessionID: "parent-sess"}},
			),
			sessionID: "sub-sess",
			obsID:     "obs_" + strings.Repeat("0", 64),
			wantErr:   "unknown observation in this session",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			eng := f.eng
			if tc.nilObs {
				eng = &Engine{}
			}
			got, err := eng.RecallObservation(tc.ctx, tc.sessionID, tc.obsID, 0, 100)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantText, got.Text)
		})
	}
}

func TestExecuteEmptySessionIDDefaultsToDefault(t *testing.T) {
	var notices []string
	f := newEngineWith(t, fixtureOpts{
		opts: []Option{WithNotice(func(msg string) { notices = append(notices, msg) })},
	}, textContent("hello default"))

	require.NoError(t, f.eng.Execute(context.Background(), "", "hi", nil))
	assert.Equal(t, 1, f.eng.Usage("default").Calls)

	if s := f.eng.toolReg.ScriptHooks(); s != nil && s.Notify != nil {
		s.Notify(context.Background(), "hook ping")
		assert.Equal(t, []string{"hook ping"}, notices)
	}
}
