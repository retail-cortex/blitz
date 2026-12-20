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
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestComposerBracketedPasteAndChips(t *testing.T) {
	ctx := context.Background()

	t.Run("multi-line Go code collapses to chip and expands on submit", func(t *testing.T) {
		f := newFakeTerminal(t)
		goCode := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}"
		f.keys(t, "explain ", "\x1b[200~"+goCode+"\x1b[201~", " please\r")
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "explain "+goCode+" please", got)
		assert.Contains(t, f.output(), "[Pasted text #1 +7 lines]")
	})

	t.Run("multi-line Python code never submits early and supports atomic backspace", func(t *testing.T) {
		f := newFakeTerminal(t)
		pyCode := "def fib(n):\n    if n <= 1:\n        return n\n    return fib(n-1) + fib(n-2)\n"
		// Paste Python, backspace deletes whole chip atomically, then paste second chip.
		f.keys(t, "code: ", "\x1b[200~"+pyCode+"\x1b[201~", "\x7f", "\x1b[200~a\nb\x1b[201~", "\r")
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "code: a\nb", got)
		assert.Contains(t, f.output(), "[Pasted text #2 +2 lines]")
	})

	t.Run("short single-line paste inserts inline", func(t *testing.T) {
		f := newFakeTerminal(t)
		f.keys(t, "hello ", "\x1b[200~world\x1b[201~", "\r")
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "hello world", got)
		assert.NotContains(t, f.output(), "Pasted text")
	})

	t.Run("Ctrl+G expands paste chips before opening editor", func(t *testing.T) {
		f := newFakeTerminal(t)
		var editorInput string
		f.in.edit = func(text string) (string, error) {
			editorInput = text
			return text + "\nreviewed", nil
		}
		f.keys(t, "check ", "\x1b[200~line1\nline2\x1b[201~", "\x07")
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "check line1\nline2", editorInput)
		assert.Equal(t, "check line1\nline2\nreviewed", got)
	})
}

func TestComposerMultilineNewlinesAndHistoryNavigation(t *testing.T) {
	ctx := context.Background()
	histPath := filepath.Join(t.TempDir(), "history")
	f := newFakeTerminalWith(t, TerminalOptions{HistoryFile: histPath})

	// Test Shift+Enter (CSI-u and modifyOtherKeys), Option+Enter, and Ctrl+J.
	f.keys(t, "l1", "\x1b[13;2u", "l2", "\x1b[27;2;13~", "l3", "\x1b\r", "l4", "\n", "l5\r")
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "l1\nl2\nl3\nl4\nl5", got)

	// Second entry saved to history.
	f.keys(t, "second entry\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "second entry", got)

	// Up inside a 2-line buffer moves to row 0 first, then another Up enters history,
	// and Down walks back to the saved draft!
	f.keys(t,
		"top", "\n", "bot",
		"\x1b[A", "!", // moves to row 0 ("top!"), NOT history yet
		"\x1b[A", // now at top row -> history "second entry"
		"\x1b[A", // older history -> "l1\nl2\nl3\nl4\nl5"
		"\x1b[B", // moves down inside multi-line history entry (l1 -> l2)
		"\x1b[B", // l2 -> l3
		"\x1b[B", // l3 -> l4
		"\x1b[B", // l4 -> l5
		"\x1b[B", // bottom row -> newer history "second entry"
		"\x1b[B", // restores draft "top!\nbot"
		"\r",
	)
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "top!\nbot", got)

	// Legacy """ fenced block still works (driven sequentially per prompt).
	go func() {
		for _, chunk := range []string{`"""` + "\r", "alpha\r", "beta\r", `"""` + "\r"} {
			<-f.started
			_, _ = f.w.Write([]byte(chunk))
		}
	}()
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "alpha\nbeta", got)

	// EOF inside """ block returns io.EOF.
	go func() {
		<-f.started
		_, _ = f.w.Write([]byte(`"""` + "\r"))
		<-f.started
		_, _ = f.w.Write([]byte("\x04"))
	}()
	_, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.ErrorIs(t, err, io.EOF)
}

