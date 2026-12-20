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
	"strings"
	"time"
)

const (
	seqEnableBracketedPaste  = "\x1b[?2004h"
	seqDisableBracketedPaste = "\x1b[?2004l"
	seqEnableModifyOtherKeys = "\x1b[>4;1m"
	seqDisableModifyOtherKey = "\x1b[>4;0m"
)

type composerConfig struct {
	in            io.Reader
	out           io.Writer
	ready         func(time.Duration) (bool, error)
	enterRaw      func() error
	leaveRaw      func() error
	isTTY         func() bool
	getSize       func() (width, height int)
	getenv        func(string) string
	now           func() time.Time
	prompt        string
	prefill       string
	kind          readKind
	vim           bool
	bindings      KeyBindings
	promptKeys    PromptKeys
	completer     AutoCompleter
	suggest       suggester
	history       *historyStore
	searchHistory *historyStore
	onStart       func()
}

type composerResult struct {
	text        string
	action      action
	interrupted bool
	eof         bool
}

type searchState struct {
	active   bool
	query    []rune
	draft    string
	matchIdx int
	match    string
	found    bool
}

type completionMenu struct {
	open     bool
	items    []string
	suffixes []string
	selected int
	top      int
}

type composerSession struct {
	cfg           composerConfig
	dec           *keyDecoder
	buf           *composerBuffer
	vimState      *vimState
	renderer      *composerRenderer
	prompt        string
	kind          readKind
	vim           bool
	bindings      KeyBindings
	promptKeys    PromptKeys
	completer     AutoCompleter
	suggest       suggester
	history       *historyStore
	searchHistory *historyStore
	historyNav    bool
	now           func() time.Time
	lastEsc       time.Time
	search        searchState
	menu          completionMenu
}

