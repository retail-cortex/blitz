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

package tui

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/session"
	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHistoryStorePersistenceAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "history")

	h, err := newHistoryStore(path, 10)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, h.Add("first prompt"))
	require.NoError(t, h.Add("line1\r\nline2\nline3"))
	require.NoError(t, h.Add(`say "hello" \ world`))

	// File stays 0600 after atomic save.
	info, err = os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// Reload in a fresh store and confirm exact round-trip of multi-line & quoted entries.
	reloaded, err := newHistoryStore(path, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{
		"first prompt",
		"line1\nline2\nline3",
		`say "hello" \ world`,
	}, reloaded.Entries())
}

func TestHistoryStoreLegacyPlainTextAndCap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history")
	raw := "/help\n" +
		"explain \"foo\" and \"bar\"\n" +
		"\"multi\\nline\"\n" +
		"   \n" +
		"fourth entry\n"
	require.NoError(t, os.WriteFile(path, []byte(raw), 0o600))

	h, err := newHistoryStore(path, 3)
	require.NoError(t, err)
	assert.Equal(t, []string{
		`explain "foo" and "bar"`,
		"multi\nline",
		"fourth entry",
	}, h.Entries())

	// Adding another entry evicts the oldest to respect cap=3.
	require.NoError(t, h.Add("fifth entry"))
	assert.Equal(t, []string{
		"multi\nline",
		"fourth entry",
		"fifth entry",
	}, h.Entries())
}

func TestHistoryStoreErrors(t *testing.T) {
	dir := t.TempDir()
	notDir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notDir, nil, 0o600))

	_, err := newHistoryStore(filepath.Join(notDir, "history"), 10)
	assert.Error(t, err)

	// Opening a directory path as history file fails on Load.
	_, err = newHistoryStore(dir, 10)
	assert.Error(t, err)

	// In-memory store with limit <= 0 uses defaultHistoryLimit and no-ops Load/Save.
	mem, err := newHistoryStore("", 0)
	require.NoError(t, err)
	assert.Equal(t, defaultHistoryLimit, mem.limit)
	require.NoError(t, mem.Load())
	require.NoError(t, mem.Save())
}

func TestHistoryStoreAddFiltersAndDuplicates(t *testing.T) {
	h, err := newHistoryStore("", 5)
	require.NoError(t, err)

	require.NoError(t, h.Add(""))
	require.NoError(t, h.Add("   \t\n  "))
	assert.Equal(t, 0, h.Len())

	require.NoError(t, h.Add("one"))
	require.NoError(t, h.Add("one")) // consecutive duplicate skipped
	require.NoError(t, h.Add("two"))
	require.NoError(t, h.Add("one")) // non-consecutive duplicate kept

	assert.Equal(t, []string{"one", "two", "one"}, h.Entries())
}

func TestHistoryStoreNavigationPreservesDraft(t *testing.T) {
	h, err := newHistoryStore("", 10)
	require.NoError(t, err)

	// Empty history returns false.
	_, ok := h.Prev("draft")
	assert.False(t, ok)
	_, ok = h.Next()
	assert.False(t, ok)

	require.NoError(t, h.Add("first"))
	require.NoError(t, h.Add("second"))

	got, ok := h.Prev("unsent draft")
	require.True(t, ok)
	assert.Equal(t, "second", got)

	got, ok = h.Prev("ignored while browsing")
	require.True(t, ok)
	assert.Equal(t, "first", got)

	// Already at oldest.
	_, ok = h.Prev("ignored")
	assert.False(t, ok)

	got, ok = h.Next()
	require.True(t, ok)
	assert.Equal(t, "second", got)

	// Stepping past newest restores the unsent draft.
	got, ok = h.Next()
	require.True(t, ok)
	assert.Equal(t, "unsent draft", got)

	// No longer browsing.
	_, ok = h.Next()
	assert.False(t, ok)
}

func TestHistoryStoreReverseSearch(t *testing.T) {
	h, err := newHistoryStore("", 10)
	require.NoError(t, err)
	require.NoError(t, h.Add("git status"))
	require.NoError(t, h.Add("fix bug in\nParser"))
	require.NoError(t, h.Add("git commit -m 'parser'"))
	require.NoError(t, h.Add("run tests"))

	tests := []struct {
		name      string
		query     string
		startIdx  int
		wantIdx   int
		wantEntry string
		wantOK    bool
	}{
		{"case-insensitive match from end", "PARSER", 10, 2, "git commit -m 'parser'", true},
		{"next older match across multiline", "parser", 1, 1, "fix bug in\nParser", true},
		{"no older match", "parser", 0, -1, "", false},
		{"negative startIdx exhausted", "git", -1, -1, "", false},
		{"empty query returns startIdx entry", "", 3, 3, "run tests", true},
		{"missing query returns false", "nonexistent", 3, -1, "", false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			idx, entry, ok := h.Search(tc.query, tc.startIdx)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantIdx, idx)
			assert.Equal(t, tc.wantEntry, entry)
		})
	}
}

