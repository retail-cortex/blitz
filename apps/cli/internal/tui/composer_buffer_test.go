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
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testChipLabel(id, lines int) string {
	return fmt.Sprintf("[Pasted text #%d +%d lines]", id, lines)
}

func TestComposerBufferBasicEditsAndUndo(t *testing.T) {
	b := newComposerBuffer()
	assert.True(t, b.Empty())
	assert.False(t, b.Backspace())
	assert.False(t, b.Delete())
	assert.False(t, b.Undo())

	for _, r := range "hello" {
		b.InsertRune(r)
	}
	b.InsertNewline()
	for _, r := range "world" {
		b.InsertRune(r)
	}
	assert.Equal(t, "hello\nworld", b.Expand())
	assert.Equal(t, 11, b.Cursor())

	assert.True(t, b.Backspace())
	assert.Equal(t, "hello\nworl", b.Expand())
	assert.Equal(t, 10, b.Cursor())

	b.SetCursor(0)
	assert.True(t, b.Delete())
	assert.Equal(t, "ello\nworl", b.Expand())
	assert.Equal(t, 0, b.Cursor())

	assert.True(t, b.Undo())
	assert.Equal(t, "hello\nworl", b.Expand())
	assert.Equal(t, 0, b.Cursor())

	assert.True(t, b.Undo())
	assert.Equal(t, "hello\nworld", b.Expand())
	assert.Equal(t, 11, b.Cursor())

	b.Clear()
	assert.True(t, b.Empty())
	assert.Equal(t, 0, b.Cursor())

	// Clear is undoable.
	assert.True(t, b.Undo())
	assert.Equal(t, "hello\nworld", b.Expand())

	// Reset wipes text and undo history.
	b.Reset()
	assert.True(t, b.Empty())
	assert.False(t, b.Undo())
}

func TestComposerBufferInsertPaste(t *testing.T) {
	t.Run("short single-line paste inserts inline", func(t *testing.T) {
		b := newComposerBuffer()
		b.SetText("hi ")
		b.InsertPaste("there")
		assert.Equal(t, "hi there", b.Expand())
		assert.Equal(t, 8, b.Len())
		assert.Equal(t, "hi there", string(b.DisplayRunes(testChipLabel)))
	})

	t.Run("exact 160-rune single-line paste inserts inline", func(t *testing.T) {
		b := newComposerBuffer()
		exact := strings.Repeat("a", inlinePasteMaxRunes)
		b.InsertPaste(exact)
		assert.Equal(t, inlinePasteMaxRunes, b.Len())
		assert.Equal(t, exact, b.Expand())
		assert.False(t, b.IsChipAt(0))
	})

	t.Run("over 160-rune single-line paste creates chip", func(t *testing.T) {
		b := newComposerBuffer()
		long := strings.Repeat("x", inlinePasteMaxRunes+1)
		b.InsertPaste(long)
		assert.Equal(t, 1, b.Len())
		assert.True(t, b.IsChipAt(0))
		chip, ok := b.ChipAt(0)
		require.True(t, ok)
		assert.Equal(t, 1, chip.id)
		assert.Equal(t, 1, chip.lines)
		assert.Equal(t, long, b.Expand())
		assert.Equal(t, "[Pasted text #1 +1 lines]", string(b.DisplayRunes(testChipLabel)))
		assert.Equal(t, "[#1 +1]", string(b.DisplayRunes(nil)))
	})

	t.Run("multi-line pastes get monotonic IDs and atomic edits", func(t *testing.T) {
		b := newComposerBuffer()
		b.SetText("prefix ")
		b.InsertPaste("line1\r\nline2\rline3\n")
		b.InsertRune(' ')
		b.InsertPaste("a\nb")

		assert.Equal(t, "prefix [Pasted text #1 +3 lines] [Pasted text #2 +2 lines]", string(b.DisplayRunes(testChipLabel)))
		assert.Equal(t, "prefix line1\nline2\nline3\n a\nb", b.Expand())

		// Backspace removes chip #2 atomically.
		assert.True(t, b.Backspace())
		assert.Equal(t, "prefix [Pasted text #1 +3 lines] ", string(b.DisplayRunes(testChipLabel)))
		assert.Equal(t, "prefix line1\nline2\nline3\n ", b.Expand())

		// Undo restores chip #2 intact.
		assert.True(t, b.Undo())
		assert.Equal(t, "prefix line1\nline2\nline3\n a\nb", b.Expand())

		// DeleteWordLeft deletes chip #2 atomically.
		assert.True(t, b.DeleteWordLeft())
		assert.Equal(t, "prefix line1\nline2\nline3\n ", b.Expand())

		// Move onto chip #1 and Delete removes it atomically.
		b.SetCursor(7)
		assert.True(t, b.IsChipAt(7))
		assert.True(t, b.Delete())
		assert.Equal(t, "prefix  ", b.Expand())
	})
}

