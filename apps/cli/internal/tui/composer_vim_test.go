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
	"testing"

	"github.com/stretchr/testify/assert"
)

func runVimEvents(t *testing.T, v *vimState, b *composerBuffer, events ...keyEvent) vimOutcome {
	t.Helper()
	var last vimOutcome
	for _, ev := range events {
		last = v.Handle(ev, b)
	}
	return last
}

func runeEvents(s string) []keyEvent {
	out := make([]keyEvent, 0, len(s))
	for _, r := range s {
		out = append(out, keyEvent{kind: keyRune, r: r})
	}
	return out
}

func TestVimModeTransitionsAndEnterNewline(t *testing.T) {
	v := newVimState()
	b := newComposerBuffer()
	assert.Equal(t, vimInsert, v.Mode())

	// Type in insert mode, newline via Shift+Enter / Ctrl+J.
	runVimEvents(t, v, b, runeEvents("ab")...)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyNewline}, b))
	runVimEvents(t, v, b, runeEvents("cd")...)
	assert.Equal(t, "ab\ncd", b.Expand())
	assert.Equal(t, 5, b.Cursor())

	// Enter submits in insert mode.
	assert.Equal(t, vimSubmit, v.Handle(keyEvent{kind: keyEnter}, b))

	// Esc transitions vimInsert -> vimNormal and moves cursor onto 'd'.
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyEsc}, b))
	assert.Equal(t, vimNormal, v.Mode())
	assert.Equal(t, 4, b.Cursor())

	// Second Esc in vimNormal is still consumed (never triggers double-Esc clear/rewind).
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyEsc}, b))
	assert.Equal(t, vimNormal, v.Mode())
	assert.Equal(t, "ab\ncd", b.Expand())

	// Enter submits in normal mode too.
	assert.Equal(t, vimSubmit, v.Handle(keyEvent{kind: keyEnter}, b))

	// Shift+Enter / Ctrl+J inserts newline in normal mode.
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyNewline}, b))
	assert.Equal(t, "ab\nc\nd", b.Expand())

	// Reset restores vimInsert.
	v.Reset()
	assert.Equal(t, vimInsert, v.Mode())
}

func TestVimNormalMotions(t *testing.T) {
	tests := []struct {
		name       string
		initial    string
		start      int
		keys       string
		wantCursor int
	}{
		{"h moves left within line", "hello", 3, "hh", 1},
		{"h stops at line start", "a\nbc", 2, "hh", 2},
		{"l moves right and stops at last char", "hello", 2, "lllll", 4},
		{"j and k move across lines", "first\nhi\nthird line", 4, "jk", 1},
		{"0 moves to line start", "  hello", 5, "0", 0},
		{"^ moves to first non-blank", "  \thello", 6, "^", 3},
		{"$ moves to last char of line", "hello\nworld", 0, "$", 4},
		{"gg moves to start of buffer", "line1\nline2\nline3", 14, "gg", 0},
		{"G moves to start of last line", "line1\nline2\nline3", 2, "G", 12},
		{"w advances across words and punctuation", "foo.bar baz", 0, "www", 8},
		{"b moves backward by word", "foo.bar baz", 10, "bbb", 3},
		{"e moves to word ends", "foo bar baz", 0, "ee", 6},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := newVimState()
			b := newComposerBuffer()
			b.SetText(tc.initial)
			b.SetCursor(tc.start)
			v.mode = vimNormal

			runVimEvents(t, v, b, runeEvents(tc.keys)...)
			assert.Equal(t, tc.wantCursor, b.Cursor())
		})
	}
}