func TestExtractSessionPrompts(t *testing.T) {
	tests := []struct {
		name     string
		messages []api.Message
		want     []string
	}{
		{
			name:     "empty messages returns nil",
			messages: nil,
			want:     nil,
		},
		{
			name: "keeps user prompts and steer messages while ignoring model and system kinds",
			messages: []api.Message{
				{Role: "user", Kind: "", Text: "first prompt"},
				{Role: "model", Text: "first reply"},
				{Role: "user", Kind: "steer", Text: "use tabs"},
				{Role: "user", Kind: "hook", Text: "stop hook reminder"},
				{Role: "user", Kind: "plan", Text: "proceed with plan"},
				{Role: "user", Kind: "task", Text: "background task finished"},
				{Role: "user", Kind: "other", Text: "ignored unknown kind"},
				{Role: "user", Kind: "", Text: "line1\r\nline2"},
			},
			want: []string{"first prompt", "use tabs", "line1\nline2"},
		},
		{
			name: "skips blanks and consecutive duplicates but keeps non-consecutive repeats",
			messages: []api.Message{
				{Role: "user", Text: "   \n\t "},
				{Role: "user", Text: "alpha"},
				{Role: "user", Text: "alpha"},
				{Role: "user", Kind: "steer", Text: "beta"},
				{Role: "user", Text: "alpha"},
			},
			want: []string{"alpha", "beta", "alpha"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ExtractSessionPrompts(tc.messages))
		})
	}
}

func TestHistoryStoreMergePreservesLocalCommands(t *testing.T) {
	h, err := newHistoryStore("", 6)
	require.NoError(t, err)

	// Initial seed from resumed session transcript.
	h.Merge([]string{"prompt 1", "prompt 2"})
	assert.Equal(t, []string{"prompt 1", "prompt 2"}, h.Entries())

	// Locally entered slash/shell commands and another prompt.
	require.NoError(t, h.Add("/status"))
	require.NoError(t, h.Add("!git status"))
	require.NoError(t, h.Add("prompt 3"))
	assert.Equal(t, []string{"prompt 1", "prompt 2", "/status", "!git status", "prompt 3"}, h.Entries())

	// Begin browsing to confirm Merge resets browsing state.
	got, ok := h.Prev("draft")
	require.True(t, ok)
	assert.Equal(t, "prompt 3", got)
	assert.True(t, h.Browsing())

	// Re-syncing from transcript (which lacks /slash and !shell) preserves local commands
	// and incorporates a newly added transcript prompt.
	h.Merge([]string{"prompt 1", "prompt 2", "prompt 3", "prompt 4"})
	assert.False(t, h.Browsing())
	assert.Equal(t, []string{"prompt 1", "prompt 2", "/status", "!git status", "prompt 3", "prompt 4"}, h.Entries())

	// Enforces limit cap when merged length exceeds limit.
	h.Merge([]string{"prompt 1", "prompt 2", "prompt 3", "prompt 4", "prompt 5"})
	assert.Equal(t, []string{"prompt 2", "/status", "!git status", "prompt 3", "prompt 4", "prompt 5"}, h.Entries())
}

