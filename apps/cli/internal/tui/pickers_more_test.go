// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The picker's state: moving in an empty list, scrolling back up, paging,
// and clearing the filter.
func TestPickStateEdges(t *testing.T) {
	labels := make([]string, 25)
	for i := range labels {
		labels[i] = fmt.Sprintf("item %02d", i)
	}
	st := newPickState(items(labels...), 24)
	assert.Equal(t, 15, st.top, "the current item is scrolled into view")
	st.handle(pickKey{kind: pkPageUp})
	assert.Equal(t, 14, st.cursor)
	assert.Equal(t, 14, st.top, "moving above the view scrolls up")
	st.handle(pickKey{kind: pkChar, r: 'z'})
	require.Empty(t, st.visible)
	st.handle(pickKey{kind: pkDown}) // nothing to move to
	done, _ := st.handle(pickKey{kind: pkEnter})
	assert.Equal(t, pickOpen, done, "Enter with nothing shown")
	var sb strings.Builder
	st.render(&sb, "Pick", 5) // too narrow: drawn at 80
	assert.Contains(t, sb.String(), "(nothing matches)")
	st.handle(pickKey{kind: pkClear})
	assert.Len(t, st.visible, 25)
}

// parsePickKeys reads page down, a lone Esc inside other input, and an
// escape sequence cut short.
func TestParsePickKeysEdges(t *testing.T) {
	cases := map[string]struct {
		in   string
		want []pickKeyKind
	}{
		"page down":       {"\x1b[6~", []pickKeyKind{pkPageDown}},
		"alt key":         {"\x1bxa", []pickKeyKind{pkEsc, pkChar, pkChar}},
		"cut short":       {"a\x1b[", []pickKeyKind{pkChar}},
		"unknown tilde":   {"\x1b[3~", nil},
		"unknown control": {"\x01", nil},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var got []pickKeyKind
			for _, k := range parsePickKeys([]byte(c.in)) {
				got = append(got, k.kind)
			}
			assert.Equal(t, c.want, got)
		})
	}
}

// pickByNumber takes a number, an item's key, or text matching one item;
// anything else cancels.
func TestPickByNumber(t *testing.T) {
	list := []PickItem{{Label: "Postgres", Detail: "server", Key: 'p'}, {Label: "SQLite", Key: 's'}, {Label: "SQL Server"}}
	cases := map[string]struct {
		answer string
		want   int
		err    error
	}{
		"number":         {"2", 1, nil},
		"key":            {"P", 0, nil},
		"unique text":    {"lite", 1, nil},
		"ambiguous text": {"sql", -1, ErrPickCancelled},
		"empty":          {"  ", -1, ErrPickCancelled},
		"out of range":   {"9", -1, ErrPickCancelled},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var shown string
			i, err := pickByNumber(context.Background(), func(_ context.Context, s string) (string, error) {
				shown = s
				return c.answer, nil
			}, "Database", list, 1)
			assert.Equal(t, c.want, i)
			assert.ErrorIs(t, err, c.err)
			assert.Contains(t, shown, "› "+" 2. SQLite")
			assert.Contains(t, shown, "server")
		})
	}
	_, err := pickByNumber(context.Background(), func(context.Context, string) (string, error) { return "", errBoom }, "x", list, 0)
	assert.ErrorIs(t, err, errBoom)
}

// failingKeys is a keyTerm whose ready or read fails.
type failingKeys struct {
	readyErr, readErr error
}

func (failingKeys) enter() error { return nil }
func (failingKeys) leave() error { return nil }
func (f failingKeys) ready(time.Duration) (bool, error) {
	return f.readErr != nil, f.readyErr
}
func (f failingKeys) read([]byte) (int, error) { return 0, f.readErr }

