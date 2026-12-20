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
	"sync"
	"time"

	"golang.org/x/term"
)

// AutoCompleter supplies suffix candidates for the token before pos.
type AutoCompleter interface {
	Do(line []rune, pos int) (newLine [][]rune, length int)
}

// suggester is what the completer offers beyond Tab's candidates.
type suggester interface {
	Suggest(before string) (ghost, hint string)
	Fuzzy(before string) (string, bool)
}

// terminalIO holds the low-level I/O hooks for TerminalInput so tests can
// inject pipes and fake terminal geometry without spawning real TTYs.
type terminalIO struct {
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	isTTY    func() bool
	enterRaw func() error
	leaveRaw func() error
	getSize  func() (width, height int)
	ready    func(time.Duration) (bool, error)
	getenv   func(string) string
	onStart  func()
}

// TerminalInput is an Input backed by the inline multi-line composer:
// arrow-key editing, bracketed paste with atomic paste chips, persistent
// multi-line history, reverse search (Ctrl+R), tab completion, and vim mode.
// Every terminal read goes through it so prompts never compete for stdin.
type TerminalInput struct {
	turn    chan struct{}
	io      terminalIO
	history *historyStore

	edit     func(text string) (string, error) // $EDITOR (Ctrl+G); replaced in tests
	pickTerm func() keyTerm                    // raw keys for pickers; replaced in tests

	mu            sync.Mutex
	onInterrupt   func()
	keys          *keyWatcher // set while a turn is running (steering)
	promptKeys    PromptKeys
	nextInput     string // the next entry's starting text
	bindings      KeyBindings
	vim           bool // vi editing: Esc is the editor's
	completer     AutoCompleter
	suggest       suggester
	activeSession string
	sessions      map[string]*historyStore
}

// SetSessionHistory activates session-scoped Up/Down prompt history for
// sessionID, seeding it with prompts from the session transcript while
// preserving locally recorded entries (such as /slash and !shell commands).
// Passing an empty sessionID clears the active session and falls back to the
// global history store.
func (t *TerminalInput) SetSessionHistory(sessionID string, prompts []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if sessionID == "" {
		t.activeSession = ""
		return
	}
	if t.sessions == nil {
		t.sessions = make(map[string]*historyStore)
	}
	store, ok := t.sessions[sessionID]
	if !ok {
		limit := defaultHistoryLimit
		if t.history != nil && t.history.limit > 0 {
			limit = t.history.limit
		}
		store = &historyStore{limit: limit}
		t.sessions[sessionID] = store
	}
	store.Merge(prompts)
	t.activeSession = sessionID
}

// RecordHistory appends entry to the global persistent history file and to
// the active session's history when a session is synced.
func (t *TerminalInput) RecordHistory(entry string) {
	if strings.TrimSpace(normalizeNewlines(entry)) == "" {
		return
	}
	t.mu.Lock()
	var sessHist *historyStore
	if t.activeSession != "" && t.sessions != nil {
		sessHist = t.sessions[t.activeSession]
	}
	t.mu.Unlock()

	if t.history != nil {
		_ = t.history.Add(entry)
	}
	if sessHist != nil {
		_ = sessHist.Add(entry)
	}
}

// navHistory returns the history store used for Up/Down arrow navigation:
// the active session's store when a session is synced, else the global store.
func (t *TerminalInput) navHistory() *historyStore {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.activeSession != "" && t.sessions != nil {
		if store := t.sessions[t.activeSession]; store != nil {
			return store
		}
	}
	return t.history
}

// WatchKeys lets the user steer the running turn: typing (or Ctrl+T) calls
// onKey with the typed text, from a watcher goroutine. Prompts during the
// turn pause the watcher automatically. Call stop when the turn ends; it
// waits for an open steer prompt to be finished.
func (t *TerminalInput) WatchKeys(onKey func(prefill string)) (stop func()) {
	w := startKeyWatcher(newTTYKeys(int(os.Stdin.Fd())), onKey, t.interrupt)
	t.mu.Lock()
	t.keys = w
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		t.keys = nil
		t.mu.Unlock()
		w.close()
	}
}