func TestComposerBufferWordAndLineEditing(t *testing.T) {
	tests := []struct {
		name       string
		initial    string
		cursor     int
		op         func(b *composerBuffer) bool
		wantMoved  bool
		wantText   string
		wantCursor int
	}{
		{
			name:       "DeleteWordLeft removes trailing word",
			initial:    "hello world",
			cursor:     11,
			op:         (*composerBuffer).DeleteWordLeft,
			wantMoved:  true,
			wantText:   "hello ",
			wantCursor: 6,
		},
		{
			name:       "DeleteWordLeft skips spaces and removes word",
			initial:    "hello   ",
			cursor:     8,
			op:         (*composerBuffer).DeleteWordLeft,
			wantMoved:  true,
			wantText:   "",
			wantCursor: 0,
		},
		{
			name:       "DeleteWordLeft removes punctuation run",
			initial:    "foo/bar///",
			cursor:     10,
			op:         (*composerBuffer).DeleteWordLeft,
			wantMoved:  true,
			wantText:   "foo/bar",
			wantCursor: 7,
		},
		{
			name:       "DeleteWordLeft at line start joins previous line",
			initial:    "first\nsecond",
			cursor:     6,
			op:         (*composerBuffer).DeleteWordLeft,
			wantMoved:  true,
			wantText:   "firstsecond",
			wantCursor: 5,
		},
		{
			name:       "KillToEnd clears rest of line",
			initial:    "hello world\nnext",
			cursor:     5,
			op:         (*composerBuffer).KillToEnd,
			wantMoved:  true,
			wantText:   "hello\nnext",
			wantCursor: 5,
		},
		{
			name:       "KillToEnd at newline joins next line",
			initial:    "hello\nnext",
			cursor:     5,
			op:         (*composerBuffer).KillToEnd,
			wantMoved:  true,
			wantText:   "hellonext",
			wantCursor: 5,
		},
		{
			name:       "KillToStart clears prefix on current line only",
			initial:    "first\nhello world",
			cursor:     11,
			op:         (*composerBuffer).KillToStart,
			wantMoved:  true,
			wantText:   "first\n world",
			wantCursor: 6,
		},
		{
			name:       "KillToStart at line start is no-op",
			initial:    "first\nsecond",
			cursor:     6,
			op:         (*composerBuffer).KillToStart,
			wantMoved:  false,
			wantText:   "first\nsecond",
			wantCursor: 6,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := newComposerBuffer()
			b.SetText(tc.initial)
			b.SetCursor(tc.cursor)
			got := tc.op(b)
			assert.Equal(t, tc.wantMoved, got)
			assert.Equal(t, tc.wantText, b.Expand())
			assert.Equal(t, tc.wantCursor, b.Cursor())
		})
	}
}

