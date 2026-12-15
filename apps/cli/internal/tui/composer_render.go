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
	"fmt"
	"io"
	"strings"

	"github.com/retail-cortex/blitz/pkg/i18n"
)

const (
	// maxCompletionMenuRows caps the visible completion candidates shown below
	// the composer frame.
	maxCompletionMenuRows = 8
	// defaultComposerWidth is used for soft wrapping when terminal width is unknown.
	defaultComposerWidth = 80
)

// composerChipLabel returns the localized display badge for a collapsed paste chip.
func composerChipLabel(id, lines int) string {
	return i18n.N("composer.pasted_chip", lines, "id", id)
}

// composerRenderState captures one frame of the inline multi-line composer.
type composerRenderState struct {
	prompt      string
	buf         *composerBuffer
	framed      bool
	vimNormal   bool
	ghost       string
	hint        string
	searching   bool
	searchQuery string
	searchMatch string
	searchFound bool
	menuItems   []string
	menuIdx     int
	menuTop     int
}

// composerRenderer draws the inline multi-line composer in normal terminal
// flow (never using an alternate screen buffer) and tracks rendered rows so
// subsequent frames erase and repaint cleanly.
type composerRenderer struct {
	out       io.Writer
	dumb      bool
	getSize   func() (width, height int)
	drawnRows int
	cursorRow int
	scrollTop int
	dumbShown bool
}

func newComposerRenderer(out io.Writer, dumb bool, getSize func() (int, int)) *composerRenderer {
	return &composerRenderer{
		out:     out,
		dumb:    dumb,
		getSize: getSize,
	}
}

func (r *composerRenderer) size() (width, height int) {
	if r.getSize != nil {
		return r.getSize()
	}
	return 0, 0
}

// contentWidth returns the soft-wrap width available to buffer content for the
// current terminal width and prompt.
func (r *composerRenderer) contentWidth(prompt string) int {
	termWidth, _ := r.size()
	cw, _, _ := composerContentWidth(termWidth, stringDisplayWidth(lastPromptLine(prompt)))
	return cw
}

// Render paints st to the terminal, erasing any previous frame first.
func (r *composerRenderer) Render(st composerRenderState) {
	if r.out == nil || st.buf == nil {
		return
	}
	if r.dumb {
		if !r.dumbShown {
			io.WriteString(r.out, st.prompt+string(st.buf.DisplayRunes(composerChipLabel)))
			r.dumbShown = true
		}
		return
	}

	termWidth, termHeight := r.size()
	promptLast := lastPromptLine(st.prompt)
	pWidth := stringDisplayWidth(promptLast)
	contentWidth, indent, promptOwn := composerContentWidth(termWidth, pWidth)
	layout := st.buf.DisplayLayout(contentWidth, composerChipLabel)

	showRules := st.framed && termWidth > 0 && (termHeight == 0 || termHeight >= 3)
	overhead := 0
	if showRules {
		overhead += 2
	}
	if promptOwn {
		overhead++
	}

	belowBudget := maxCompletionMenuRows + 1
	if termHeight > 0 {
		belowBudget = max(0, termHeight-overhead-1)
	}
	belowRows := renderBelowBox(st, termWidth, belowBudget)
	overhead += len(belowRows)

	maxBufRows := len(layout.lines)
	if termHeight > 0 {
		avail := max(1, termHeight-overhead)
		if avail < maxBufRows {
			maxBufRows = avail
		}
	}

	if layout.cursorRow < r.scrollTop {
		r.scrollTop = layout.cursorRow
	}
	if layout.cursorRow >= r.scrollTop+maxBufRows {
		r.scrollTop = layout.cursorRow - maxBufRows + 1
	}
	maxTop := max(0, len(layout.lines)-maxBufRows)
	r.scrollTop = max(0, min(r.scrollTop, maxTop))

	var rows []string
	if showRules {
		rows = append(rows, horizontalRule(termWidth, ""))
	}
	if promptOwn {
		rows = append(rows, clipDisplayANSI(promptLast, max(1, termWidth-1)))
	}

	indentStr := strings.Repeat(" ", indent)
	targetCursorRow := len(rows)
	targetCursorCol := indent

	endRow := min(len(layout.lines), r.scrollTop+maxBufRows)
	for i := r.scrollTop; i < endRow; i++ {
		prefix := indentStr
		if i == 0 && !promptOwn {
			prefix = promptLast
		}
		body := styleChips(layout.lines[i], st.buf)
		if i == layout.cursorRow {
			targetCursorRow = len(rows)
			targetCursorCol = indent + layout.cursorCol
			if ghost := formatGhostHint(st, termWidth, targetCursorCol); ghost != "" {
				body += ghost
			}
		}
		rows = append(rows, prefix+body)
	}

	if showRules {
		badge := ""
		if st.vimNormal {
			badge = i18n.T("composer.vim_normal")
		}
		rows = append(rows, horizontalRule(termWidth, badge))
	}
	rows = append(rows, belowRows...)

	if termHeight > 0 && len(rows) > termHeight {
		rows = rows[:termHeight]
		if targetCursorRow >= len(rows) {
			targetCursorRow = len(rows) - 1
		}
	}
	if len(rows) == 0 {
		return
	}

	var frame bytes.Buffer
	r.writeErase(&frame)
	for idx, row := range rows {
		if idx > 0 {
			frame.WriteString("\r\n")
		}
		frame.WriteString("\r\x1b[2K")
		frame.WriteString(row)
	}
	if up := (len(rows) - 1) - targetCursorRow; up > 0 {
		fmt.Fprintf(&frame, "\x1b[%dA", up)
	}
	frame.WriteByte('\r')
	if targetCursorCol > 0 {
		fmt.Fprintf(&frame, "\x1b[%dC", targetCursorCol)
	}
	_, _ = r.out.Write(frame.Bytes())
	r.drawnRows = len(rows)
	r.cursorRow = targetCursorRow
}

