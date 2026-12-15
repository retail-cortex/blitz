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

import "unicode"

// vimMode identifies the active editing mode of vimState.
type vimMode int

const (
	vimInsert vimMode = iota
	vimNormal
)

// vimOutcome reports how vimState processed a keyEvent.
type vimOutcome int

const (
	// vimUnhandled indicates the caller should apply default handling (e.g.
	// Ctrl shortcuts, Tab completion, history arrows, EOF).
	vimUnhandled vimOutcome = iota
	// vimHandled indicates vimState consumed the event.
	vimHandled
	// vimSubmit indicates Enter was pressed to submit the prompt.
	vimSubmit
)

// vimState implements modal Vim editing over a composerBuffer.
type vimState struct {
	mode    vimMode
	pending rune // pending two-key operator/motion: 'd', 'c', 'g', 'r'
}

// newVimState returns a vimState initialized in vimInsert mode.
func newVimState() *vimState {
	return &vimState{mode: vimInsert}
}

// Reset restores insert mode and clears any pending multi-key command.
func (v *vimState) Reset() {
	v.mode = vimInsert
	v.pending = 0
}

// Mode returns the current Vim mode (vimInsert or vimNormal).
func (v *vimState) Mode() vimMode {
	return v.mode
}

// Handle processes ev against buf according to the current Vim mode.
// Enter always submits; Shift+Enter / Ctrl+J always inserts a newline; Esc
// transitions vimInsert -> vimNormal and cancels pending operators in
// vimNormal without ever propagating for double-Esc clear/rewind.
func (v *vimState) Handle(ev keyEvent, buf *composerBuffer) vimOutcome {
	switch ev.kind {
	case keyEnter:
		v.pending = 0
		return vimSubmit
	case keyNewline:
		v.pending = 0
		buf.InsertNewline()
		return vimHandled
	}

	if v.mode == vimInsert {
		return v.handleInsert(ev, buf)
	}
	return v.handleNormal(ev, buf)
}

func (v *vimState) handleInsert(ev keyEvent, buf *composerBuffer) vimOutcome {
	switch ev.kind {
	case keyEsc:
		v.mode = vimNormal
		v.pending = 0
		start, _ := buf.lineBounds(buf.cursor)
		if buf.cursor > start {
			buf.cursor--
		}
		return vimHandled
	case keyRune:
		buf.InsertRune(ev.r)
		return vimHandled
	case keyBackspace:
		buf.Backspace()
		return vimHandled
	case keyDelete:
		buf.Delete()
		return vimHandled
	case keyAltBackspace:
		buf.DeleteWordLeft()
		return vimHandled
	case keyPaste:
		buf.InsertPaste(ev.text)
		return vimHandled
	default:
		return vimUnhandled
	}
}

func (v *vimState) handleNormal(ev keyEvent, buf *composerBuffer) vimOutcome {
	if ev.kind == keyEsc {
		v.pending = 0
		return vimHandled
	}

	if v.pending != 0 {
		return v.handlePending(ev, buf)
	}

	switch ev.kind {
	case keyLeft, keyBackspace:
		v.moveLeftOnLine(buf)
		return vimHandled
	case keyRight:
		v.moveRightOnLine(buf)
		return vimHandled
	case keyDelete:
		v.deleteCharUnderCursor(buf)
		return vimHandled
	case keyRune:
		return v.handleNormalRune(ev.r, buf)
	default:
		return vimUnhandled
	}
}

func (v *vimState) handlePending(ev keyEvent, buf *composerBuffer) vimOutcome {
	op := v.pending
	v.pending = 0

	if ev.kind == keyCtrl || ev.kind == keyEOF {
		return vimUnhandled
	}
	if ev.kind != keyRune {
		return vimHandled
	}
	r := ev.r

	switch op {
	case 'r':
		_, end := buf.lineBounds(buf.cursor)
		if buf.cursor < end {
			buf.replaceRuneAt(buf.cursor, r)
		}
	case 'g':
		if r == 'g' {
			buf.SetCursor(0)
			clampNormalCursor(buf)
		}
	case 'd':
		switch r {
		case 'd':
			deleteLine(buf)
		case 'w':
			deleteWordForward(buf)
		}
	case 'c':
		switch r {
		case 'c':
			changeLine(buf)
			v.mode = vimInsert
		case 'w':
			deleteWordForward(buf)
			v.mode = vimInsert
		}
	}
	return vimHandled
}

