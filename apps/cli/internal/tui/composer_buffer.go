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
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/width"
)

const (
	// pasteChipBase is the start of the Private Use Area rune range reserved for
	// atomic paste-chip sentinels inside composerBuffer.
	pasteChipBase rune = '\uE200'
	// pasteChipLimit is the upper bound (inclusive) for paste-chip sentinels.
	pasteChipLimit rune = '\uEFFF'
	// inlinePasteMaxRunes is the maximum rune count of a single-line paste that
	// is inserted inline rather than collapsed into a paste chip.
	inlinePasteMaxRunes = 160
	// maxUndoSnapshots caps the undo history depth.
	maxUndoSnapshots = 200
)

// pasteChip holds a collapsed multi-line or large paste stored as a single
// atomic sentinel rune inside composerBuffer.
type pasteChip struct {
	id    int
	text  string
	lines int
}

// bufferSnapshot captures buffer state for Undo.
type bufferSnapshot struct {
	runes  []rune
	cursor int
}

// displayLayout is the soft-wrapped visual representation of a composerBuffer
// along with the cursor's visual row and cell column.
type displayLayout struct {
	lines     []string
	cursorRow int
	cursorCol int
}

// composerBuffer manages multi-line prompt text, cursor position, atomic paste
// chips, undo history, and soft-wrapped display layout.
type composerBuffer struct {
	buf        []rune
	cursor     int
	chips      map[rune]pasteChip
	nextChipID int
	undoStack  []bufferSnapshot
}

// newComposerBuffer creates an empty composerBuffer.
func newComposerBuffer() *composerBuffer {
	return &composerBuffer{
		chips: make(map[rune]pasteChip),
	}
}

// Len returns the number of runes (including paste-chip sentinels) in the buffer.
func (b *composerBuffer) Len() int { return len(b.buf) }

// Empty reports whether the buffer contains no runes.
func (b *composerBuffer) Empty() bool { return len(b.buf) == 0 }

// Cursor returns the current cursor rune index (0..Len()).
func (b *composerBuffer) Cursor() int { return b.cursor }

// SetCursor moves the cursor to pos, clamped to [0, Len()].
func (b *composerBuffer) SetCursor(pos int) {
	b.cursor = max(0, min(pos, len(b.buf)))
}

// Runes returns a copy of the raw buffer runes (including chip sentinels).
func (b *composerBuffer) Runes() []rune {
	return slices.Clone(b.buf)
}

// IsChipAt reports whether the buffer rune at pos is a paste-chip sentinel.
func (b *composerBuffer) IsChipAt(pos int) bool {
	if pos < 0 || pos >= len(b.buf) {
		return false
	}
	return b.isPasteChip(b.buf[pos])
}

// ChipAt returns the pasteChip at buffer index pos, if any.
func (b *composerBuffer) ChipAt(pos int) (pasteChip, bool) {
	if pos < 0 || pos >= len(b.buf) {
		return pasteChip{}, false
	}
	chip, ok := b.chips[b.buf[pos]]
	return chip, ok
}

func (b *composerBuffer) isPasteChip(r rune) bool {
	_, ok := b.chips[r]
	return ok
}

func (b *composerBuffer) pushUndo() {
	snap := bufferSnapshot{
		runes:  slices.Clone(b.buf),
		cursor: b.cursor,
	}
	if len(b.undoStack) >= maxUndoSnapshots {
		copy(b.undoStack, b.undoStack[1:])
		b.undoStack[len(b.undoStack)-1] = snap
		return
	}
	b.undoStack = append(b.undoStack, snap)
}

// Undo restores the previous buffer snapshot. Returns false if nothing to undo.
func (b *composerBuffer) Undo() bool {
	if len(b.undoStack) == 0 {
		return false
	}
	last := b.undoStack[len(b.undoStack)-1]
	b.undoStack = b.undoStack[:len(b.undoStack)-1]
	b.buf = last.runes
	b.cursor = last.cursor
	return true
}

// InsertRune inserts r at the cursor and advances the cursor by one.
func (b *composerBuffer) InsertRune(r rune) {
	b.pushUndo()
	b.buf = slices.Insert(b.buf, b.cursor, r)
	b.cursor++
}