func newComposerSession(cfg composerConfig) *composerSession {
	if cfg.getenv == nil {
		cfg.getenv = os.Getenv
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	dumb := isDumbTerm(cfg.getenv)
	buf := newComposerBuffer()
	if cfg.prefill != "" {
		buf.SetText(cfg.prefill)
		buf.undoStack = nil
	}
	if cfg.history != nil {
		cfg.history.ResetNav()
	}
	searchHist := cfg.searchHistory
	if searchHist == nil {
		searchHist = cfg.history
	}
	return &composerSession{
		cfg:           cfg,
		dec:           newKeyDecoder(cfg.in, cfg.ready),
		buf:           buf,
		vimState:      newVimState(),
		renderer:      newComposerRenderer(cfg.out, dumb, cfg.getSize),
		prompt:        cfg.prompt,
		kind:          cfg.kind,
		vim:           cfg.vim,
		bindings:      cfg.bindings,
		promptKeys:    cfg.promptKeys,
		completer:     cfg.completer,
		suggest:       cfg.suggest,
		history:       cfg.history,
		searchHistory: searchHist,
		now:           cfg.now,
	}
}

func (s *composerSession) run(ctx context.Context) (composerResult, error) {
	if err := ctx.Err(); err != nil {
		return composerResult{}, err
	}

	tty := s.cfg.isTTY != nil && s.cfg.isTTY()
	dumb := isDumbTerm(s.cfg.getenv)
	if tty && s.cfg.enterRaw != nil {
		if err := s.cfg.enterRaw(); err == nil && s.cfg.leaveRaw != nil {
			defer s.cfg.leaveRaw()
		}
	}
	if tty && !dumb && s.cfg.out != nil {
		_, _ = io.WriteString(s.cfg.out, seqEnableBracketedPaste)
		defer io.WriteString(s.cfg.out, seqDisableBracketedPaste)
		if supportsModifyOtherKeys(s.cfg.getenv) {
			_, _ = io.WriteString(s.cfg.out, seqEnableModifyOtherKeys)
			defer io.WriteString(s.cfg.out, seqDisableModifyOtherKey)
		}
	}

	var resizeCh <-chan os.Signal
	if tty && !dumb {
		var stopResize func()
		resizeCh, stopResize = watchResize()
		defer stopResize()
	}

	s.redraw()
	if s.cfg.onStart != nil {
		s.cfg.onStart()
	}

	for {
		if err := ctx.Err(); err != nil {
			s.renderer.Clear()
			return composerResult{}, err
		}
		if err := s.waitInput(ctx, resizeCh); err != nil {
			s.renderer.Clear()
			return composerResult{}, err
		}
		s.drainResize(resizeCh)

		ev, err := s.dec.Next()
		if err != nil {
			s.renderer.Clear()
			return composerResult{}, err
		}
		if err := ctx.Err(); err != nil {
			s.renderer.Clear()
			return composerResult{}, err
		}

		done, res := s.handleEvent(ev)
		if done {
			s.finish(res)
			return res, nil
		}
		s.redraw()
	}
}

func (s *composerSession) waitInput(ctx context.Context, resizeCh <-chan os.Signal) error {
	if s.cfg.ready == nil {
		return nil
	}
	for !s.dec.hasBuffered() {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.drainResize(resizeCh)
		ok, err := s.cfg.ready(pollInterval)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
	return nil
}

func (s *composerSession) drainResize(resizeCh <-chan os.Signal) {
	if resizeCh == nil {
		return
	}
	resized := false
	for {
		select {
		case _, ok := <-resizeCh:
			if !ok {
				return
			}
			resized = true
		default:
			if resized {
				s.redraw()
			}
			return
		}
	}
}

func (s *composerSession) finish(res composerResult) {
	switch {
	case res.interrupted:
		s.renderer.Finish(s.prompt, string(s.buf.DisplayRunes(composerChipLabel)), "^C")
	case res.eof, res.action == actionEditor, res.action == actionRewind:
		s.renderer.Clear()
	case s.kind == readSteer && res.text == "":
		s.renderer.Clear()
	default:
		display := res.text
		if res.text == s.buf.Expand() {
			display = string(s.buf.DisplayRunes(composerChipLabel))
		}
		s.renderer.Finish(s.prompt, display, "")
	}
}

func (s *composerSession) redraw() {
	ghost, hint := s.currentSuggestion()
	s.renderer.Render(composerRenderState{
		prompt:      s.prompt,
		buf:         s.buf,
		framed:      s.kind == readEntry,
		vimNormal:   s.vimEnabled() && s.vimState.Mode() == vimNormal,
		ghost:       ghost,
		hint:        hint,
		searching:   s.search.active,
		searchQuery: string(s.search.query),
		searchMatch: s.search.match,
		searchFound: s.search.found,
		menuItems:   s.menu.items,
		menuIdx:     s.menu.selected,
		menuTop:     s.menu.top,
	})
}

func (s *composerSession) currentSuggestion() (ghost, hint string) {
	if s.suggest == nil || s.search.active || s.menu.open {
		return "", ""
	}
	if s.kind != readEntry && s.kind != readContinue {
		return "", ""
	}
	if s.buf.Cursor() != s.buf.Len() {
		return "", ""
	}
	before := s.buf.PrefixBeforeCursor()
	if strings.ContainsRune(before, '\n') {
		return "", ""
	}
	return s.suggest.Suggest(before)
}

func (s *composerSession) vimEnabled() bool {
	return s.vim && (s.kind == readEntry || s.kind == readContinue)
}

func (s *composerSession) handleEvent(ev keyEvent) (bool, composerResult) {
	if ev.kind == keyEOF {
		return true, composerResult{eof: true}
	}
	if s.search.active {
		return s.handleSearchEvent(ev)
	}
	if ev.kind != keyEsc {
		s.lastEsc = time.Time{}
	}
	if s.menu.open {
		s.historyNav = false
		if consumed := s.handleMenuEvent(ev); consumed {
			return false, composerResult{}
		}
	}
	if !isHistoryNavEvent(ev) {
		s.historyNav = false
	}
	if ev.kind == keyCtrl && ev.r == 'c' {
		return true, composerResult{interrupted: true}
	}
	if done, res, consumed := s.handleBindings(ev); consumed {
		return done, res
	}
	if ev.kind == keyShiftTab {
		return false, composerResult{}
	}
	if s.vimEnabled() {
		switch s.vimState.Handle(ev, s.buf) {
		case vimSubmit:
			if s.kind == readEntry && s.vimState.Mode() == vimInsert && s.tryBackslashContinue() {
				return false, composerResult{}
			}
			return true, composerResult{text: s.buf.Expand()}
		case vimHandled:
			return false, composerResult{}
		}
	}

	switch ev.kind {
	case keyRune:
		s.buf.InsertRune(ev.r)
	case keyPaste:
		s.buf.InsertPaste(ev.text)
	case keyEnter:
		if s.kind == readEntry && s.tryBackslashContinue() {
			return false, composerResult{}
		}
		return true, composerResult{text: s.buf.Expand()}
	case keyNewline:
		if s.kind == readAsk {
			return true, composerResult{text: s.buf.Expand()}
		}
		s.buf.InsertNewline()
	case keyTab:
		s.handleTab()
	case keyBackspace:
		s.buf.Backspace()
	case keyDelete:
		s.buf.Delete()
	case keyAltBackspace:
		s.buf.DeleteWordLeft()
	case keyLeft:
		s.buf.MoveLeft()
	case keyRight:
		if !s.acceptGhost() {
			s.buf.MoveRight()
		}
	case keyWordLeft:
		s.buf.MoveWordLeft()
	case keyWordRight:
		s.buf.MoveWordRight()
	case keyHome:
		s.buf.MoveLineStart()
	case keyEnd:
		s.buf.MoveLineEnd()
	case keyUp:
		s.handleUp()
	case keyDown:
		s.handleDown()
	case keyEsc:
		return s.handleEsc()
	case keyCtrl:
		return s.handleCtrl(ev.r)
	}
	return false, composerResult{}
}

func (s *composerSession) handleBindings(ev keyEvent) (done bool, res composerResult, consumed bool) {
	r := eventBindingRune(ev)
	if r == 0 {
		return false, composerResult{}, false
	}
	if r == s.bindings.Editor {
		if s.kind == readAsk || s.kind == readContinue {
			return false, composerResult{}, false
		}
		return true, composerResult{action: actionEditor, text: s.buf.Expand()}, true
	}
	if r == s.bindings.CycleMode {
		if s.kind == readEntry && s.promptKeys.CycleMode != nil {
			if p := s.promptKeys.CycleMode(); p != "" {
				s.prompt = p
			}
		}
		return false, composerResult{}, true
	}
	if cmd, ok := s.bindings.Commands[r]; ok {
		if s.kind == readEntry && s.buf.Empty() {
			return true, composerResult{text: cmd}, true
		}
		return false, composerResult{}, true
	}
	return false, composerResult{}, false
}

func (s *composerSession) handleEsc() (bool, composerResult) {
	switch s.kind {
	case readAsk:
		return true, composerResult{interrupted: true}
	case readSteer:
		s.buf.Clear()
		return true, composerResult{text: ""}
	case readEntry, readContinue:
		now := s.now()
		if !s.lastEsc.IsZero() && now.Sub(s.lastEsc) < doubleEscWindow {
			s.lastEsc = time.Time{}
			if !s.buf.Empty() {
				s.buf.Clear()
				return false, composerResult{}
			}
			if s.kind == readEntry {
				return true, composerResult{action: actionRewind}
			}
			return false, composerResult{}
		}
		s.lastEsc = now
	}
	return false, composerResult{}
}

func (s *composerSession) handleCtrl(r rune) (bool, composerResult) {
	switch r {
	case 'd':
		if s.buf.Empty() {
			return true, composerResult{eof: true}
		}
		s.buf.Delete()
	case 'a':
		s.buf.MoveLineStart()
	case 'e':
		s.buf.MoveLineEnd()
	case 'b':
		s.buf.MoveLeft()
	case 'f':
		if !s.acceptGhost() {
			s.buf.MoveRight()
		}
	case 'p':
		s.handleUp()
	case 'n':
		s.handleDown()
	case 'k':
		s.buf.KillToEnd()
	case 'u':
		s.buf.KillToStart()
	case 'w':
		s.buf.DeleteWordLeft()
	case 'r':
		s.startSearch()
	case '_', 'z':
		s.buf.Undo()
	case 'l':
		s.renderer.ClearScreen()
	}
	return false, composerResult{}
}

func (s *composerSession) tryBackslashContinue() bool {
	if s.buf.Cursor() == 0 || s.buf.Cursor() != s.buf.Len() {
		return false
	}
	rs := s.buf.Runes()
	if rs[len(rs)-1] != '\\' || s.buf.IsChipAt(len(rs)-1) {
		return false
	}
	s.buf.Backspace()
	s.buf.InsertNewline()
	return true
}

func (s *composerSession) acceptGhost() bool {
	ghost, _ := s.currentSuggestion()
	if ghost == "" {
		return false
	}
	s.buf.ReplaceRange(s.buf.Cursor(), s.buf.Cursor(), ghost)
	return true
}

func isHistoryNavEvent(ev keyEvent) bool {
	if ev.kind == keyUp || ev.kind == keyDown {
		return true
	}
	return ev.kind == keyCtrl && (ev.r == 'p' || ev.r == 'n')
}

func (s *composerSession) handleUp() {
	if !(s.historyNav && s.buf.onFirstLogicalLine()) {
		cw := s.renderer.contentWidth(s.prompt)
		if s.buf.MoveUpVisual(cw, composerChipLabel) {
			s.historyNav = false
			return
		}
	}
	if s.history == nil {
		return
	}
	if entry, ok := s.history.Prev(s.buf.Expand()); ok {
		s.buf.SetText(entry)
		_, firstEnd := s.buf.lineBounds(0)
		s.buf.SetCursor(firstEnd)
		if s.vimEnabled() && s.vimState.Mode() == vimNormal {
			clampNormalCursor(s.buf)
		}
		s.historyNav = true
	}
}

func (s *composerSession) handleDown() {
	if !(s.historyNav && !s.buf.hasNewline()) {
		cw := s.renderer.contentWidth(s.prompt)
		if s.buf.MoveDownVisual(cw, composerChipLabel) {
			s.historyNav = false
			return
		}
	}
	if s.history == nil {
		return
	}
	if entry, ok := s.history.Next(); ok {
		s.buf.SetText(entry)
		if s.vimEnabled() && s.vimState.Mode() == vimNormal {
			clampNormalCursor(s.buf)
		}
		s.historyNav = s.history.Browsing()
	}
}

func eventBindingRune(ev keyEvent) rune {
	switch ev.kind {
	case keyShiftTab:
		return keyBindShiftTab
	case keyCtrl:
		return ev.ctrlRune()
	default:
		return 0
	}
}

func isDumbTerm(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	return strings.EqualFold(strings.TrimSpace(getenv("TERM")), "dumb")
}

// supportsModifyOtherKeys reports whether the terminal supports xterm
// modifyOtherKeys level 1 (\x1b[>4;1m) for Shift+Enter / Option+Enter.
func supportsModifyOtherKeys(getenv func(string) string) bool {
	if getenv == nil {
		getenv = os.Getenv
	}
	termName := strings.ToLower(strings.TrimSpace(getenv("TERM")))
	if termName == "dumb" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(getenv("TERM_PROGRAM"))) {
	case "ghostty", "iterm.app", "wezterm", "kitty", "alacritty", "vscode":
		return true
	}
	switch termName {
	case "xterm-256color", "xterm-kitty", "xterm-ghostty", "alacritty", "wezterm":
		return true
	}
	return false
}