func (v *vimState) handleNormalRune(r rune, buf *composerBuffer) vimOutcome {
	switch r {
	case 'h':
		v.moveLeftOnLine(buf)
	case 'l':
		v.moveRightOnLine(buf)
	case 'j':
		buf.MoveDown()
		clampNormalCursor(buf)
	case 'k':
		buf.MoveUp()
		clampNormalCursor(buf)
	case 'w':
		moveVimWordForward(buf)
	case 'b':
		moveVimWordBackward(buf)
	case 'e':
		moveVimWordEnd(buf)
	case '0':
		buf.MoveLineStart()
	case '^':
		moveFirstNonBlank(buf)
	case '$':
		_, end := buf.lineBounds(buf.cursor)
		buf.cursor = end
		clampNormalCursor(buf)
	case 'G':
		moveLastLineStart(buf)
	case 'i':
		v.mode = vimInsert
	case 'a':
		_, end := buf.lineBounds(buf.cursor)
		if buf.cursor < end {
			buf.cursor++
		}
		v.mode = vimInsert
	case 'I':
		moveFirstNonBlank(buf)
		v.mode = vimInsert
	case 'A':
		buf.MoveLineEnd()
		v.mode = vimInsert
	case 'o':
		buf.MoveLineEnd()
		buf.InsertNewline()
		v.mode = vimInsert
	case 'O':
		start, _ := buf.lineBounds(buf.cursor)
		buf.SetCursor(start)
		buf.InsertNewline()
		buf.SetCursor(start)
		v.mode = vimInsert
	case 'x':
		v.deleteCharUnderCursor(buf)
	case 'D':
		_, end := buf.lineBounds(buf.cursor)
		if buf.cursor < end {
			buf.deleteRange(buf.cursor, end)
		}
		clampNormalCursor(buf)
	case 'C':
		_, end := buf.lineBounds(buf.cursor)
		if buf.cursor < end {
			buf.deleteRange(buf.cursor, end)
		}
		v.mode = vimInsert
	case 'u':
		buf.Undo()
		clampNormalCursor(buf)
	case 'd', 'c', 'g', 'r':
		v.pending = r
	}
	return vimHandled
}

func (v *vimState) moveLeftOnLine(buf *composerBuffer) {
	start, _ := buf.lineBounds(buf.cursor)
	if buf.cursor > start {
		buf.cursor--
	}
}

func (v *vimState) moveRightOnLine(buf *composerBuffer) {
	_, end := buf.lineBounds(buf.cursor)
	if buf.cursor+1 < end {
		buf.cursor++
	}
}

func (v *vimState) deleteCharUnderCursor(buf *composerBuffer) {
	_, end := buf.lineBounds(buf.cursor)
	if buf.cursor < end {
		buf.Delete()
	}
	clampNormalCursor(buf)
}

// clampNormalCursor ensures the cursor stays on a valid character of its
// current logical line in normal mode (or at lineStart if the line is empty).
func clampNormalCursor(buf *composerBuffer) {
	buf.cursor = max(0, min(buf.cursor, len(buf.buf)))
	start, end := buf.lineBounds(buf.cursor)
	if end == start {
		buf.cursor = start
		return
	}
	if buf.cursor >= end {
		buf.cursor = end - 1
	}
}

func moveFirstNonBlank(buf *composerBuffer) {
	start, end := buf.lineBounds(buf.cursor)
	pos := start
	for pos < end && (buf.buf[pos] == ' ' || buf.buf[pos] == '\t') {
		pos++
	}
	buf.cursor = pos
	clampNormalCursor(buf)
}