// InsertNewline inserts a newline rune at the cursor.
func (b *composerBuffer) InsertNewline() {
	b.InsertRune('\n')
}

// InsertPaste normalizes line endings in text and inserts it at the cursor.
// Short single-line pastes (<= inlinePasteMaxRunes) are inserted inline; larger
// or multi-line pastes become numbered atomic paste chips.
func (b *composerBuffer) InsertPaste(text string) {
	norm := normalizeNewlines(text)
	if norm == "" {
		return
	}
	if !strings.ContainsRune(norm, '\n') && utf8.RuneCountInString(norm) <= inlinePasteMaxRunes {
		b.pushUndo()
		rs := []rune(norm)
		b.buf = slices.Insert(b.buf, b.cursor, rs...)
		b.cursor += len(rs)
		return
	}
	sentinel, ok := b.allocateChip(norm)
	if !ok {
		// Fallback if sentinel range is exhausted: insert inline.
		b.pushUndo()
		rs := []rune(norm)
		b.buf = slices.Insert(b.buf, b.cursor, rs...)
		b.cursor += len(rs)
		return
	}
	b.pushUndo()
	b.buf = slices.Insert(b.buf, b.cursor, sentinel)
	b.cursor++
}

func (b *composerBuffer) allocateChip(norm string) (rune, bool) {
	sentinel := pasteChipBase + rune(b.nextChipID)
	for sentinel <= pasteChipLimit {
		if _, used := b.chips[sentinel]; !used {
			b.nextChipID++
			b.chips[sentinel] = pasteChip{
				id:    b.nextChipID,
				text:  norm,
				lines: countPasteLines(norm),
			}
			return sentinel, true
		}
		sentinel++
	}
	return 0, false
}

func countPasteLines(norm string) int {
	trimmed := strings.TrimSuffix(norm, "\n")
	return strings.Count(trimmed, "\n") + 1
}

// Backspace deletes the rune (or atomic paste chip) immediately before cursor.
func (b *composerBuffer) Backspace() bool {
	if b.cursor == 0 {
		return false
	}
	b.pushUndo()
	b.buf = slices.Delete(b.buf, b.cursor-1, b.cursor)
	b.cursor--
	return true
}

// Delete removes the rune (or atomic paste chip) at the cursor.
func (b *composerBuffer) Delete() bool {
	if b.cursor >= len(b.buf) {
		return false
	}
	b.pushUndo()
	b.buf = slices.Delete(b.buf, b.cursor, b.cursor+1)
	return true
}

// DeleteWordLeft deletes from the previous word boundary to the cursor
// (Ctrl+W / Alt+Backspace). At the start of a line after '\n', it removes only
// the newline to join with the previous line.
func (b *composerBuffer) DeleteWordLeft() bool {
	if b.cursor == 0 {
		return false
	}
	start := b.cursor
	if b.buf[start-1] == '\n' {
		start--
	} else {
		// Skip horizontal whitespace on the current line.
		for start > 0 && (b.buf[start-1] == ' ' || b.buf[start-1] == '\t') {
			start--
		}
		if start > 0 && b.buf[start-1] != '\n' {
			if b.isPasteChip(b.buf[start-1]) {
				start--
			} else if isWordRune(b.buf[start-1]) {
				for start > 0 && isWordRune(b.buf[start-1]) && !b.isPasteChip(b.buf[start-1]) {
					start--
				}
			} else {
				for start > 0 && !unicode.IsSpace(b.buf[start-1]) && !isWordRune(b.buf[start-1]) && !b.isPasteChip(b.buf[start-1]) {
					start--
				}
			}
		}
	}
	b.pushUndo()
	b.buf = slices.Delete(b.buf, start, b.cursor)
	b.cursor = start
	return true
}

// KillToEnd deletes from the cursor to the end of the current logical line
// (Ctrl+K). If the cursor is already on '\n', it deletes the newline.
func (b *composerBuffer) KillToEnd() bool {
	if b.cursor >= len(b.buf) {
		return false
	}
	_, end := b.lineBounds(b.cursor)
	delEnd := end
	if b.cursor == end && end < len(b.buf) && b.buf[end] == '\n' {
		delEnd = end + 1
	}
	b.pushUndo()
	b.buf = slices.Delete(b.buf, b.cursor, delEnd)
	return true
}