func TestComposerReverseHistorySearch(t *testing.T) {
	ctx := context.Background()
	f := newFakeTerminal(t)
	require.NoError(t, f.in.history.Add("git status"))
	require.NoError(t, f.in.history.Add("go test ./..."))
	require.NoError(t, f.in.history.Add("git diff main"))

	// Ctrl+R searches, another Ctrl+R cycles to older match, Enter submits.
	f.keys(t, "\x12", "git", "\x12", "\r")
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "git status", got)

	// Ctrl+R, type, Backspace, Right accepts match into buffer for editing.
	f.keys(t, "\x12", "gix", "\x7f", "t", "\x1b[C", " --short\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "git status --short", got)

	// Ctrl+R then Esc cancels search and restores draft.
	f.keys(t, "my draft", "\x12", "test", "\x1b", "!\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "my draft!", got)

	// Ctrl+R with no match then Enter cancels cleanly and restores draft.
	f.keys(t, "keep", "\x12", "nomatch", "\r", "2\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "keep2", got)

	// Ctrl+R then Ctrl+C interrupts.
	f.keys(t, "\x12", "git", "\x03")
	_, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.ErrorIs(t, err, context.Canceled)
}

func TestComposerCompletionMenu(t *testing.T) {
	ctx := context.Background()
	c, _ := treeCompleter(t)
	f := newFakeTerminalWith(t, TerminalOptions{Completer: c})

	// "/s" has multiple matches with no common prefix: Tab opens menu,
	// Down moves selection, Tab cycles, Enter accepts candidate into buffer.
	f.keys(t, "/per", "\t", "\x1b[B", "\r", "\r")
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "/personality", strings.TrimSpace(got))

	// Opening menu then pressing Esc closes menu without clearing buffer.
	f.keys(t, "/per", "\t", "\x1b", "missions\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "/permissions", got)

	// Single completion inserts directly without opening menu.
	f.keys(t, "/permi", "\t", "\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "/permissions", strings.TrimSpace(got))
}

func TestComposerEmacsKeysAndEOF(t *testing.T) {
	ctx := context.Background()
	f := newFakeTerminal(t)

	// Exercise Ctrl+A, Ctrl+E, Ctrl+K, Ctrl+U, Ctrl+W, Alt+B/F, Delete, Undo, Ctrl+L.
	f.keys(t,
		"one two three",
		"\x17",    // Ctrl+W deletes "three" -> "one two "
		"\x01",    // Ctrl+A start -> cursor 0
		"\x1b[3~", // Delete -> "ne two "
		"\x1f",    // Ctrl+_ undo -> "one two "
		"\x1bf",   // Alt+F word right -> after "one"
		"\x0b",    // Ctrl+K kill to end -> "one"
		"\x05",    // Ctrl+E end
		" more",   // "one more"
		"\x0c",    // Ctrl+L clear screen
		"\x1bb",   // Alt+B word left -> before "more"
		"\x15",    // Ctrl+U kill to start -> "more"
		"\x05",    // Ctrl+E end
		"!",       // "more!"
		"\r",
	)
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "more!", got)
	assert.Contains(t, f.output(), "\x1b[H\x1b[2J")

	// Ctrl+D on non-empty deletes char; Ctrl+D on empty returns io.EOF.
	f.keys(t, "ab", "\x02", "\x04", "\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "a", got)

	f.keys(t, "\x04")
	_, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.ErrorIs(t, err, io.EOF)
}

func TestComposerVimModeMultilineAndNoRewind(t *testing.T) {
	ctx := context.Background()
	f := newFakeTerminalWith(t, TerminalOptions{Vim: true})

	// Double-Esc in vim mode enters normal mode instead of triggering ErrRewindKey.
	f.keys(t, "\x1b", "\x1b", "i", "first", "\x1b[13;2u", "second", "\x1b", "k", "$", "a", "!\r")
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "first!\nsecond", got)
	assert.Contains(t, f.output(), "NORMAL")
}

func TestComposerTerminalSequencesAndModifyOtherKeys(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want bool
	}{
		{"Ghostty", map[string]string{"TERM_PROGRAM": "Ghostty"}, true},
		{"iTerm.app", map[string]string{"TERM_PROGRAM": "iTerm.app"}, true},
		{"WezTerm", map[string]string{"TERM_PROGRAM": "WezTerm"}, true},
		{"kitty", map[string]string{"TERM_PROGRAM": "kitty"}, true},
		{"Alacritty", map[string]string{"TERM_PROGRAM": "Alacritty"}, true},
		{"vscode", map[string]string{"TERM_PROGRAM": "vscode"}, true},
		{"xterm-256color", map[string]string{"TERM": "xterm-256color"}, true},
		{"dumb overrides TERM_PROGRAM", map[string]string{"TERM": "dumb", "TERM_PROGRAM": "Ghostty"}, false},
		{"unknown terminal", map[string]string{"TERM": "vt100"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			assert.Equal(t, tc.want, supportsModifyOtherKeys(getenv))
		})
	}

	// Verify bracketed paste + modifyOtherKeys enable and disable sequences are paired.
	w := newKeyPipe()
	var out syncBuffer
	started := make(chan struct{}, 1)
	in, err := newTerminalInput(TerminalOptions{}, &terminalIO{
		stdin:    w,
		stdout:   &out,
		stderr:   &out,
		isTTY:    func() bool { return true },
		enterRaw: func() error { return nil },
		leaveRaw: func() error { return nil },
		getSize:  func() (int, int) { return 80, 24 },
		getenv: func(k string) string {
			if k == "TERM_PROGRAM" {
				return "Ghostty"
			}
			return ""
		},
		onStart: func() { started <- struct{}{} },
	})
	require.NoError(t, err)
	defer func() { w.Close(); in.Close() }()
	go func() {
		<-started
		_, _ = w.Write([]byte("ok\r"))
	}()
	line, err := within(t, func() (string, error) { return in.ReadInput(context.Background(), "> ") })
	require.NoError(t, err)
	assert.Equal(t, "ok", line)

	out.mu.Lock()
	rendered := out.b.String()
	out.mu.Unlock()
	assert.Contains(t, rendered, seqEnableBracketedPaste)
	assert.Contains(t, rendered, seqDisableBracketedPaste)
	assert.Contains(t, rendered, seqEnableModifyOtherKeys)
	assert.Contains(t, rendered, seqDisableModifyOtherKey)
}

func TestComposerAskSecretMaskedAndNotInHistory(t *testing.T) {
	ctx := context.Background()
	f := newFakeTerminal(t)

	// Typing a secret with backspace + paste: never echoed and never added to history.
	f.keys(t, "s3crx", "\x7f", "\x1b[200~et!\x1b[201~", "\r")
	got, err := within(t, func() (string, error) { return f.in.AskSecret(ctx, "Token: ") })
	require.NoError(t, err)
	assert.Equal(t, "s3cret!", got)
	assert.Contains(t, f.output(), "Token: ")
	assert.NotContains(t, f.output(), "s3cret!")
	assert.Equal(t, 0, f.in.history.Len())

	// Ctrl+U clears the secret buffer before typing the real value.
	f.keys(t, "wrong", "\x15", "right\r")
	got, err = within(t, func() (string, error) { return f.in.AskSecret(ctx, "Token: ") })
	require.NoError(t, err)
	assert.Equal(t, "right", got)

	// Ctrl+C cancels and invokes interrupt handler.
	interrupted := false
	f.in.SetInterruptHandler(func() { interrupted = true })
	f.keys(t, "abc", "\x03")
	_, err = within(t, func() (string, error) { return f.in.AskSecret(ctx, "Token: ") })
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, interrupted)

	// Context cancellation aborts an idle AskSecret cleanly.
	f.in.SetInterruptHandler(func() { t.Error("ctx cancel should not invoke interrupt handler") })
	cctx, cancel := context.WithCancel(ctx)
	time.AfterFunc(80*time.Millisecond, cancel)
	_, err = within(t, func() (string, error) { return f.in.AskSecret(cctx, "Token: ") })
	require.ErrorIs(t, err, context.Canceled)
}

