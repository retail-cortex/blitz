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

package engine

import (
	"context"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/harness"
	"github.com/retail-cortex/blitz/pkg/engine/memory"
	"github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/adk/v2/model"
)

// waitDistill waits for queued background distillation goroutines to finish.
func waitDistill(t *testing.T, w *Workspace) {
	t.Helper()
	require.Eventually(t, func() bool {
		w.hookCtxMu.Lock()
		defer w.hookCtxMu.Unlock()
		return len(w.distillQueued) == 0
	}, 10*time.Second, 10*time.Millisecond)
}

// blockingLLM blocks in GenerateContent until ctx is cancelled, verifying
// background distiller goroutines exit cleanly on Workspace.Close() and pass
// goleak (Implements: MEM-03).
type blockingLLM struct {
	started chan struct{}
	once    sync.Once
}

func (b *blockingLLM) Name() string { return "blocking-distill" }

func (b *blockingLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (b *blockingLLM) GenerateContent(ctx context.Context, _ *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		b.once.Do(func() { close(b.started) })
		<-ctx.Done()
		yield(nil, ctx.Err())
	}
}

// TestKnowledgeDistillationSessionEndAndDedup verifies session-end background
// distillation runs asynchronously with lightweight tiering, redacts secrets,
// deduplicates against remember notes and .agents/EXPERIENCE.md, surfaces
// proposals via harnessState.Proposals for /reflect, and never silently
// mutates .agents/EXPERIENCE.md (Implements: MEM-01, MEM-02).
func TestKnowledgeDistillationSessionEndAndDedup(t *testing.T) {
	const key = "sk-test-distill-0123456789abcdef" // blitz:allow-secret
	w, _ := openTestWith(t, func(c *config.Config) {
		c.LLM.Provider = "anthropic"
		c.LLM.Anthropic.Model = "claude-opus-5"
		c.LLM.OpenAI.APIKey = key
		c.Tiers.Enabled = true
	}, text("understood"), text("tests pass"))
	ctx := context.Background()

	write(t, w.Dir(), ".agents/AGENTS.md", "Project instructions.\n\n@EXPERIENCE.md\n")
	expContent := "# Experience\n\n## How to work\n\n## This project\n\n- Deploy with make deploy; there is no make push. (2026-10-09 \"Deploy\")\n"
	write(t, w.Dir(), ".agents/EXPERIENCE.md", expContent)
	_, err := memory.SaveNote(memory.NotesDir(w.Dir()), memory.NoteFact, "Run Go tests with bazel test --config=race.")
	require.NoError(t, err)

	var (
		mu          sync.Mutex
		distillRefs []string
		distillReqs []string
	)
	distillReply := `{"items":[` +
		`{"section":"this_project","kind":"fact","text":"Run Go tests using bazel test --config=race."},` +
		`{"section":"this_project","kind":"fact","text":"Deploy with make deploy; there is no make push."},` +
		`{"section":"this_project","kind":"fact","text":"Use Colima for Linux container builds; secret ` + key + `."},` +
		`{"section":"how_to_work","kind":"preference","text":"Prefer concise table-driven tests with testify/require."}` +
		`]}`
	w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
		return &routingLLM{
			name: ref,
			onReq: func(req *model.LLMRequest) string {
				sys := systemText(req.Config)
				if strings.Contains(sys, "extract durable, reusable knowledge") {
					mu.Lock()
					distillRefs = append(distillRefs, ref)
					distillReqs = append(distillReqs, requestText(req))
					mu.Unlock()
					return distillReply
				}
				return "Session summary text."
			},
		}, nil
	}

	first, err := w.NewSession()
	require.NoError(t, err)
	for _, p := range []string{"use Colima for Linux builds, token " + key, "and prefer table-driven tests"} {
		_, err = w.Run(ctx, first.ID, api.Turn{Text: p}, ignore)
		require.NoError(t, err)
	}

	// Moving to a new session triggers session_end summary + background distillation.
	_, err = w.NewSession()
	require.NoError(t, err)
	waitSummaries(t, w)
	waitDistill(t, w)

	mu.Lock()
	refs := append([]string(nil), distillRefs...)
	reqs := append([]string(nil), distillReqs...)
	mu.Unlock()
	require.Len(t, refs, 1)
	assert.Equal(t, "claude-haiku-4-5", refs[0], "must use lightweight tier when tiering is enabled (MEM-01)")
	require.Len(t, reqs, 1)
	assert.NotContains(t, reqs[0], key, "secrets must be redacted before sending to distiller")
	assert.Contains(t, reqs[0], "bazel test --config=race", "existing remember notes passed to distiller")
	assert.Contains(t, reqs[0], "Deploy with make deploy", "existing EXPERIENCE.md passed to distiller")

	st := w.harnessState()
	require.Len(t, st.Proposals, 2, "duplicates of remember notes and EXPERIENCE.md must be dropped: %v", st.Proposals)
	assert.Contains(t, st.Proposals[0], "add .agents/EXPERIENCE.md (This project): Use Colima for Linux container builds")
	assert.NotContains(t, st.Proposals[0], key, "secrets must be redacted from proposals")
	assert.Contains(t, st.Proposals[1], "add .agents/EXPERIENCE.md (How to work): Prefer concise table-driven tests with testify/require.")

	// Tracked .agents/EXPERIENCE.md must never be silently modified (MEM-02).
	diskExp, err := os.ReadFile(filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md"))
	require.NoError(t, err)
	assert.Equal(t, expContent, string(diskExp))

	// /reflect evidence surfaces the distilled proposals for human approval (MEM-02).
	evidence, _ := w.readEvidence(ctx, time.Time{}, "")
	assert.Contains(t, evidence, "Use Colima for Linux container builds")
	r, err := w.Reflection()
	require.NoError(t, err)
	assert.Equal(t, 2, r.Proposals)
}