// Clear erases the currently drawn composer frame and resets cursor tracking.
func (r *composerRenderer) Clear() {
	if r.out == nil {
		return
	}
	if r.dumb {
		r.dumbShown = false
		return
	}
	if r.drawnRows == 0 {
		return
	}
	var frame bytes.Buffer
	r.writeErase(&frame)
	_, _ = r.out.Write(frame.Bytes())
	r.drawnRows = 0
	r.cursorRow = 0
	r.scrollTop = 0
}

// ClearScreen clears the terminal screen (Ctrl+L) before the next redraw.
func (r *composerRenderer) ClearScreen() {
	if r.out == nil || r.dumb {
		return
	}
	_, _ = io.WriteString(r.out, "\x1b[H\x1b[2J")
	r.drawnRows = 0
	r.cursorRow = 0
}

// Finish clears the temporary composer frame/menus and writes the clean final
// transcript line(s) for submission or interrupt.
func (r *composerRenderer) Finish(prompt, displayText, suffix string) {
	if r.out == nil {
		return
	}
	if r.dumb {
		if !r.dumbShown {
			io.WriteString(r.out, prompt+displayText+suffix+"\n")
		} else {
			io.WriteString(r.out, suffix+"\n")
		}
		r.dumbShown = false
		return
	}
	r.Clear()
	promptLast := lastPromptLine(prompt)
	lines := strings.Split(displayText, "\n")
	indent := strings.Repeat(" ", stringDisplayWidth(promptLast))
	var out bytes.Buffer
	for i, line := range lines {
		if i == 0 {
			out.WriteString(promptLast)
		} else {
			out.WriteByte('\n')
			out.WriteString(indent)
		}
		out.WriteString(line)
	}
	out.WriteString(suffix)
	out.WriteByte('\n')
	_, _ = r.out.Write(out.Bytes())
}

func (r *composerRenderer) writeErase(b *bytes.Buffer) {
	if r.drawnRows == 0 {
		return
	}
	if r.cursorRow > 0 {
		fmt.Fprintf(b, "\x1b[%dA", r.cursorRow)
	}
	b.WriteString("\r\x1b[J")
}

func formatGhostHint(st composerRenderState, termWidth, cursorCol int) string {
	if st.searching || len(st.menuItems) > 0 || !ColorOn() {
		return ""
	}
	text := st.ghost + st.hint
	if text == "" {
		return ""
	}
	if termWidth > 0 && cursorCol+stringDisplayWidth(text) >= termWidth {
		return ""
	}
	return Dim + text + Reset
}