// AskSteer reads a steer message pre-filled with what the user already
// typed. It is called from the key watcher, which has handed over the
// terminal, so it doesn't pause the watcher itself.
func (t *TerminalInput) AskSteer(ctx context.Context, prompt, prefill string) (string, error) {
	entry, err := t.readLine(ctx, prompt, readSteer, prefill)
	if err != nil {
		return "", err
	}
	if trimmed := strings.TrimSpace(entry); trimmed != "" {
		t.RecordHistory(trimmed)
	}
	return entry, nil
}

// interrupt does what Ctrl+C does during a turn (Esc while the agent works).
func (t *TerminalInput) interrupt() {
	t.mu.Lock()
	f := t.onInterrupt
	t.mu.Unlock()
	if f != nil {
		f()
	}
}

// SetInterruptHandler sets what Ctrl+C does while a prompt is shown during a
// turn (e.g. an approval). The terminal is in raw mode then, so Ctrl+C is a
// keypress rather than SIGINT; the REPL uses this to cancel the turn.
func (t *TerminalInput) SetInterruptHandler(f func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.onInterrupt = f
}

// TerminalOptions configure a TerminalInput.
type TerminalOptions struct {
	HistoryFile string
	HistorySize int
	Completer   AutoCompleter
	// Vim edits the line vi-style (ui.editor = "vim"): Esc for normal
	// mode, so Esc Esc does nothing.
	Vim bool
	// Keys are the REPL's keys (nil: the defaults).
	Keys *KeyBindings
}

// NewTerminalInput creates the interactive terminal composer on stdin/stdout.
func NewTerminalInput(o TerminalOptions) (*TerminalInput, error) {
	stdinFd := int(os.Stdin.Fd())
	stdoutFd := int(os.Stdout.Fd())
	rawTerm := newComposerKeys(stdinFd)
	return newTerminalInput(o, &terminalIO{
		stdin:    os.Stdin,
		stdout:   os.Stdout,
		stderr:   os.Stderr,
		isTTY:    func() bool { return term.IsTerminal(stdinFd) },
		enterRaw: rawTerm.enter,
		leaveRaw: rawTerm.leave,
		getSize: func() (int, int) {
			w, h, err := term.GetSize(stdoutFd)
			if err != nil {
				return 0, 0
			}
			return w, h
		},
		ready:  readyFunc(os.Stdin),
		getenv: os.Getenv,
	})
}

// newTerminalInput creates a TerminalInput with explicit I/O settings
// (tests supply a pipe and a fake terminal).
func newTerminalInput(o TerminalOptions, base *terminalIO) (*TerminalInput, error) {
	hist, err := newHistoryStore(o.HistoryFile, o.HistorySize)
	if err != nil {
		return nil, err
	}
	var ioCfg terminalIO
	if base != nil {
		ioCfg = *base
	}
	if ioCfg.stdin == nil {
		ioCfg.stdin = os.Stdin
	}
	if ioCfg.stdout == nil {
		ioCfg.stdout = os.Stdout
	}
	if ioCfg.stderr == nil {
		ioCfg.stderr = os.Stderr
	}
	if ioCfg.ready == nil {
		ioCfg.ready = readyFunc(ioCfg.stdin)
	}
	if ioCfg.getenv == nil {
		ioCfg.getenv = os.Getenv
	}
	if ioCfg.isTTY == nil {
		ioCfg.isTTY = func() bool {
			f, ok := ioCfg.stdin.(*os.File)
			return ok && term.IsTerminal(int(f.Fd()))
		}
	}
	if ioCfg.getSize == nil {
		ioCfg.getSize = func() (int, int) {
			if w, h, err := term.GetSize(int(os.Stdout.Fd())); err == nil {
				return w, h
			}
			return 0, 0
		}
	}

	t := &TerminalInput{
		turn:      make(chan struct{}, 1),
		io:        ioCfg,
		history:   hist,
		bindings:  DefaultKeyBindings(),
		vim:       o.Vim,
		completer: o.Completer,
	}
	if o.Keys != nil {
		t.bindings = *o.Keys
	}
	if sg, ok := o.Completer.(suggester); ok {
		t.suggest = sg
	}
	t.edit = func(text string) (string, error) { return editText(text, os.Stdin, os.Stdout, os.Stderr) }
	t.pickTerm = func() keyTerm { return newPickerKeys(int(os.Stdin.Fd())) }
	return t, nil
}