func TestComposerBufferMotions(t *testing.T) {
	b := newComposerBuffer()
	b.SetText("alpha beta\nshort\nvery long third line")

	// Start at end of third line.
	assert.False(t, b.MoveDown())
	assert.False(t, b.MoveRight())

	// MoveLineStart / MoveLineEnd
	assert.True(t, b.MoveLineStart())
	assert.Equal(t, 17, b.Cursor())
	assert.False(t, b.MoveLineStart())

	assert.True(t, b.MoveLineEnd())
	assert.Equal(t, 37, b.Cursor())
	assert.False(t, b.MoveLineEnd())

	// MoveUp clamps to shorter middle line, then moves to first line.
	assert.True(t, b.MoveUp())
	assert.Equal(t, 16, b.Cursor()) // end of "short"
	assert.True(t, b.MoveUp())
	assert.Equal(t, 5, b.Cursor()) // col 5 on "alpha beta"
	assert.False(t, b.MoveUp())    // already on first line

	// MoveDown back to middle line (col 5 -> end of "short"), then third line (col 5).
	assert.True(t, b.MoveDown())
	assert.Equal(t, 16, b.Cursor())
	assert.True(t, b.MoveDown())
	assert.Equal(t, 22, b.Cursor())

	// MoveWordLeft / MoveWordRight with paste chip.
	b.Reset()
	b.SetText("one ")
	b.InsertPaste("p1\np2")
	b.InsertRune(' ')
	b.InsertRune('t')
	b.InsertRune('w')
	b.InsertRune('o')

	assert.True(t, b.MoveWordLeft())
	assert.Equal(t, 6, b.Cursor()) // start of "two"
	assert.True(t, b.MoveWordLeft())
	assert.Equal(t, 4, b.Cursor()) // start of chip
	assert.True(t, b.MoveWordLeft())
	assert.Equal(t, 0, b.Cursor()) // start of "one"
	assert.False(t, b.MoveWordLeft())

	assert.True(t, b.MoveWordRight())
	assert.Equal(t, 3, b.Cursor()) // end of "one"
	assert.True(t, b.MoveWordRight())
	assert.Equal(t, 5, b.Cursor()) // after chip
	assert.True(t, b.MoveWordRight())
	assert.Equal(t, 9, b.Cursor()) // end of "two"
	assert.False(t, b.MoveWordRight())
}