func TestComposerResizeSignalDoesNotLeak(t *testing.T) {
	resizeCh := make(chan os.Signal, 2)
	var out syncBuffer
	w := newKeyPipe()
	defer w.Close()

	width := 80
	sess := newComposerSession(composerConfig{
		in:      w,
		out:     &out,
		ready:   w.ready,
		isTTY:   func() bool { return false },
		getSize: func() (int, int) { return width, 24 },
		prompt:  "> ",
		kind:    readEntry,
	})
	sess.redraw()
	width = 40
	resizeCh <- os.Interrupt
	sess.drainResize(resizeCh)
	close(resizeCh)
	sess.drainResize(resizeCh)

	out.mu.Lock()
	rendered := out.b.String()
	out.mu.Unlock()
	assert.Contains(t, rendered, strings.Repeat("─", 40))
}

func TestComposerEdgeBranchesAndTerminalLifecycle(t *testing.T) {
	ctx := context.Background()

	t.Run("NewTerminalInput and default terminalIO work on non-TTY stdin", func(t *testing.T) {
		ti, err := NewTerminalInput(TerminalOptions{})
		require.NoError(t, err)
		assert.NoError(t, ti.Close())
		_ = ti.io.isTTY()
		_, _ = ti.io.getSize()

		ti2, err := newTerminalInput(TerminalOptions{}, nil)
		require.NoError(t, err)
		_ = ti2.io.isTTY()
		_, _ = ti2.io.getSize()
		assert.NoError(t, ti2.Close())

		// Nil getenv helpers fall back to os.Getenv cleanly.
		t.Setenv("TERM", "dumb")
		assert.True(t, isDumbTerm(nil))
		assert.False(t, supportsModifyOtherKeys(nil))
	})

	t.Run("menu cycling scrolling and dismiss-on-type", func(t *testing.T) {
		c := NewCompleter(t.TempDir())
		f := newFakeTerminalWith(t, TerminalOptions{Completer: c})

		// "/" lists many commands (>8): Tab opens menu, Tab cycles, Down scrolls past 8, Up scrolls back,
		// typing a character closes menu and inserts the character.
		keys := []string{"/", "\t", "\t"}
		for range 10 {
			keys = append(keys, "\x1b[B")
		}
		for range 10 {
			keys = append(keys, "\x1b[A")
		}
		keys = append(keys, "x\r")
		f.keys(t, keys...)
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "/x", got)
	})

	t.Run("search cancel via Ctrl+G and Right on no-match", func(t *testing.T) {
		f := newFakeTerminal(t)
		require.NoError(t, f.in.history.Add("echo hello"))

		f.keys(t, "orig", "\x12", "hello", "\x07", "1\r")
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "orig1", got)

		f.keys(t, "orig", "\x12", "zzz", "\x1b[C", "2\r")
		got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "orig2", got)
	})

	t.Run("editing keys ctrl-p/n/f alt-backspace home end vim backslash", func(t *testing.T) {
		f := newFakeTerminal(t)
		f.keys(t,
			"hello world",
			"\x1b\x7f", // Alt+Backspace -> "hello "
			"\x1b[H",   // Home -> cursor 0
			"\x1b[C",   // Right -> cursor 1
			"\x06",     // Ctrl+F -> cursor 2
			"\x1b[F",   // End -> cursor 6
			"\x10",     // Ctrl+P (no history)
			"\x0e",     // Ctrl+N (no history)
			"go\r",
		)
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "hello go", got)

		// Ctrl+C at prompt triggers interrupt handler and returns context.Canceled.
		interrupted := false
		f.in.SetInterruptHandler(func() { interrupted = true })
		f.keys(t, "abc", "\x03")
		_, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.ErrorIs(t, err, context.Canceled)
		assert.True(t, interrupted)

		// readAsk: newline submits, Tab/Up/Down/Ctrl+G/Ctrl+R are ignored safely.
		f.keys(t, "\t", "\x1b[A", "\x1b[B", "\x07", "\x12", "yes\n")
		ans, err := within(t, func() (string, error) { return f.in.Ask(ctx, "Ok? ") })
		require.NoError(t, err)
		assert.Equal(t, "yes", ans)

		// Vim insert mode supports backslash continuation too.
		fv := newFakeTerminalWith(t, TerminalOptions{Vim: true})
		fv.keys(t, "a\\", "\r", "b\r")
		got, err = within(t, func() (string, error) { return fv.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "a\nb", got)
	})

	t.Run("non-pollable reader, EOF, I/O errors, busy turn, and keyWatcher pause", func(t *testing.T) {
		// Non-pollable strings.Reader (ready == nil) works cleanly through composer.
		var out syncBuffer
		ti, err := newTerminalInput(TerminalOptions{}, &terminalIO{
			stdin:  strings.NewReader("piped\r"),
			stdout: &out,
			isTTY:  func() bool { return false },
		})
		require.NoError(t, err)
		got, err := ti.ReadInput(ctx, "> ")
		require.NoError(t, err)
		assert.Equal(t, "piped", got)

		// EOF from closed stream returns io.EOF.
		_, err = ti.ReadInput(ctx, "> ")
		require.ErrorIs(t, err, io.EOF)

		// Already-cancelled context exits before reading.
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err = ti.ReadInput(cctx, "> ")
		require.ErrorIs(t, err, context.Canceled)

		// Busy turn respects ctx.Done in both ReadInput and AskSecret.
		ti.turn <- struct{}{}
		_, err = ti.readLine(cctx, "> ", readEntry, "")
		require.ErrorIs(t, err, context.Canceled)
		_, err = ti.AskSecret(cctx, "Secret: ")
		require.ErrorIs(t, err, context.Canceled)
		<-ti.turn

		// Reader error propagates cleanly in ReadInput and AskSecret.
		tiErr, err := newTerminalInput(TerminalOptions{}, &terminalIO{
			stdin:  &chunkedReader{err: errBoom},
			stdout: &out,
			isTTY:  func() bool { return false },
		})
		require.NoError(t, err)
		_, err = tiErr.ReadInput(ctx, "> ")
		require.ErrorIs(t, err, errBoom)
		_, err = tiErr.AskSecret(ctx, "Secret: ")
		require.ErrorIs(t, err, errBoom)

		// Ready error propagates cleanly in ReadInput and AskSecret.
		tiReadyErr, err := newTerminalInput(TerminalOptions{}, &terminalIO{
			stdin:  strings.NewReader("x"),
			stdout: &out,
			isTTY:  func() bool { return false },
			ready:  func(time.Duration) (bool, error) { return false, errBoom },
		})
		require.NoError(t, err)
		_, err = tiReadyErr.ReadInput(ctx, "> ")
		require.ErrorIs(t, err, errBoom)
		_, err = tiReadyErr.AskSecret(ctx, "Secret: ")
		require.ErrorIs(t, err, errBoom)

		// AskSecret edge cases: Esc interrupts, Ctrl+D EOF, stream EOF empty & partial.
		f := newFakeTerminal(t)
		f.keys(t, "\x1b")
		_, err = within(t, func() (string, error) { return f.in.AskSecret(ctx, "S: ") })
		require.ErrorIs(t, err, context.Canceled)

		f.keys(t, "\x04")
		_, err = within(t, func() (string, error) { return f.in.AskSecret(ctx, "S: ") })
		require.ErrorIs(t, err, io.EOF)

		tiPart, err := newTerminalInput(TerminalOptions{}, &terminalIO{
			stdin:  strings.NewReader("partial"),
			stdout: &out,
			isTTY:  func() bool { return false },
		})
		require.NoError(t, err)
		sec, err := tiPart.AskSecret(ctx, "S: ")
		require.NoError(t, err)
		assert.Equal(t, "partial", sec)
		_, err = tiPart.AskSecret(ctx, "S: ")
		require.ErrorIs(t, err, io.EOF)

		// Active keyWatcher is paused during ReadInput and AskSecret.
		watched := newChanKeys()
		kw := startKeyWatcher(watched, func(string) {}, nil)
		defer kw.close()
		f.in.mu.Lock()
		f.in.keys = kw
		f.in.mu.Unlock()
		f.keys(t, "ok\r")
		got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "ok", got)
		f.keys(t, "sec\r")
		got, err = within(t, func() (string, error) { return f.in.AskSecret(ctx, "S: ") })
		require.NoError(t, err)
		assert.Equal(t, "sec", got)
		f.in.mu.Lock()
		f.in.keys = nil
		f.in.mu.Unlock()
	})
}