// readyFunc returns how to wait for input on in without reading it, or nil
// when in can't be polled.
func readyFunc(in io.Reader) func(time.Duration) (bool, error) {
	if p, ok := in.(interface {
		ready(time.Duration) (bool, error)
	}); ok {
		return p.ready
	}
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return nil
	}
	k := newTTYKeys(int(f.Fd()))
	if _, err := k.ready(0); err != nil {
		return nil
	}
	return k.ready
}

// Close releases resources held by TerminalInput.
func (t *TerminalInput) Close() error { return nil }

// Ask prints text (which may span lines) and reads one answer without
// recording it in history.
func (t *TerminalInput) Ask(ctx context.Context, text string) (string, error) {
	return t.read(ctx, text, readAsk)
}

// read pauses the key watcher (if a turn is running) so the prompt gets the
// keyboard, then reads a line.
func (t *TerminalInput) read(ctx context.Context, text string, kind readKind) (string, error) {
	t.mu.Lock()
	keys := t.keys
	t.mu.Unlock()
	if keys != nil {
		resume, err := keys.pause(ctx)
		if err != nil {
			return "", err
		}
		defer resume()
	}
	return t.readLine(ctx, text, kind, "")
}

// AskSecret prints text and reads one answer typed hidden, kept out of
// history: a secret's value (spec_060_blitz_tools DRV-05).
func (t *TerminalInput) AskSecret(ctx context.Context, text string) (string, error) {
	t.mu.Lock()
	keys := t.keys
	t.mu.Unlock()
	if keys != nil {
		resume, err := keys.pause(ctx)
		if err != nil {
			return "", err
		}
		defer resume()
	}
	select {
	case t.turn <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-t.turn }()

	if text != "" {
		_, _ = io.WriteString(t.io.stdout, text)
	}
	if f, ok := t.io.stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		b, err := term.ReadPassword(int(f.Fd()))
		_, _ = io.WriteString(t.io.stdout, "\n")
		return string(b), err
	}
	return t.readSecretMasked(ctx)
}

func (t *TerminalInput) readSecretMasked(ctx context.Context) (string, error) {
	if t.io.isTTY != nil && t.io.isTTY() && t.io.enterRaw != nil {
		if err := t.io.enterRaw(); err == nil && t.io.leaveRaw != nil {
			defer t.io.leaveRaw()
		}
	}
	dec := newKeyDecoder(t.io.stdin, t.io.ready)
	if t.io.onStart != nil {
		t.io.onStart()
	}
	var secret []rune
	for {
		if err := ctx.Err(); err != nil {
			_, _ = io.WriteString(t.io.stdout, "\n")
			return "", err
		}
		if t.io.ready != nil {
			for !dec.hasBuffered() {
				if err := ctx.Err(); err != nil {
					_, _ = io.WriteString(t.io.stdout, "\n")
					return "", err
				}
				ok, err := t.io.ready(pollInterval)
				if err != nil {
					_, _ = io.WriteString(t.io.stdout, "\n")
					return "", err
				}
				if ok {
					break
				}
			}
		}
		ev, err := dec.Next()
		if err != nil {
			_, _ = io.WriteString(t.io.stdout, "\n")
			return "", err
		}
		switch ev.kind {
		case keyEOF:
			_, _ = io.WriteString(t.io.stdout, "\n")
			if len(secret) == 0 {
				return "", io.EOF
			}
			return string(secret), nil
		case keyEnter, keyNewline:
			_, _ = io.WriteString(t.io.stdout, "\n")
			return string(secret), nil
		case keyBackspace:
			if len(secret) > 0 {
				secret = secret[:len(secret)-1]
			}
		case keyRune:
			secret = append(secret, ev.r)
		case keyPaste:
			for _, r := range strings.ReplaceAll(ev.text, "\n", "") {
				secret = append(secret, r)
			}
		case keyEsc:
			_, _ = io.WriteString(t.io.stdout, "\n")
			t.interrupt()
			return "", context.Canceled
		case keyCtrl:
			switch ev.r {
			case 'c':
				_, _ = io.WriteString(t.io.stdout, "\n")
				t.interrupt()
				return "", context.Canceled
			case 'd':
				if len(secret) == 0 {
					_, _ = io.WriteString(t.io.stdout, "\n")
					return "", io.EOF
				}
			case 'u':
				secret = secret[:0]
			}
		}
	}
}