func TestVimNormalEditsAndModeSwitch(t *testing.T) {
	tests := []struct {
		name       string
		initial    string
		start      int
		events     []keyEvent
		wantText   string
		wantCursor int
		wantMode   vimMode
	}{
		{
			name:       "i inserts before cursor",
			initial:    "ac",
			start:      1,
			events:     runeEvents("ib"),
			wantText:   "abc",
			wantCursor: 2,
			wantMode:   vimInsert,
		},
		{
			name:       "a appends after cursor",
			initial:    "ab",
			start:      1,
			events:     runeEvents("ac"),
			wantText:   "abc",
			wantCursor: 3,
			wantMode:   vimInsert,
		},
		{
			name:       "I inserts at first non-blank",
			initial:    "  world",
			start:      5,
			events:     runeEvents("Ihi "),
			wantText:   "  hi world",
			wantCursor: 5,
			wantMode:   vimInsert,
		},
		{
			name:       "A appends at end of current line",
			initial:    "one\ntwo",
			start:      0,
			events:     runeEvents("A!"),
			wantText:   "one!\ntwo",
			wantCursor: 4,
			wantMode:   vimInsert,
		},
		{
			name:       "o opens line below",
			initial:    "one\ntwo",
			start:      1,
			events:     runeEvents("omid"),
			wantText:   "one\nmid\ntwo",
			wantCursor: 7,
			wantMode:   vimInsert,
		},
		{
			name:       "O opens line above",
			initial:    "one\ntwo",
			start:      5,
			events:     runeEvents("Omid"),
			wantText:   "one\nmid\ntwo",
			wantCursor: 7,
			wantMode:   vimInsert,
		},
		{
			name:       "x deletes char under cursor and clamps at end",
			initial:    "abc",
			start:      2,
			events:     runeEvents("x"),
			wantText:   "ab",
			wantCursor: 1,
			wantMode:   vimNormal,
		},
		{
			name:       "dd deletes middle line",
			initial:    "one\ntwo\nthree",
			start:      5,
			events:     runeEvents("dd"),
			wantText:   "one\nthree",
			wantCursor: 4,
			wantMode:   vimNormal,
		},
		{
			name:       "dd deletes last line",
			initial:    "one\ntwo",
			start:      5,
			events:     runeEvents("dd"),
			wantText:   "one",
			wantCursor: 0,
			wantMode:   vimNormal,
		},
		{
			name:       "dd clears single line",
			initial:    "only",
			start:      2,
			events:     runeEvents("dd"),
			wantText:   "",
			wantCursor: 0,
			wantMode:   vimNormal,
		},
		{
			name:       "dw deletes word and trailing spaces",
			initial:    "foo bar baz",
			start:      0,
			events:     runeEvents("dw"),
			wantText:   "bar baz",
			wantCursor: 0,
			wantMode:   vimNormal,
		},
		{
			name:       "D deletes to end of current line only",
			initial:    "hello world\nnext",
			start:      5,
			events:     runeEvents("D"),
			wantText:   "hello\nnext",
			wantCursor: 4,
			wantMode:   vimNormal,
		},
		{
			name:       "C deletes to end of line and enters insert mode",
			initial:    "hello world\nnext",
			start:      6,
			events:     runeEvents("Cgo"),
			wantText:   "hello go\nnext",
			wantCursor: 8,
			wantMode:   vimInsert,
		},
		{
			name:       "cc replaces current line contents in insert mode",
			initial:    "one\nold\nthree",
			start:      5,
			events:     runeEvents("ccnew"),
			wantText:   "one\nnew\nthree",
			wantCursor: 7,
			wantMode:   vimInsert,
		},
		{
			name:       "r replaces char under cursor without advancing",
			initial:    "hat",
			start:      0,
			events:     runeEvents("rc"),
			wantText:   "cat",
			wantCursor: 0,
			wantMode:   vimNormal,
		},
		{
			name:       "u undoes edit and stays clamped in normal mode",
			initial:    "hello world",
			start:      0,
			events:     runeEvents("dwu"),
			wantText:   "hello world",
			wantCursor: 0,
			wantMode:   vimNormal,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := newVimState()
			b := newComposerBuffer()
			b.SetText(tc.initial)
			b.SetCursor(tc.start)
			v.mode = vimNormal

			runVimEvents(t, v, b, tc.events...)
			assert.Equal(t, tc.wantText, b.Expand())
			assert.Equal(t, tc.wantCursor, b.Cursor())
			assert.Equal(t, tc.wantMode, v.Mode())
		})
	}
}