// KillToStart deletes from the start of the current logical line to the cursor
// (Ctrl+U).
func (b *composerBuffer) KillToStart() bool {
	start, _ := b.lineBounds(b.cursor)
	if b.cursor <= start {
		return false
	}
	b.pushUndo()
	b.buf = slices.Delete(b.buf, start, b.cursor)
	b.cursor = start
	return true
}

// MoveLeft moves the cursor one rune left.
func (b *composerBuffer) MoveLeft() bool {
	if b.cursor == 0 {
		return false
	}
	b.cursor--
	return true
}

// MoveRight moves the cursor one rune right.
func (b *composerBuffer) MoveRight() bool {
	if b.cursor >= len(b.buf) {
		return false
	}
	b.cursor++
	return true
}

// MoveWordLeft moves the cursor to the start of the previous word (Alt+B /
// Ctrl+Left). Paste chips act as single atomic words.
func (b *composerBuffer) MoveWordLeft() bool {
	if b.cursor == 0 {
		return false
	}
	pos := b.cursor
	// Skip backward over non-word characters (stopping at chips).
	for pos > 0 && !isWordRune(b.buf[pos-1]) && !b.isPasteChip(b.buf[pos-1]) {
		pos--
	}
	if pos > 0 && b.isPasteChip(b.buf[pos-1]) {
		pos--
	} else {
		for pos > 0 && isWordRune(b.buf[pos-1]) && !b.isPasteChip(b.buf[pos-1]) {
			pos--
		}
	}
	b.cursor = pos
	return true
}

// MoveWordRight moves the cursor to the end of the next word (Alt+F /
// Ctrl+Right). Paste chips act as single atomic words.
func (b *composerBuffer) MoveWordRight() bool {
	if b.cursor >= len(b.buf) {
		return false
	}
	pos := b.cursor
	// Skip forward over non-word characters (stopping at chips).
	for pos < len(b.buf) && !isWordRune(b.buf[pos]) && !b.isPasteChip(b.buf[pos]) {
		pos++
	}
	if pos < len(b.buf) && b.isPasteChip(b.buf[pos]) {
		pos++
	} else {
		for pos < len(b.buf) && isWordRune(b.buf[pos]) && !b.isPasteChip(b.buf[pos]) {
			pos++
		}
	}
	b.cursor = pos
	return true
}

// MoveLineStart moves the cursor to the beginning of the current logical line
// (Ctrl+A).
func (b *composerBuffer) MoveLineStart() bool {
	start, _ := b.lineBounds(b.cursor)
	if b.cursor == start {
		return false
	}
	b.cursor = start
	return true
}

// MoveLineEnd moves the cursor to the end of the current logical line (Ctrl+E).
func (b *composerBuffer) MoveLineEnd() bool {
	_, end := b.lineBounds(b.cursor)
	if b.cursor == end {
		return false
	}
	b.cursor = end
	return true
}

// MoveUp moves the cursor to the previous logical line, preserving column
// offset where possible. Returns false if already on the first logical line so
// the caller can fall back to history navigation.
func (b *composerBuffer) MoveUp() bool {
	start, _ := b.lineBounds(b.cursor)
	if start == 0 {
		return false
	}
	col := b.cursor - start
	prevEnd := start - 1
	prevStart, _ := b.lineBounds(prevEnd)
	b.cursor = min(prevStart+col, prevEnd)
	return true
}

// MoveDown moves the cursor to the next logical line, preserving column offset
// where possible. Returns false if already on the last logical line so the
// caller can fall back to history navigation.
func (b *composerBuffer) MoveDown() bool {
	start, end := b.lineBounds(b.cursor)
	if end >= len(b.buf) {
		return false
	}
	col := b.cursor - start
	nextStart := end + 1
	_, nextEnd := b.lineBounds(nextStart)
	b.cursor = min(nextStart+col, nextEnd)
	return true
}