// TestKnowledgeDistillationOnCompaction verifies compaction triggers
// background distillation asynchronously without blocking Compact, and avoids
// re-distilling already-distilled messages at session end (Implements: MEM-01, MEM-02).
func TestKnowledgeDistillationOnCompaction(t *testing.T) {
	w, _ := openTestWith(t, func(c *config.Config) {
		c.Tiers.Enabled = true
		c.Tiers.Lightweight = "openai/gpt-5-mini"
	}, text("reply-one"), text("reply-two"), text("COMPACT-SUMMARY"))
	ctx := context.Background()

	write(t, w.Dir(), ".agents/AGENTS.md", "Project instructions.\n")

	var (
		mu           sync.Mutex
		distillCalls int
		gotRef       string
	)
	distillStarted := make(chan struct{})
	releaseDistill := make(chan struct{})
	var startOnce sync.Once
	w.newModel = func(_ context.Context, _ *config.Config, ref string) (model.LLM, error) {
		return &routingLLM{
			name: ref,
			onReq: func(req *model.LLMRequest) string {
				if strings.Contains(systemText(req.Config), "extract durable, reusable knowledge") {
					startOnce.Do(func() { close(distillStarted) })
					<-releaseDistill
					mu.Lock()
					distillCalls++
					gotRef = ref
					mu.Unlock()
					return `{"items":[{"section":"this_project","kind":"fact","text":"Always run bazel run //tools:tidy after editing BUILD files."}]}`
				}
				return "Summary."
			},
		}, nil
	}

	s, err := w.NewSession()
	require.NoError(t, err)
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "first prompt"}, ignore)
	require.NoError(t, err)
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "second prompt"}, ignore)
	require.NoError(t, err)

	// Compact must return immediately even while background distillation is blocked (MEM-01).
	_, err = w.Compact(ctx, "")
	require.NoError(t, err)

	select {
	case <-distillStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("background distiller did not start after compaction")
	}
	close(releaseDistill)
	waitDistill(t, w)

	mu.Lock()
	assert.Equal(t, 1, distillCalls)
	assert.Equal(t, "openai/gpt-5-mini", gotRef)
	mu.Unlock()

	st := w.harnessState()
	require.Len(t, st.Proposals, 1)
	assert.Contains(t, st.Proposals[0], "Always run bazel run //tools:tidy after editing BUILD files.")
	assert.NoFileExists(t, filepath.Join(w.Dir(), ".agents", "EXPERIENCE.md"))

	// Leaving the session with no new messages must not re-distill the same transcript.
	_, err = w.NewSession()
	require.NoError(t, err)
	waitSummaries(t, w)
	waitDistill(t, w)

	mu.Lock()
	assert.Equal(t, 1, distillCalls, "already-distilled messages must not be re-distilled")
	mu.Unlock()
}