// Pick fails with the terminal, stops when its context ends, and offers
// nothing for no items.
func TestTerminalPickFailures(t *testing.T) {
	f := newFakeTerminal(t)
	_, err := f.in.Pick(context.Background(), "Choose", nil, 0)
	assert.ErrorIs(t, err, ErrPickCancelled, "no items")

	for name, k := range map[string]failingKeys{"ready": {readyErr: errBoom}, "read": {readErr: errBoom}} {
		t.Run(name, func(t *testing.T) {
			f.in.pickTerm = func() keyTerm { return k }
			_, err := f.in.Pick(context.Background(), "Choose", items("one"), 0)
			assert.ErrorIs(t, err, errBoom)
		})
	}

	f.in.pickTerm = func() keyTerm { return newChanKeys() }
	ctx, cancel := context.WithTimeout(context.Background(), 2*keyPollTimeout)
	defer cancel()
	_, err = f.in.Pick(ctx, "Choose", items("one"), 0)
	assert.ErrorIs(t, err, context.DeadlineExceeded)

	// Another prompt holds the terminal.
	f.in.turn <- struct{}{}
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	_, err = f.in.Pick(ctx, "Choose", items("one"), 0)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	<-f.in.turn
}

// A picker shown during a turn pauses the key watcher and hands it back.
func TestTerminalPickPausesTheKeyWatcher(t *testing.T) {
	f, keys := pickTerminal(t)
	watched := newChanKeys()
	w := startKeyWatcher(watched, func(string) {}, nil)
	defer w.close()
	f.in.keys = w
	keys.in <- []byte("\r")
	i, err := f.in.Pick(context.Background(), "Choose", items("one", "two"), 1)
	require.NoError(t, err)
	assert.Equal(t, 1, i)
	assert.GreaterOrEqual(t, watched.left.Load(), int32(1), "the watcher let go of the terminal")

	// A cancelled context stops both waiting for the watcher and reading.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = f.in.Pick(ctx, "Choose", items("one"), 0)
	assert.ErrorIs(t, err, context.Canceled)
}

// An approval without a label for its key says "matching", and fails with
// the picker.
func TestApprovalPickerEdges(t *testing.T) {
	f, keys := pickTerminal(t)
	approve := NewApprover(f.in, 0)
	req := api.ApprovalRequest{Tool: "web_fetch", Kind: api.ActionNetwork, Detail: "https://go.dev", Key: "web:go.dev"}
	keys.in <- []byte("s")
	d, err := approve(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, api.DecisionSession, d)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d, err = approve(ctx, req)
	assert.Equal(t, api.DecisionDeny, d)
	assert.ErrorIs(t, err, context.Canceled)

	ask := NewUserPrompter(f.in)
	_, err = ask(ctx, "Which?", []string{"a", "b"})
	assert.ErrorIs(t, err, context.Canceled)
}

// An ask rule asks every time, so neither prompt offers to remember the
// approval: only yes or no.
func TestApprovalUnderAnAskRule(t *testing.T) {
	req := api.ApprovalRequest{Tool: "run_shell_command", Kind: api.ActionCommand, Detail: "make", Key: "cmd:make", KeyLabel: "make", MustAsk: true}
	t.Run("picker", func(t *testing.T) {
		f, keys := pickTerminal(t)
		keys.in <- []byte("y")
		d, err := NewApprover(f.in, 0)(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, api.DecisionOnce, d)
		assert.NotContains(t, f.output(), "this session")
	})
	for _, in := range []string{"s\n", "a\n"} {
		t.Run("line "+strings.TrimSpace(in), func(t *testing.T) {
			var out bytes.Buffer
			d, err := NewApprover(NewLineReader(strings.NewReader(in), &out), 0)(context.Background(), req)
			require.NoError(t, err)
			assert.Equal(t, api.DecisionDeny, d)
			assert.Contains(t, out.String(), "[y/N]")
		})
	}
}