func TestComposerSoftWrappedSingleLineHistoryNavigation(t *testing.T) {
	ctx := context.Background()
	f := newFakeTerminal(t) // 80 cols -> wrapWidth 77 for "> " prompt

	longCmd := "/si run --target coder --coding-model gemini-2.5-pro --expand-model gemini-2.5-flash --judge-model gemini-2.5-pro --max-cost 2.50 --strict-eval"
	require.GreaterOrEqual(t, len(longCmd), 140)

	f.in.RecordHistory("older prompt")
	f.in.RecordHistory(longCmd)
	f.in.RecordHistory("/status")

	// Consecutive Up presses must not get trapped on soft-wrapped rows of longCmd;
	// consecutive Down presses walk forward and restore the unsent draft.
	f.keys(t,
		"unsent draft",
		"\x1b[A", // "/status"
		"\x1b[A", // longCmd (143 chars, wraps onto 2 visual rows)
		"\x1b[A", // "older prompt" (not trapped in longCmd)
		"\x1b[B", // longCmd
		"\x1b[B", // "/status"
		"\x1b[B", // restores "unsent draft"
		"\r",
	)
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "unsent draft", got)

	// Confirm stopping on the older prompt submits it directly.
	f.keys(t,
		"\x1b[A", // "unsent draft"
		"\x1b[A", // "/status"
		"\x1b[A", // longCmd
		"\x1b[A", // "older prompt"
		"\r",
	)
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "older prompt", got)

	// Editing a recalled wrapped command clears historyNav so Up moves visually
	// to row 0 first before stepping to older history.
	f.keys(t,
		"\x1b[A", // "older prompt"
		"\x1b[A", // "unsent draft"
		"\x1b[A", // "/status"
		"\x1b[A", // longCmd
		"!",      // edit at end of visual row 1 -> clears historyNav
		"\x1b[A", // visual move up to visual row 0 (NOT history yet)
		"#",      // inserted inside visual row 0 of longCmd
		"\r",
	)
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Contains(t, got, "#")
	assert.True(t, strings.HasSuffix(got, "!"))
	assert.True(t, strings.HasPrefix(got, "/si run "))
}