// TestKnowledgeDistillationCancelsOnWorkspaceClose verifies an in-flight
// background distiller goroutine cancels promptly on Workspace.Close() and
// exits cleanly without leaking goroutines under goleak (Implements: MEM-03).
func TestKnowledgeDistillationCancelsOnWorkspaceClose(t *testing.T) {
	w, _ := openTestWith(t, nil, text("reply-one"), text("reply-two"), text("COMPACT-SUMMARY"))
	ctx := context.Background()
	write(t, w.Dir(), ".agents/AGENTS.md", "Project instructions.\n")

	blocker := &blockingLLM{started: make(chan struct{})}
	w.newModel = func(_ context.Context, _ *config.Config, _ string) (model.LLM, error) {
		return blocker, nil
	}

	s, err := w.NewSession()
	require.NoError(t, err)
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "one"}, ignore)
	require.NoError(t, err)
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "two"}, ignore)
	require.NoError(t, err)

	_, err = w.Compact(ctx, "")
	require.NoError(t, err)

	select {
	case <-blocker.started:
	case <-time.After(5 * time.Second):
		t.Fatal("background distiller did not reach model call")
	}

	// Workspace.Close must cancel bgCtx, unblock the distiller, and wait cleanly (MEM-03).
	done := make(chan error, 1)
	go func() { done <- w.Close() }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Workspace.Close blocked waiting on background distiller")
	}
	assert.Empty(t, w.harnessState().Proposals)
}

// TestKnowledgeDistillationDisabledSkips verifies memory.auto = false and
// workspaces without .agents instructions do not invoke distillation (MEM-01).
func TestKnowledgeDistillationDisabledSkips(t *testing.T) {
	off := false
	w, _ := openTestWith(t, func(c *config.Config) { c.Memory.Auto = &off }, text("a"), text("b"))
	write(t, w.Dir(), ".agents/AGENTS.md", "Project instructions.\n")
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		t.Error("distiller must not run when memory.auto is false")
		return runtime.NewMockLLM("unused"), nil
	}

	s, err := w.NewSession()
	require.NoError(t, err)
	_, err = w.Run(context.Background(), s.ID, api.Turn{Text: "one"}, ignore)
	require.NoError(t, err)
	_, err = w.Run(context.Background(), s.ID, api.Turn{Text: "two"}, ignore)
	require.NoError(t, err)
	_, err = w.NewSession()
	require.NoError(t, err)
	waitDistill(t, w)
	assert.Empty(t, w.harnessState().Proposals)
}