func moveLastLineStart(buf *composerBuffer) {
	if len(buf.buf) == 0 {
		buf.cursor = 0
		return
	}
	start, _ := buf.lineBounds(len(buf.buf))
	buf.cursor = start
	clampNormalCursor(buf)
}

func deleteLine(buf *composerBuffer) {
	start, end := buf.lineBounds(buf.cursor)
	switch {
	case start == 0 && end == len(buf.buf):
		buf.deleteRange(0, len(buf.buf))
	case end < len(buf.buf):
		// Remove line plus its trailing newline.
		buf.deleteRange(start, end+1)
	default:
		// Last line of a multi-line buffer: remove preceding newline and line.
		buf.deleteRange(start-1, end)
		newStart, _ := buf.lineBounds(buf.cursor)
		buf.cursor = newStart
	}
	clampNormalCursor(buf)
}

func changeLine(buf *composerBuffer) {
	start, end := buf.lineBounds(buf.cursor)
	if start < end {
		buf.deleteRange(start, end)
	}
	buf.cursor = start
}

type vimRuneKind int

const (
	vimClassSpace vimRuneKind = iota
	vimClassChip
	vimClassWord
	vimClassPunct
)

func classifyVimRune(buf *composerBuffer, pos int) vimRuneKind {
	r := buf.buf[pos]
	if buf.isPasteChip(r) {
		return vimClassChip
	}
	if unicode.IsSpace(r) {
		return vimClassSpace
	}
	if isWordRune(r) {
		return vimClassWord
	}
	return vimClassPunct
}

func deleteWordForward(buf *composerBuffer) {
	_, end := buf.lineBounds(buf.cursor)
	if buf.cursor >= end {
		return
	}
	delEnd := buf.cursor
	cls := classifyVimRune(buf, delEnd)
	switch cls {
	case vimClassChip:
		delEnd++
	case vimClassWord, vimClassPunct:
		for delEnd < end && classifyVimRune(buf, delEnd) == cls {
			delEnd++
		}
	}
	for delEnd < end && (buf.buf[delEnd] == ' ' || buf.buf[delEnd] == '\t') {
		delEnd++
	}
	buf.deleteRange(buf.cursor, delEnd)
	clampNormalCursor(buf)
}

func moveVimWordForward(buf *composerBuffer) {
	n := len(buf.buf)
	if n == 0 {
		return
	}
	pos := buf.cursor
	if pos < n {
		cls := classifyVimRune(buf, pos)
		switch cls {
		case vimClassChip:
			pos++
		case vimClassWord, vimClassPunct:
			for pos < n && classifyVimRune(buf, pos) == cls {
				pos++
			}
		}
		for pos < n && unicode.IsSpace(buf.buf[pos]) {
			pos++
		}
	}
	if pos >= n {
		pos = n - 1
	}
	buf.cursor = pos
	clampNormalCursor(buf)
}

func moveVimWordBackward(buf *composerBuffer) {
	if buf.cursor == 0 || len(buf.buf) == 0 {
		return
	}
	pos := buf.cursor - 1
	for pos > 0 && unicode.IsSpace(buf.buf[pos]) {
		pos--
	}
	cls := classifyVimRune(buf, pos)
	if cls == vimClassWord || cls == vimClassPunct {
		for pos > 0 && classifyVimRune(buf, pos-1) == cls {
			pos--
		}
	}
	buf.cursor = pos
	clampNormalCursor(buf)
}

func moveVimWordEnd(buf *composerBuffer) {
	n := len(buf.buf)
	if n == 0 {
		return
	}
	pos := buf.cursor
	if pos+1 >= n {
		clampNormalCursor(buf)
		return
	}
	pos++
	for pos < n && unicode.IsSpace(buf.buf[pos]) {
		pos++
	}
	if pos >= n {
		buf.cursor = n - 1
		clampNormalCursor(buf)
		return
	}
	cls := classifyVimRune(buf, pos)
	if cls == vimClassWord || cls == vimClassPunct {
		for pos+1 < n && classifyVimRune(buf, pos+1) == cls {
			pos++
		}
	}
	buf.cursor = pos
	clampNormalCursor(buf)
}