// On a pipe, /agent and /model show the current choice without a picker.
func TestAgentAndModelOnAPipe(t *testing.T) {
	app, _ := stubApp(t, "")
	assert.Contains(t, runCmd(t, app, "/agent"), "Current agent:")
	assert.Contains(t, runCmd(t, app, "/model"), "Current model:")
	ref, picked, ok := resumeWithPicker(context.Background(), app)
	assert.Empty(t, ref)
	assert.False(t, picked)
	assert.False(t, ok)
	_, picked = pickSession(context.Background(), app)
	assert.False(t, picked)
}

// The model picker offers pinned models and those with settings, and
// switches to the one chosen.
func TestModelPickerOffersPinsAndSettings(t *testing.T) {
	app, s := stubApp(t, "")
	f, keys := pickTerminal(t)
	app.Input = f.in
	s.listAgents = func() []api.AgentInfo {
		return []api.AgentInfo{{Name: "blitz", Active: true}, {Name: "qa", PinnedModel: "openai/gpt-5"}}
	}
	s.allModelSettings = func() map[string]config.ModelSettings {
		return map[string]config.ModelSettings{"anthropic/claude": {}, "openai/gpt-5": {}}
	}
	var set string
	s.setModel = func(ref string) (string, error) { set = ref; return "", nil }
	keys.in <- []byte("gpt\r")
	out := runCmd(t, app, "/model")
	assert.Equal(t, "openai/gpt-5", set)
	assert.Contains(t, out, "Model set to:")
	screen := f.output()
	assert.Contains(t, screen, "pinned for qa")
	assert.Contains(t, screen, "anthropic/claude")
	assert.Contains(t, screen, "has settings")
}

// The model picker offers every provider's models, each with its provider
// and facts, filtered by typing; /model --refresh asks the providers again;
// without a terminal /model prints them by provider (spec_061_models MOD-20).
func TestModelPickerListsEveryProvidersModels(t *testing.T) {
	app, s := stubApp(t, "")
	f, keys := pickTerminal(t)
	app.Input = f.in
	refreshed := false
	s.listModels = func(refresh bool) (api.ModelList, error) {
		refreshed = refreshed || refresh
		return api.ModelList{
			Providers: []api.ProviderModels{
				{Provider: "gemini", Models: []api.ListedModel{
					{ID: "gemini-4-carbon", HasPrice: true, InputPerMTok: 4, OutputPerMTok: 20, Tools: true, Context: 2_000_000},
					{ID: "gemini-3.8-flash", HasPrice: true, InputPerMTok: 0.75, OutputPerMTok: 3.75, Tools: true, Context: 1_000_000},
				}},
				{Provider: "ollama", Models: []api.ListedModel{{ID: "gemma3:12b", Context: 128_000}}},
			},
			NotSetUp: []string{"anthropic"},
		}, nil
	}
	var set string
	s.setModel = func(ref string) (string, error) { set = ref; return "", nil }
	keys.in <- []byte("carbon\r")
	runCmd(t, app, "/model")
	assert.Equal(t, "gemini/gemini-4-carbon", set)
	screen := f.output()
	assert.Contains(t, screen, "gemini/gemini-3.8-flash")
	assert.Contains(t, screen, "$0.75/$3.75 per 1M")
	assert.Contains(t, screen, "128K context")
	assert.Contains(t, screen, "ollama/gemma3:12b")
	assert.Contains(t, screen, "no tools")

	keys.in <- []byte("\x1b")
	runCmd(t, app, "/model --refresh")
	assert.True(t, refreshed)

	app.Input = &ctrlCInput{}
	out := runCmd(t, app, "/model")
	assert.Contains(t, out, "gemini/gemini-4-carbon")
	assert.Contains(t, out, "Not set up yet: anthropic")
}