func TestComposerBufferDisplayLayout(t *testing.T) {
	tests := []struct {
		name  string
		setup func(b *composerBuffer)
		width int
		want  displayLayout
	}{
		{
			name:  "empty buffer",
			setup: func(b *composerBuffer) {},
			width: 20,
			want:  displayLayout{lines: []string{""}, cursorRow: 0, cursorCol: 0},
		},
		{
			name: "wraps at width-1 to avoid pending wrap",
			setup: func(b *composerBuffer) {
				b.SetText("abcde") // width=6 -> wrapWidth=5, stays on 1 line
			},
			width: 6,
			want:  displayLayout{lines: []string{"abcde"}, cursorRow: 0, cursorCol: 5},
		},
		{
			name: "sixth char wraps to next row",
			setup: func(b *composerBuffer) {
				b.SetText("abcdef")
			},
			width: 6,
			want:  displayLayout{lines: []string{"abcde", "f"}, cursorRow: 1, cursorCol: 1},
		},
		{
			name: "hard newlines and trailing newline",
			setup: func(b *composerBuffer) {
				b.SetText("hi\n")
			},
			width: 20,
			want:  displayLayout{lines: []string{"hi", ""}, cursorRow: 1, cursorCol: 0},
		},
		{
			name: "wide CJK characters wrap cleanly when 1 cell remains",
			setup: func(b *composerBuffer) {
				b.SetText("abcd中x") // wrapWidth=5: "abcd"(4), "中"(2) wraps -> row 1 "中x"(3)
			},
			width: 6,
			want:  displayLayout{lines: []string{"abcd", "中x"}, cursorRow: 1, cursorCol: 3},
		},
		{
			name: "combining mark has zero display width",
			setup: func(b *composerBuffer) {
				b.SetText("e\u0301x")
			},
			width: 10,
			want:  displayLayout{lines: []string{"e\u0301x"}, cursorRow: 0, cursorCol: 2},
		},
		{
			name: "tab expands to 4 spaces",
			setup: func(b *composerBuffer) {
				b.SetText("\tx")
			},
			width: 20,
			want:  displayLayout{lines: []string{"    x"}, cursorRow: 0, cursorCol: 5},
		},
		{
			name: "paste chip renders expanded label and maps cursor after chip",
			setup: func(b *composerBuffer) {
				b.SetText("> ")
				b.InsertPaste("a\nb")
				b.InsertRune('!')
			},
			width: 80,
			want: displayLayout{
				lines:     []string{"> [Pasted text #1 +2 lines]!"},
				cursorRow: 0,
				cursorCol: 28,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := newComposerBuffer()
			tc.setup(b)
			got := b.DisplayLayout(tc.width, testChipLabel)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestComposerBufferVisualMove(t *testing.T) {
	b := newComposerBuffer()
	b.SetText("abcdefghij") // width=6 -> wrapWidth=5 -> "abcde", "fghij"
	b.SetCursor(7)          // row 1, col 2 ('h')

	assert.False(t, b.MoveDownVisual(6, nil))
	assert.True(t, b.MoveUpVisual(6, nil))
	assert.Equal(t, 2, b.Cursor()) // row 0, col 2 ('c')
	assert.False(t, b.MoveUpVisual(6, nil))

	assert.True(t, b.MoveDownVisual(6, nil))
	assert.Equal(t, 7, b.Cursor())
}

func TestComposerBufferCompletionHelpers(t *testing.T) {
	b := newComposerBuffer()
	b.SetText("inspect @src/ma")
	word, start, end := b.WordAtCursor()
	assert.Equal(t, "@src/ma", word)
	assert.Equal(t, 8, start)
	assert.Equal(t, 15, end)
	assert.Equal(t, "inspect @src/ma", b.PrefixBeforeCursor())

	b.ReplaceRange(start, end, "@src/main.go")
	assert.Equal(t, "inspect @src/main.go", b.Expand())
	assert.Equal(t, 20, b.Cursor())

	// Paste chip before cursor becomes a space in PrefixBeforeCursor and breaks WordAtCursor.
	b.Reset()
	b.InsertPaste("line1\nline2")
	for _, r := range "@pkg/api" {
		b.InsertRune(r)
	}
	word, start, end = b.WordAtCursor()
	assert.Equal(t, "@pkg/api", word)
	assert.Equal(t, 1, start)
	assert.Equal(t, 9, end)
	assert.Equal(t, " @pkg/api", b.PrefixBeforeCursor())
}

func TestComposerBufferEdgeCases(t *testing.T) {
	b := newComposerBuffer()
	assert.False(t, b.MoveLeft())
	assert.False(t, b.DeleteWordLeft())
	assert.False(t, b.KillToEnd())
	assert.False(t, b.IsChipAt(-1))
	assert.False(t, b.IsChipAt(0))
	_, ok := b.ChipAt(-1)
	assert.False(t, ok)
	b.Clear() // no-op on empty
	b.InsertPaste("")
	assert.True(t, b.Empty())

	b.SetText("ab")
	b.SetText("ab") // no-op when unchanged
	assert.Equal(t, []rune("ab"), b.Runes())
	assert.True(t, b.MoveLeft())
	assert.Equal(t, 1, b.Cursor())
	assert.True(t, b.MoveRight())
	assert.Equal(t, 2, b.Cursor())
	assert.False(t, b.replaceRuneAt(5, 'z'))
	assert.False(t, b.deleteRange(2, 2))

	// Undo stack cap evicts oldest snapshots without panicking.
	b.Reset()
	for i := range maxUndoSnapshots + 5 {
		b.InsertRune(rune('a' + (i % 26)))
	}
	undone := 0
	for b.Undo() {
		undone++
	}
	assert.Equal(t, maxUndoSnapshots, undone)

	// Exhausted paste-chip sentinel range falls back to inline insertion.
	b.Reset()
	b.nextChipID = int(pasteChipLimit - pasteChipBase + 1)
	b.InsertPaste("a\nb")
	assert.Equal(t, "a\nb", b.Expand())
	assert.Equal(t, 3, b.Len())
}