// MoveUpVisual moves the cursor up one soft-wrapped visual row for the given
// terminal width. Returns false when already on the first visual row.
func (b *composerBuffer) MoveUpVisual(width int, chipLabel func(id, lines int) string) bool {
	return b.moveVisual(width, chipLabel, -1)
}

// MoveDownVisual moves the cursor down one soft-wrapped visual row for the
// given terminal width. Returns false when already on the last visual row.
func (b *composerBuffer) MoveDownVisual(width int, chipLabel func(id, lines int) string) bool {
	return b.moveVisual(width, chipLabel, 1)
}

func (b *composerBuffer) moveVisual(width int, chipLabel func(id, lines int) string, delta int) bool {
	layout, positions := b.computeLayout(width, chipLabel)
	targetRow := layout.cursorRow + delta
	if targetRow < 0 || targetRow >= len(layout.lines) {
		return false
	}
	bestIdx := -1
	bestDist := 1 << 30
	for idx, pos := range positions {
		if pos.row != targetRow {
			continue
		}
		dist := pos.col - layout.cursorCol
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist {
			bestDist = dist
			bestIdx = idx
		}
	}
	if bestIdx < 0 {
		return false
	}
	b.cursor = bestIdx
	return true
}

// SetText replaces the buffer contents with text (normalizing line endings)
// and moves the cursor to the end.
func (b *composerBuffer) SetText(text string) {
	rs := []rune(normalizeNewlines(text))
	if slices.Equal(b.buf, rs) && b.cursor == len(rs) {
		return
	}
	b.pushUndo()
	b.buf = rs
	b.cursor = len(b.buf)
}

// Clear empties the buffer and resets the cursor to 0 (undoable).
func (b *composerBuffer) Clear() {
	if len(b.buf) == 0 && b.cursor == 0 {
		return
	}
	b.pushUndo()
	b.buf = nil
	b.cursor = 0
}

// Reset clears buffer text, cursor, paste chips, and undo history for a new prompt.
func (b *composerBuffer) Reset() {
	b.buf = nil
	b.cursor = 0
	b.chips = make(map[rune]pasteChip)
	b.nextChipID = 0
	b.undoStack = nil
}

// ReplaceRange replaces buf[start:end] with replacement and places the cursor
// right after the inserted text.
func (b *composerBuffer) ReplaceRange(start, end int, replacement string) {
	start = max(0, min(start, len(b.buf)))
	end = max(start, min(end, len(b.buf)))
	b.pushUndo()
	rs := []rune(normalizeNewlines(replacement))
	b.buf = slices.Replace(b.buf, start, end, rs...)
	b.cursor = start + len(rs)
}

// deleteRange removes buf[start:end] (undoable) and moves the cursor to start.
func (b *composerBuffer) deleteRange(start, end int) bool {
	start = max(0, min(start, len(b.buf)))
	end = max(start, min(end, len(b.buf)))
	if start >= end {
		return false
	}
	b.pushUndo()
	b.buf = slices.Delete(b.buf, start, end)
	b.cursor = start
	return true
}

// replaceRuneAt replaces the rune at pos with r (undoable) without moving cursor.
func (b *composerBuffer) replaceRuneAt(pos int, r rune) bool {
	if pos < 0 || pos >= len(b.buf) {
		return false
	}
	b.pushUndo()
	b.buf[pos] = r
	return true
}