func TestModelPickerAndDetailDeprecationTones(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	retired := api.ListedModel{ID: "gemini-4-argon", DeprecationDate: "2026-12-15", ReplacementModel: "gemini-4-carbon"}
	upcoming := api.ListedModel{ID: "gemini-3.1-flash-lite", DeprecationDate: "2027-05-07", ReplacementModel: "gemini-helium"}
	active := api.ListedModel{ID: "gemini-helium"}

	assert.Contains(t, modelDetailAt("gemini", retired, now), "retired 2026-12-15 -> gemini-4-carbon")
	assert.Contains(t, modelDetailAt("gemini", upcoming, now), "deprecated 2027-05-07 -> gemini-helium")
	assert.NotContains(t, modelDetailAt("gemini", active, now), "deprecated")
	assert.NotContains(t, modelDetailAt("gemini", active, now), "retired")

	// Picker renders yellow for "warn" and red for "danger".
	prevColor := ColorOn()
	SetColor(true, nil)
	t.Cleanup(func() { SetColor(prevColor, nil) })

	st := newPickState([]PickItem{
		{Label: "gemini/gemini-helium", Detail: "gemini"},
		{Label: "gemini/gemini-3.1-flash-lite", Detail: "deprecated 2027-05-07 -> gemini-helium", Tone: config.DeprecationWarn},
		{Label: "gemini/gemini-4-argon", Detail: "retired 2026-12-15 -> gemini-4-carbon", Tone: config.DeprecationDanger},
	}, 2)
	var sb strings.Builder
	st.render(&sb, "Model", 120)
	rendered := sb.String()
	assert.Contains(t, rendered, Yellow+"gemini/gemini-3.1-flash-lite")
	assert.Contains(t, rendered, Red+Bold+"❯ ")

	var numbered string
	_, err := pickByNumber(context.Background(), func(_ context.Context, s string) (string, error) {
		numbered = s
		return "1", nil
	}, "Model", st.items, 0)
	require.NoError(t, err)
	assert.Contains(t, numbered, Yellow+"gemini/gemini-3.1-flash-lite")
	assert.Contains(t, numbered, Red+"gemini/gemini-4-argon")

	// Full /model picker and printModels color deprecated entries.
	app, s := stubApp(t, "")
	f, keys := pickTerminal(t)
	app.Input = f.in
	s.listModels = func(bool) (api.ModelList, error) {
		return api.ModelList{
			Providers: []api.ProviderModels{{
				Provider: "gemini",
				Models: []api.ListedModel{
					{ID: "gemini-helium"},
					{ID: "gemini-3.1-flash-lite", DeprecationDate: "2099-05-07", ReplacementModel: "gemini-helium"},
					{ID: "gemini-4-argon", DeprecationDate: "2020-01-01", ReplacementModel: "gemini-4-carbon"},
				},
			}},
		}, nil
	}
	keys.in <- []byte("\x1b")
	runCmd(t, app, "/model")
	screen := f.output()
	assert.Contains(t, screen, Yellow+"gemini/gemini-3.1-flash-lite")
	assert.Contains(t, screen, Red+"gemini/gemini-4-argon")

	app.Input = &ctrlCInput{}
	printed := runCmd(t, app, "/model")
	assert.Contains(t, printed, Yellow+"gemini/gemini-3.1-flash-lite")
	assert.Contains(t, printed, Red+"gemini/gemini-4-argon")
	assert.Contains(t, printed, "deprecated 2099-05-07 -> gemini-helium")
	assert.Contains(t, printed, "retired 2020-01-01 -> gemini-4-carbon")
}

