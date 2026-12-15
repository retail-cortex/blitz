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
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/retail-cortex/blitz/pkg/i18n"
)

// Composer key constants used by KeyBindings and keyDecoder.
const (
	// rlKeyEsc is the private-use sentinel rune accepted by keyDecoder for a
	// lone Esc keypress.
	rlKeyEsc rune = '\uE000'
	// keyCtrlG is Ctrl+G (0x07): edit the input in $EDITOR.
	keyCtrlG rune = 0x07
	// keyBindShiftTab is the keybinding rune for Shift+Tab.
	keyBindShiftTab rune = '\uE001'
)

// doubleEscWindow is how soon a second Esc must follow the first.
const doubleEscWindow = 600 * time.Millisecond

// pollInterval is how often a read waiting for the terminal checks whether
// it was cancelled or resized.
const pollInterval = 50 * time.Millisecond

// PromptKeys are what REPL-only keys do at the main prompt.
type PromptKeys struct {
	// CycleMode switches to the next permission mode (Shift+Tab) and
	// returns the new prompt, or "" to leave it.
	CycleMode func() string
}

// readKind says which keys a read handles.
type readKind int

const (
	readAsk      readKind = iota // approvals, questions: Esc is Ctrl+C
	readEntry                    // the REPL prompt: all the keys
	readSteer                    // a message during a turn: Esc cancels it
	readContinue                 // a continuation line of an entry
)

// action is what a key asked for when it ended a read.
type action int

const (
	actionNone   action = iota
	actionEditor        // Ctrl+G: edit the line in $EDITOR
	actionRewind        // Esc Esc at an empty prompt: /rewind
)

// ErrRewindKey is what ReadInput returns when Esc Esc was pressed at an
// empty prompt: the REPL opens /rewind.
var ErrRewindKey = errors.New("rewind requested")

// ansiRE matches an ANSI CSI code, for the width a prompt takes on screen.
var ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// visibleWidth is how many columns s takes, without its colour codes.
func visibleWidth(s string) int {
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	return utf8.RuneCountInString(ansiRE.ReplaceAllString(s, ""))
}

// SetNextInput puts text in the next REPL prompt's line, to edit or send
// (a rewound prompt).
func (t *TerminalInput) SetNextInput(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.nextInput = text
}

// SetPromptKeys sets what the REPL's own keys do at the main prompt.
func (t *TerminalInput) SetPromptKeys(k PromptKeys) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.promptKeys = k
}

// errNoEditor means neither $VISUAL nor $EDITOR is set.
var errNoEditor = errors.New("no editor")

// editText opens text in $VISUAL or $EDITOR and returns what was saved,
// without a final newline.
func editText(text string, stdin io.Reader, stdout, stderr io.Writer) (string, error) {
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if editor == "" {
		return "", errNoEditor
	}
	f, err := os.CreateTemp("", "blitz-prompt-*.md")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	// The editor setting may carry arguments ("code --wait"); it is the
	// user's own command, run through the shell like git does.
	cmd := exec.Command("/bin/sh", "-c", editor+` "$1"`, "sh", f.Name())
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s: %w", editor, err)
	}
	b, err := os.ReadFile(f.Name())
	if err != nil {
		return "", err
	}
	return string(bytes.TrimRight(b, "\r\n")), nil
}

// runEditor edits line for the prompt and returns the text to submit.
// The text is echoed after the prompt, so the transcript shows it. On
// failure (or an empty file) it says so and returns ok false.
func (t *TerminalInput) runEditor(prompt, line string) (string, bool) {
	out := t.io.stdout
	text, err := t.edit(line)
	switch {
	case errors.Is(err, errNoEditor):
		fmt.Fprintf(out, "%s%s%s\n", Yellow, i18n.T("editor.none"), Reset)
		return "", false
	case err != nil:
		fmt.Fprintf(out, "%s✗ %s%s\n", Red, i18n.T("editor.failed", "error", safe(err.Error())), Reset)
		return "", false
	case strings.TrimSpace(text) == "":
		fmt.Fprintf(out, "%s%s%s\n", Dim, i18n.T("editor.empty"), Reset)
		return "", false
	}
	fmt.Fprintf(out, "%s%s\n", prompt, safe(text))
	return text, true
}