func renderBelowBox(st composerRenderState, termWidth, budget int) []string {
	if budget <= 0 {
		return nil
	}
	maxCols := termWidth - 1
	if termWidth <= 0 {
		maxCols = defaultComposerWidth - 1
	}
	if st.searching {
		var label string
		if st.searchFound || st.searchQuery == "" {
			label = i18n.T("composer.reverse_search", "query", safe(st.searchQuery), "match", oneLine(st.searchMatch))
		} else {
			label = i18n.T("composer.search_not_found", "query", safe(st.searchQuery))
		}
		return []string{Dim + clipColumns(label, max(1, maxCols)) + Reset}
	}
	if len(st.menuItems) == 0 {
		return nil
	}

	itemBudget := min(maxCompletionMenuRows, budget)
	showHint := false
	if budget >= 2 && (len(st.menuItems) > 1) {
		if itemBudget == budget && len(st.menuItems) >= budget {
			itemBudget = max(1, budget-1)
		}
		if itemBudget+1 <= budget {
			showHint = true
		}
	}
	visibleCount := min(itemBudget, len(st.menuItems))
	top := st.menuTop
	if st.menuIdx < top {
		top = st.menuIdx
	}
	if st.menuIdx >= top+visibleCount {
		top = st.menuIdx - visibleCount + 1
	}
	top = max(0, min(top, max(0, len(st.menuItems)-visibleCount)))

	rows := make([]string, 0, visibleCount+1)
	itemWidth := max(1, maxCols-2)
	for i := top; i < top+visibleCount; i++ {
		text := clipColumns(oneLine(st.menuItems[i]), itemWidth)
		if i == st.menuIdx {
			rows = append(rows, Cyan+Bold+"❯ "+Reset+Cyan+text+Reset)
		} else {
			rows = append(rows, "  "+text)
		}
	}
	if showHint {
		hint := i18n.T("composer.menu_hint")
		if len(st.menuItems) > visibleCount {
			hint = fmt.Sprintf("%d/%d · %s", st.menuIdx+1, len(st.menuItems), hint)
		}
		rows = append(rows, "  "+Dim+clipColumns(hint, max(1, maxCols-2))+Reset)
	}
	return rows
}

func horizontalRule(width int, badge string) string {
	if width <= 0 {
		return ""
	}
	ch := "-"
	if ColorOn() {
		ch = "─"
	}
	if badge != "" {
		badgeW := stringDisplayWidth(badge)
		if width >= badgeW+6 {
			right := width - badgeW - 4
			rule := strings.Repeat(ch, 2) + " " + badge + " " + strings.Repeat(ch, right)
			return Dim + rule + Reset
		}
	}
	return Dim + strings.Repeat(ch, width) + Reset
}

func styleChips(line string, buf *composerBuffer) string {
	if !ColorOn() || buf == nil || len(buf.chips) == 0 {
		return line
	}
	out := line
	for _, chip := range buf.chips {
		label := composerChipLabel(chip.id, chip.lines)
		if strings.Contains(out, label) {
			out = strings.ReplaceAll(out, label, Cyan+label+Reset)
		}
	}
	return out
}

func composerContentWidth(termWidth, promptWidth int) (contentWidth, indent int, promptOnOwnLine bool) {
	if termWidth <= 0 {
		return defaultComposerWidth, promptWidth, false
	}
	if termWidth-promptWidth >= 8 {
		return termWidth - promptWidth, promptWidth, false
	}
	return max(2, termWidth), 0, true
}

func lastPromptLine(s string) string {
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

func stringDisplayWidth(s string) int {
	plain := ansiRE.ReplaceAllString(s, "")
	w := 0
	for _, r := range plain {
		w += runeDisplayWidth(r)
	}
	return w
}

func clipColumns(s string, maxCols int) string {
	if maxCols <= 0 {
		return ""
	}
	if stringDisplayWidth(s) <= maxCols {
		return s
	}
	if maxCols == 1 {
		return "…"
	}
	var sb strings.Builder
	cols := 0
	for _, r := range s {
		w := runeDisplayWidth(r)
		if cols+w > maxCols-1 {
			break
		}
		sb.WriteRune(r)
		cols += w
	}
	sb.WriteRune('…')
	return sb.String()
}

func clipDisplayANSI(s string, maxCols int) string {
	if stringDisplayWidth(s) <= maxCols {
		return s
	}
	return clipColumns(ansiRE.ReplaceAllString(s, ""), maxCols)
}