// The session picker leaves out the active session, empty ones and
// snapshots (offered by name), and says when there's nothing to resume.
func TestSessionPickerChoices(t *testing.T) {
	app, s := stubApp(t, "")
	f, keys := pickTerminal(t)
	app.Input = f.in
	s.activeSession = func() (api.SessionInfo, bool) { return api.SessionInfo{ID: "now"}, true }
	s.listSessions = func(all bool) ([]api.SessionInfo, error) {
		if all {
			return []api.SessionInfo{{ID: "snap1", Snapshot: "base", Title: "Base"}}, nil
		}
		return []api.SessionInfo{{ID: "now", MessageCount: 3}, {ID: "empty"}, {ID: "snap1", Snapshot: "base", MessageCount: 2},
			{ID: "older", Title: "Older work", MessageCount: 4, Updated: time.Now()}}, nil
	}
	var loaded string
	s.loadSession = func(ref string) (api.SessionInfo, bool, error) {
		loaded = ref
		return api.SessionInfo{ID: ref}, false, nil
	}
	keys.in <- []byte("snapshot\r")
	runCmd(t, app, "/resume")
	assert.Equal(t, "base", loaded)
	screen := f.output()
	assert.Contains(t, screen, "Older work")
	assert.NotContains(t, screen, "empty")

	s.listSessions = func(bool) ([]api.SessionInfo, error) { return nil, nil }
	assert.Contains(t, runCmd(t, app, "/resume"), "No other sessions in this workspace.")
	s.listSessions = func(bool) ([]api.SessionInfo, error) { return nil, errBoom }
	assert.Contains(t, runCmd(t, app, "/resume"), "Error listing sessions: boom", "a failed list isn't a cancel")
}

// The session picker shows at most fifty sessions.
func TestSessionPickerCapsTheList(t *testing.T) {
	app, s := stubApp(t, "")
	f, keys := pickTerminal(t)
	app.Input = f.in
	var list []api.SessionInfo
	for i := range 60 {
		list = append(list, api.SessionInfo{ID: fmt.Sprintf("s%02d", i), MessageCount: 1})
	}
	s.listSessions = func(all bool) ([]api.SessionInfo, error) {
		if all {
			return nil, nil
		}
		return list, nil
	}
	keys.in <- []byte("\x1b[F") // ignored
	keys.in <- []byte("\x1b")
	_, picked := pickSession(context.Background(), app)
	assert.False(t, picked)
	assert.Contains(t, f.output(), "1/50")
}

// The terminal's history file is created owner-only, and one that can't
// be made is an error.
func TestTerminalHistoryFile(t *testing.T) {
	dir := t.TempDir()
	history := filepath.Join(dir, "sub", "history")
	f := newFakeTerminalWith(t, TerminalOptions{HistoryFile: history})
	require.NotNil(t, f)
	info, err := os.Stat(history)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	notDir := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(notDir, nil, 0o600))
	_, err = newTerminalInput(TerminalOptions{HistoryFile: filepath.Join(notDir, "history")}, nil)
	assert.Error(t, err)
}

// A line ending in a backslash continues onto a new line inside the composer.
func TestTerminalContinuationLine(t *testing.T) {
	f := newFakeTerminal(t)
	f.keys(t, "first \\\r", "second\r")
	line, err := within(t, func() (string, error) { return f.in.ReadInput(context.Background(), "> ") })
	require.NoError(t, err)
	assert.Equal(t, "first \nsecond", line)
}

// Paths complete after /cd from the new workspace, and listing a missing
// directory offers nothing.
func TestCompleterAfterCd(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(b, "main.go"), nil, 0o600))
	for i := range 205 {
		require.NoError(t, os.WriteFile(filepath.Join(b, fmt.Sprintf("f%03d", i)), nil, 0o600))
	}
	c := NewCompleter(a)
	c.SetWorkspace(b)
	got, _ := c.Do([]rune("@ma"), 3)
	assert.Equal(t, [][]rune{[]rune("in.go")}, got)
	assert.Len(t, c.paths("f"), 200, "the list is capped")
	assert.Nil(t, c.paths("nowhere/x"))
}

// WatchKeys on a stdin that isn't a terminal watches nothing, and stops.
func TestWatchKeysWithoutATerminal(t *testing.T) {
	f := newFakeTerminal(t)
	stop := f.in.WatchKeys(func(string) { t.Error("a key without a terminal") })
	f.in.mu.Lock()
	watching := f.in.keys != nil
	f.in.mu.Unlock()
	assert.True(t, watching)
	stop()
	assert.Nil(t, f.in.keys)
}