// ReadInput reads a REPL entry (multi-line aware) and saves it to history.
func (t *TerminalInput) ReadInput(ctx context.Context, prompt string) (string, error) {
	entry, err := t.read(ctx, prompt, readEntry)
	if err != nil {
		return "", err
	}
	// Preserve legacy triple-quote multi-line block entry if entered explicitly.
	if strings.TrimSpace(entry) == `"""` {
		var lines []string
		for {
			line, lerr := t.read(ctx, continuationPrompt, readContinue)
			if lerr != nil {
				return "", lerr
			}
			if strings.TrimSpace(line) == `"""` {
				entry = strings.Join(lines, "\n")
				break
			}
			lines = append(lines, line)
		}
	}
	if strings.TrimSpace(entry) != "" {
		t.RecordHistory(entry)
	}
	return entry, nil
}

func (t *TerminalInput) readLine(ctx context.Context, text string, kind readKind, prefill string) (string, error) {
	select {
	case t.turn <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-t.turn }()

	// Print any preamble lines before the active prompt line once.
	prompt := text
	if i := strings.LastIndexByte(text, '\n'); i >= 0 {
		_, _ = io.WriteString(t.io.stdout, text[:i+1])
		prompt = text[i+1:]
	}

	if kind == readEntry && prefill == "" {
		t.mu.Lock()
		prefill, t.nextInput = t.nextInput, ""
		t.mu.Unlock()
	}

	for {
		t.mu.Lock()
		bindings := t.bindings
		promptKeys := t.promptKeys
		vim := t.vim
		completer := t.completer
		suggest := t.suggest
		t.mu.Unlock()

		var hist, searchHist *historyStore
		if kind == readEntry || kind == readContinue {
			hist = t.navHistory()
			searchHist = t.history
		}

		sess := newComposerSession(composerConfig{
			in:            t.io.stdin,
			out:           t.io.stdout,
			ready:         t.io.ready,
			enterRaw:      t.io.enterRaw,
			leaveRaw:      t.io.leaveRaw,
			isTTY:         t.io.isTTY,
			getSize:       t.io.getSize,
			getenv:        t.io.getenv,
			prompt:        prompt,
			prefill:       prefill,
			kind:          kind,
			vim:           vim,
			bindings:      bindings,
			promptKeys:    promptKeys,
			completer:     completer,
			suggest:       suggest,
			history:       hist,
			searchHistory: searchHist,
			onStart:       t.io.onStart,
		})
		res, err := sess.run(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", err
		}
		if res.interrupted {
			t.interrupt()
			return "", context.Canceled
		}
		if res.eof {
			return "", io.EOF
		}
		if res.action == actionRewind {
			return "", ErrRewindKey
		}
		if res.action != actionEditor {
			return res.text, nil
		}
		// Ctrl+G: submit what the editor saves, or go back to the composer.
		prompt = sess.prompt
		if edited, ok := t.runEditor(prompt, res.text); ok {
			return edited, nil
		}
		prefill = res.text
	}
}

// paths lists workspace entries matching partial ("src/ma" -> "src/main.go").
// Hidden entries are offered only when the partial name starts with ".".
func (c *Completer) paths(partial string) []string {
	if strings.Contains(partial, "..") || filepath.IsAbs(partial) {
		return nil
	}
	dir, base := filepath.Split(partial)
	entries, err := os.ReadDir(filepath.Join(c.workspace, dir))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".") {
			continue
		}
		if !strings.HasPrefix(name, base) {
			continue
		}
		p := dir + name
		if e.IsDir() {
			p += "/"
		}
		out = append(out, p)
		if len(out) >= 200 {
			break
		}
	}
	return out
}