func TestComposerSessionScopedHistoryAndGlobalCtrlR(t *testing.T) {
	ctx := context.Background()
	histPath := filepath.Join(t.TempDir(), "history")
	f := newFakeTerminalWith(t, TerminalOptions{HistoryFile: histPath})

	// Seed global history with a prior session's command.
	require.NoError(t, f.in.history.Add("global legacy command"))

	// Sync session A with transcript prompt, then enter /slash and !shell commands.
	f.in.SetSessionHistory("sess-a", []string{"prompt A1"})
	f.keys(t, "/si status\r")
	got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "/si status", got)

	f.keys(t, "!git status\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "!git status", got)

	// Switch to empty session B: Up does not recall session A or global entries,
	// while Ctrl+R searches global HistoryFile across sessions.
	f.in.SetSessionHistory("sess-b", nil)
	f.keys(t, "\x1b[A", "fresh B\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "fresh B", got)

	f.keys(t, "\x12", "legacy", "\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "global legacy command", got)

	// Switch back to session A with transcript messages only: local /slash & !shell survive.
	f.in.SetSessionHistory("sess-a", []string{"prompt A1"})
	f.keys(t, "\x1b[A", "\x1b[A", "\x1b[A", "\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "prompt A1", got)

	f.keys(t, "\x1b[A", "\x1b[A", "\r") // "prompt A1" -> "!git status"
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "!git status", got)

	// Clearing session history falls back to the global store.
	f.in.SetSessionHistory("", nil)
	f.keys(t, "\x1b[A", "\r")
	got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
	require.NoError(t, err)
	assert.Equal(t, "!git status", got)
}

func TestComposerAskSteerAndVimHistoryNavigation(t *testing.T) {
	ctx := context.Background()

	t.Run("AskSteer records submitted steer messages and skips cancelled ones", func(t *testing.T) {
		f := newFakeTerminal(t)
		f.in.SetSessionHistory("sess-steer", nil)

		// Cancelled steer (Esc) is not added to history.
		f.keys(t, " dropped", "\x1b")
		got, err := within(t, func() (string, error) { return f.in.AskSteer(ctx, "steer> ", "cancel") })
		require.NoError(t, err)
		assert.Equal(t, "", got)
		assert.Empty(t, f.in.navHistory().Entries())

		// Submitted steer is recorded and recallable via Up arrow.
		f.keys(t, "tabs\r")
		got, err = within(t, func() (string, error) { return f.in.AskSteer(ctx, "steer> ", "use ") })
		require.NoError(t, err)
		assert.Equal(t, "use tabs", got)

		f.keys(t, "\x1b[A", "\r")
		got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "use tabs", got)
	})

	t.Run("Vim insert and normal mode Up/Down history navigation with wrapped command", func(t *testing.T) {
		f := newFakeTerminalWith(t, TerminalOptions{Vim: true})
		longCmd := "/si run --target coder --coding-model gemini-2.5-pro --expand-model gemini-2.5-flash --judge-model gemini-2.5-pro --max-cost 3.00 --verbose"
		f.in.SetSessionHistory("sess-vim", []string{"oldest vim prompt"})
		f.in.RecordHistory(longCmd)
		f.in.RecordHistory("/help")

		// Vim insert mode: Up/Up/Up traverses through wrapped longCmd to oldest, Down returns to longCmd.
		f.keys(t, "\x1b[A", "\x1b[A", "\x1b[A", "\x1b[B", "\r")
		got, err := within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, longCmd, got)

		// Vim normal mode: Esc enters normal mode, Up/Up/Up traverses wrapped entry, 'a' appends cleanly.
		f.keys(t, "\x1b", "\x1b[A", "\x1b[A", "\x1b[A", "\x1b[A", "a", "!\r")
		got, err = within(t, func() (string, error) { return f.in.ReadInput(ctx, "> ") })
		require.NoError(t, err)
		assert.Equal(t, "oldest vim prompt!", got)
	})
}