func TestVimPasteChipAndUnhandledKeys(t *testing.T) {
	v := newVimState()
	b := newComposerBuffer()

	// Insert text + paste chip in insert mode.
	runVimEvents(t, v, b, runeEvents("hi ")...)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyPaste, text: "line1\nline2"}, b))
	runVimEvents(t, v, b, runeEvents(" end")...)

	// Enter normal mode, move backward onto paste chip with 'b', delete it with 'x', undo with 'u'.
	v.Handle(keyEvent{kind: keyEsc}, b)
	runVimEvents(t, v, b, runeEvents("bb")...)
	assert.True(t, b.IsChipAt(b.Cursor()))

	v.Handle(keyEvent{kind: keyRune, r: 'x'}, b)
	assert.Equal(t, "hi  end", b.Expand())

	v.Handle(keyEvent{kind: keyRune, r: 'u'}, b)
	assert.Equal(t, "hi line1\nline2 end", b.Expand())

	// Esc cancels a pending operator without mutating the buffer.
	v.Handle(keyEvent{kind: keyRune, r: 'd'}, b)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyEsc}, b))
	v.Handle(keyEvent{kind: keyRune, r: 'd'}, b)
	assert.Equal(t, "hi line1\nline2 end", b.Expand())

	// Ctrl keys, Tab, and EOF remain unhandled for outer composer handling.
	assert.Equal(t, vimUnhandled, v.Handle(keyEvent{kind: keyCtrl, r: 'c'}, b))
	assert.Equal(t, vimUnhandled, v.Handle(keyEvent{kind: keyTab}, b))
	assert.Equal(t, vimUnhandled, v.Handle(keyEvent{kind: keyEOF}, b))
}

func TestVimInsertEditingAndNormalEdgeCases(t *testing.T) {
	v := newVimState()
	b := newComposerBuffer()

	// Insert mode: Backspace, Delete, Alt+Backspace, unhandled Ctrl key.
	runVimEvents(t, v, b, runeEvents("one two three")...)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyBackspace}, b))
	assert.Equal(t, "one two thre", b.Expand())
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyAltBackspace}, b))
	assert.Equal(t, "one two ", b.Expand())
	b.SetCursor(0)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyDelete}, b))
	assert.Equal(t, "ne two ", b.Expand())
	assert.Equal(t, vimUnhandled, v.Handle(keyEvent{kind: keyCtrl, r: 'g'}, b))

	// Normal mode: arrow keys, Delete, cw, pending non-rune, empty buffer motions.
	v.Handle(keyEvent{kind: keyEsc}, b)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyRight}, b))
	assert.Equal(t, 1, b.Cursor())
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyLeft}, b))
	assert.Equal(t, 0, b.Cursor())
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyDelete}, b))
	assert.Equal(t, "e two ", b.Expand())

	// cw changes word and enters insert mode.
	runVimEvents(t, v, b, runeEvents("cwhi")...)
	assert.Equal(t, vimInsert, v.Mode())
	assert.Equal(t, "hitwo ", b.Expand())

	// Pending operator cancelled by non-rune non-ctrl key (e.g. Tab).
	v.Handle(keyEvent{kind: keyEsc}, b)
	v.Handle(keyEvent{kind: keyRune, r: 'r'}, b)
	assert.Equal(t, vimHandled, v.Handle(keyEvent{kind: keyTab}, b))

	// Word motions with paste chip & end-of-buffer.
	b.Reset()
	b.InsertPaste("p1\np2")
	b.InsertRune(' ')
	b.InsertRune('z')
	b.SetCursor(0)
	v.mode = vimNormal
	runVimEvents(t, v, b, runeEvents("w")...)
	assert.Equal(t, 2, b.Cursor())
	runVimEvents(t, v, b, runeEvents("w")...) // at end
	assert.Equal(t, 2, b.Cursor())
	runVimEvents(t, v, b, runeEvents("e")...) // at end
	assert.Equal(t, 2, b.Cursor())
	b.SetCursor(0)
	runVimEvents(t, v, b, runeEvents("dw")...) // delete chip + trailing space
	assert.Equal(t, "z", b.Expand())

	// Word end on chip and trailing spaces.
	b.Reset()
	b.SetText("a ")
	b.InsertPaste("x\ny")
	b.InsertRune(' ')
	b.SetCursor(0)
	runVimEvents(t, v, b, runeEvents("e")...)
	assert.True(t, b.IsChipAt(b.Cursor()))
	runVimEvents(t, v, b, runeEvents("e")...)
	assert.Equal(t, 3, b.Cursor())

	// Empty buffer motions do not panic.
	b.Reset()
	runVimEvents(t, v, b, runeEvents("Gwbewdw")...)
	assert.Equal(t, 0, b.Cursor())
}