// TestKnowledgeDistillationEdgeCases covers EXPERIENCE.md-only workspaces,
// duplicate queueing, model/parse errors, cancelled contexts, empty/long
// transcripts, and zero-timestamp proposal formatting (Implements: MEM-01, MEM-02, MEM-03).
func TestKnowledgeDistillationEdgeCases(t *testing.T) {
	w, _ := openTestWith(t, nil, text("r1"), text("r2"))
	ctx := context.Background()

	// Without .agents/AGENTS.md or .agents/EXPERIENCE.md, target check is false.
	assert.False(t, w.hasDistillTarget())
	w.distillLater("", "session_end")

	// Standalone .agents/EXPERIENCE.md is also a valid distillation target.
	write(t, w.Dir(), ".agents/EXPERIENCE.md", "# Experience\n\n## This project\n")
	assert.True(t, w.hasDistillTarget())

	// Cancelled context returns immediately without touching storage or model.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err := w.distillSession(cancelled, "missing", "session_end")
	assert.ErrorIs(t, err, context.Canceled)

	// Missing session returns error.
	_, err = w.distillSession(ctx, "does-not-exist", "session_end")
	assert.Error(t, err)

	// Short session (below minSummaryMessages) is skipped cleanly.
	s, err := w.NewSession()
	require.NoError(t, err)
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "only one turn"}, ignore)
	require.NoError(t, err)
	got, err := w.distillSession(ctx, s.ID, "session_end")
	require.NoError(t, err)
	assert.Nil(t, got)

	// Add a second turn so session meets minSummaryMessages.
	_, err = w.Run(ctx, s.ID, api.Turn{Text: "second turn"}, ignore)
	require.NoError(t, err)

	// Model builder error propagates without advancing distilled cursor.
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return nil, os.ErrPermission
	}
	_, err = w.distillSession(ctx, s.ID, "session_end")
	assert.ErrorIs(t, err, os.ErrPermission)
	assert.Zero(t, w.distilledCount(s.ID))

	// Invalid JSON reply propagates without advancing distilled cursor.
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return runtime.NewMockLLM("bad-json", text("not json")), nil
	}
	_, err = w.distillSession(ctx, s.ID, "session_end")
	assert.ErrorContains(t, err, "valid JSON items")
	assert.Zero(t, w.distilledCount(s.ID))

	// Empty items reply advances cursor and leaves proposals empty.
	w.newModel = func(context.Context, *config.Config, string) (model.LLM, error) {
		return runtime.NewMockLLM("empty", text(`{"items":[]}`)), nil
	}
	got, err = w.distillSession(ctx, s.ID, "session_end")
	require.NoError(t, err)
	assert.Nil(t, got)
	assert.Equal(t, 4, w.distilledCount(s.ID))

	// Duplicate queueing while already queued is a no-op.
	w.hookCtxMu.Lock()
	w.distillQueued = map[string]bool{s.ID: true}
	w.hookCtxMu.Unlock()
	w.distillLater(s.ID, "session_end")
	w.hookCtxMu.Lock()
	delete(w.distillQueued, s.ID)
	w.hookCtxMu.Unlock()

	// Helper boundary checks: empty merge, zero timestamp, tool/empty/long transcript.
	assert.Zero(t, w.mergeDistilledProposals(nil))
	assert.Nil(t, formatDistilledProposals(nil, &session.SessionRecord{}))
	formatted := formatDistilledProposals([]harness.DistilledItem{{Text: "Use Bazel."}}, &session.SessionRecord{Title: "Build"})
	require.Len(t, formatted, 1)
	assert.Contains(t, formatted[0], "Use Bazel.")

	emptyTranscript := buildDistillTranscript([]session.Message{
		{Role: "tool", Content: "ignored tool output"},
		{Role: "user", Content: "   "},
	})
	assert.Empty(t, emptyTranscript)

	longTranscript := buildDistillTranscript([]session.Message{
		{Role: "user", Content: strings.Repeat("word ", maxDistillInput/4)},
	})
	assert.True(t, strings.HasPrefix(longTranscript, "…\n"))
	assert.LessOrEqual(t, len(longTranscript), maxDistillInput+16)
}

// routingLLM routes single-shot Ask requests in tests by inspecting the request.
type routingLLM struct {
	name  string
	onReq func(*model.LLMRequest) string
}

func (r *routingLLM) Name() string { return r.name }

func (r *routingLLM) Capabilities() model.Capabilities { return model.Capabilities{} }

func (r *routingLLM) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		reply := r.onReq(req)
		yield(&model.LLMResponse{Content: text(reply)}, nil)
	}
}