// Expand replaces every paste-chip sentinel with its full stored text,
// returning the complete prompt string for submission or $EDITOR.
func (b *composerBuffer) Expand() string {
	var sb strings.Builder
	sb.Grow(len(b.buf))
	for _, r := range b.buf {
		if chip, ok := b.chips[r]; ok {
			sb.WriteString(chip.text)
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// DisplayRunes expands paste-chip sentinels using chipLabel for display.
func (b *composerBuffer) DisplayRunes(chipLabel func(id, lines int) string) []rune {
	out := make([]rune, 0, len(b.buf))
	for _, r := range b.buf {
		if chip, ok := b.chips[r]; ok {
			out = append(out, []rune(formatChipLabel(chip, chipLabel))...)
		} else {
			out = append(out, r)
		}
	}
	return out
}

// DisplayLayout computes soft-wrapped visual lines for a terminal of the given
// width (wrapping at max(1, width-1) to avoid VT100 right-margin pending wrap)
// and maps the cursor rune index to (cursorRow, cursorCol).
func (b *composerBuffer) DisplayLayout(width int, chipLabel func(id, lines int) string) displayLayout {
	layout, _ := b.computeLayout(width, chipLabel)
	return layout
}

type visualPos struct {
	row int
	col int
}

func (b *composerBuffer) computeLayout(termWidth int, chipLabel func(id, lines int) string) (displayLayout, []visualPos) {
	wrapWidth := max(1, termWidth-1)
	positions := make([]visualPos, len(b.buf)+1)

	var lines []string
	var curLine strings.Builder
	curCol := 0

	for i := 0; i <= len(b.buf); i++ {
		positions[i] = visualPos{row: len(lines), col: curCol}
		if i == len(b.buf) {
			break
		}
		r := b.buf[i]
		if r == '\n' {
			lines = append(lines, curLine.String())
			curLine.Reset()
			curCol = 0
			continue
		}

		var dr []rune
		if chip, ok := b.chips[r]; ok {
			dr = []rune(formatChipLabel(chip, chipLabel))
		} else if r == '\t' {
			dr = []rune("    ")
		} else {
			dr = []rune{r}
		}

		for _, ch := range dr {
			w := runeDisplayWidth(ch)
			if curCol > 0 && curCol+w > wrapWidth {
				lines = append(lines, curLine.String())
				curLine.Reset()
				curCol = 0
			}
			curLine.WriteRune(ch)
			curCol += w
		}
	}
	lines = append(lines, curLine.String())

	cur := positions[b.cursor]
	return displayLayout{
		lines:     lines,
		cursorRow: cur.row,
		cursorCol: cur.col,
	}, positions
}

// WordAtCursor returns the non-whitespace token surrounding or immediately
// preceding the cursor, along with its [start, end) rune indices. Paste chips
// act as word boundaries and are not included in the returned word.
func (b *composerBuffer) WordAtCursor() (word string, start, end int) {
	start = b.cursor
	for start > 0 && !unicode.IsSpace(b.buf[start-1]) && !b.isPasteChip(b.buf[start-1]) {
		start--
	}
	end = b.cursor
	for end < len(b.buf) && !unicode.IsSpace(b.buf[end]) && !b.isPasteChip(b.buf[end]) {
		end++
	}
	return string(b.buf[start:end]), start, end
}

// PrefixBeforeCursor returns the text before the cursor for /command and @path
// completion. Paste-chip sentinels before the cursor are replaced with spaces
// so PUA runes never leak into completers.
func (b *composerBuffer) PrefixBeforeCursor() string {
	var sb strings.Builder
	sb.Grow(b.cursor)
	for _, r := range b.buf[:b.cursor] {
		if b.isPasteChip(r) {
			sb.WriteByte(' ')
		} else {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// lineBounds returns the [start, end) rune indices of the logical line
// containing pos, where end is the index of '\n' or len(b.buf).
func (b *composerBuffer) lineBounds(pos int) (start, end int) {
	pos = max(0, min(pos, len(b.buf)))
	start = pos
	for start > 0 && b.buf[start-1] != '\n' {
		start--
	}
	end = pos
	for end < len(b.buf) && b.buf[end] != '\n' {
		end++
	}
	return start, end
}

// hasNewline reports whether the buffer contains any explicit newline rune.
func (b *composerBuffer) hasNewline() bool {
	return slices.Contains(b.buf, '\n')
}

// onFirstLogicalLine reports whether the cursor is on the first logical line
// (no explicit newline precedes the cursor).
func (b *composerBuffer) onFirstLogicalLine() bool {
	return !slices.Contains(b.buf[:b.cursor], '\n')
}

func formatChipLabel(chip pasteChip, fn func(id, lines int) string) string {
	if fn != nil {
		return fn(chip.id, chip.lines)
	}
	return fmt.Sprintf("[#%d +%d]", chip.id, chip.lines)
}

func normalizeNewlines(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func runeDisplayWidth(r rune) int {
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	default:
		return 1
	}
}