func TestREPLSessionHistorySyncAndFirstPromptAndSteer(t *testing.T) {
	ctx := context.Background()

	t.Run("startup syncs resumed session, FirstPrompt and slash/shell commands recorded, session switch isolates history", func(t *testing.T) {
		app := newTestApp(t, nil)
		// Create session A with existing user, steer, model, and system messages.
		sA, err := app.Workspace.NewSession()
		require.NoError(t, err)
		st := local(app).Storage()
		require.NoError(t, st.Append(session.Message{Role: "user", Content: "resumed prompt A"}))
		require.NoError(t, st.Append(session.Message{Role: "user", Content: "steer A", Kind: "steer"}))
		require.NoError(t, st.Append(session.Message{Role: "model", Content: "model reply A"}))
		require.NoError(t, st.Append(session.Message{Role: "user", Content: "hook noise", Kind: "hook"}))
		require.NoError(t, st.Append(session.Message{Role: "user", Content: "plan noise", Kind: "plan"}))
		require.NoError(t, st.Append(session.Message{Role: "user", Content: "task noise", Kind: "task"}))

		histPath := filepath.Join(t.TempDir(), "history")
		f := newFakeTerminalWith(t, TerminalOptions{HistoryFile: histPath})
		app.Input = f.in
		app.FirstPrompt = "first cli prompt"

		// Drive REPL commands sequentially:
		// 1. FirstPrompt ("first cli prompt") runs automatically and is recorded in session A.
		// 2. Enter "/status" -> recorded in session A.
		// 3. Enter "!echo hi" -> recorded in session A.
		// 4. Enter "/session new" -> switches to fresh session B.
		// 5. Enter "prompt in B" -> recorded in session B.
		// 6. Enter "/session load <sA.ID>" -> returns to session A retaining /status & !echo hi.
		// 7. Send Ctrl+D (EOF) to exit cleanly.
		prompts := []string{
			"/status\r",
			"!echo hi\r",
			"/session new\r",
			"prompt in B\r",
			"/session load " + sA.ID + "\r",
			"\x04",
		}
		go func() {
			for _, p := range prompts {
				select {
				case <-f.started:
				case <-f.done:
					return
				}
				_, _ = f.w.Write([]byte(p))
			}
		}()

		captureStdout(t, func() {
			require.NoError(t, RunREPL(ctx, app))
		})

		// Active session is back to sA, with seeded prompts + FirstPrompt + local /slash & !shell retained,
		// and without hook/plan/task messages or session B's prompt.
		assert.Equal(t, []string{
			"resumed prompt A",
			"steer A",
			"first cli prompt",
			"/status",
			"!echo hi",
			"/session new",
		}, f.in.navHistory().Entries())

		// Global HistoryFile persisted entries from both sessions for Ctrl+R search.
		reloaded, err := newHistoryStore(histPath, 100)
		require.NoError(t, err)
		assert.Contains(t, reloaded.Entries(), "first cli prompt")
		assert.Contains(t, reloaded.Entries(), "/status")
		assert.Contains(t, reloaded.Entries(), "!echo hi")
		assert.Contains(t, reloaded.Entries(), "prompt in B")
	})

	t.Run("cmdCd syncs session history on workspace switch", func(t *testing.T) {
		app := newTestApp(t, nil)
		f := newFakeTerminal(t)
		app.Input = f.in
		s1, err := app.Workspace.NewSession()
		require.NoError(t, err)
		syncSessionHistoryInfo(app, s1)
		f.in.RecordHistory("/status")
		assert.Equal(t, []string{"/status"}, f.in.navHistory().Entries())

		targetDir := t.TempDir()
		nextApp := newTestApp(t, nil)
		app.Cd = func(context.Context, string) (api.Backend, *i18n.Bundle, func(), error) {
			return nextApp.Workspace, nil, func() {}, nil
		}

		// Switch workspace with an empty source session (opens a fresh session in target).
		captureStdout(t, func() { cmdCd(ctx, []string{targetDir}, app) })
		active, ok := app.Workspace.ActiveSession()
		require.True(t, ok)
		assert.NotEqual(t, s1.ID, active.ID)
		assert.Empty(t, f.in.navHistory().Entries())
	})

	t.Run("watchSteering records accepted steer entry and skips blocked steer entry", func(t *testing.T) {
		app, _ := newSteerApp(t, "steer into tests", nil)
		rec := &recordingSteerInput{fakeSteerInput: app.Input.(*fakeSteerInput)}
		app.Input = rec
		stop := watchSteering(ctx, app, local(app).Storage().Active().ID, NewPrinter(PrinterOptions{Out: io.Discard}), func(string) {})
		stop()
		assert.Equal(t, []string{"steer into tests"}, rec.recorded)

		// Blocked steer must not be recorded by watchSteering.
		appBlocked := newTestApp(t, nil)
		s, err := appBlocked.Workspace.NewSession()
		require.NoError(t, err)
		appBlocked.Workspace = &stubBackend{
			Backend: appBlocked.Workspace,
			steer:   func(string) error { return &api.BlockedError{Reason: "secret"} },
		}
		recBlocked := &recordingSteerInput{
			fakeSteerInput: &fakeSteerInput{
				LineReader: NewLineReader(strings.NewReader(""), io.Discard),
				message:    "my secret",
				typed:      make(chan struct{}),
			},
		}
		appBlocked.Input = recBlocked
		captureStdout(t, func() {
			stop2 := watchSteering(ctx, appBlocked, s.ID, NewPrinter(PrinterOptions{Out: io.Discard}), func(string) {})
			stop2()
		})
		assert.Empty(t, recBlocked.recorded)
	})
}

type recordingSteerInput struct {
	*fakeSteerInput
	recorded []string
}

func (r *recordingSteerInput) RecordHistory(entry string) {
	r.recorded = append(r.recorded, entry)
}
