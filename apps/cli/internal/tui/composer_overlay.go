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

import "strings"

func (s *composerSession) handleTab() {
	if s.completer == nil || (s.kind != readEntry && s.kind != readContinue) {
		return
	}
	before := s.buf.PrefixBeforeCursor()
	beforeRunes := []rune(before)
	cands, prefixLen := s.completer.Do(beforeRunes, len(beforeRunes))
	if len(cands) == 0 {
		if s.suggest != nil && s.buf.Cursor() == s.buf.Len() && !strings.ContainsRune(before, '\n') {
			if fixed, ok := s.suggest.Fuzzy(before); ok {
				s.buf.SetText(fixed)
			}
		}
		return
	}
	if len(cands) == 1 {
		s.buf.ReplaceRange(s.buf.Cursor(), s.buf.Cursor(), string(cands[0]))
		return
	}
	common := string(cands[0])
	for _, c := range cands[1:] {
		common = commonPrefix(common, string(c))
	}
	if common != "" {
		s.buf.ReplaceRange(s.buf.Cursor(), s.buf.Cursor(), common)
		return
	}

	prefixStart := max(0, len(beforeRunes)-prefixLen)
	prefix := string(beforeRunes[prefixStart:])
	items := make([]string, len(cands))
	suffixes := make([]string, len(cands))
	for i, c := range cands {
		suf := string(c)
		suffixes[i] = suf
		items[i] = strings.TrimRight(prefix+suf, " ")
	}
	s.menu = completionMenu{
		open:     true,
		items:    items,
		suffixes: suffixes,
	}
}

func (s *composerSession) handleMenuEvent(ev keyEvent) bool {
	switch ev.kind {
	case keyTab:
		if len(s.menu.items) > 0 {
			s.menu.selected = (s.menu.selected + 1) % len(s.menu.items)
			s.scrollMenu()
		}
		return true
	case keyDown:
		s.moveMenu(1)
		return true
	case keyUp:
		s.moveMenu(-1)
		return true
	case keyEnter:
		if s.menu.selected >= 0 && s.menu.selected < len(s.menu.suffixes) {
			suf := s.menu.suffixes[s.menu.selected]
			s.closeMenu()
			s.buf.ReplaceRange(s.buf.Cursor(), s.buf.Cursor(), suf)
		} else {
			s.closeMenu()
		}
		return true
	case keyEsc:
		s.closeMenu()
		return true
	default:
		s.closeMenu()
		return false
	}
}

func (s *composerSession) moveMenu(delta int) {
	if len(s.menu.items) == 0 {
		return
	}
	s.menu.selected = max(0, min(s.menu.selected+delta, len(s.menu.items)-1))
	s.scrollMenu()
}

func (s *composerSession) scrollMenu() {
	if s.menu.selected < s.menu.top {
		s.menu.top = s.menu.selected
	}
	if s.menu.selected >= s.menu.top+maxCompletionMenuRows {
		s.menu.top = s.menu.selected - maxCompletionMenuRows + 1
	}
}

func (s *composerSession) closeMenu() {
	s.menu = completionMenu{}
}

func (s *composerSession) startSearch() {
	if s.searchHistory == nil {
		return
	}
	s.historyNav = false
	s.closeMenu()
	s.search = searchState{
		active:   true,
		draft:    s.buf.Expand(),
		matchIdx: s.searchHistory.Len(),
	}
	s.runSearchFrom(s.searchHistory.Len() - 1)
}

func (s *composerSession) runSearchFrom(startIdx int) {
	idx, entry, ok := s.searchHistory.Search(string(s.search.query), startIdx)
	if ok {
		s.search.matchIdx = idx
		s.search.match = entry
		s.search.found = true
		s.buf.SetText(entry)
		return
	}
	s.search.found = false
	s.search.match = ""
}

func (s *composerSession) cancelSearch() {
	draft := s.search.draft
	s.search = searchState{}
	s.buf.SetText(draft)
}

func (s *composerSession) handleSearchEvent(ev keyEvent) (bool, composerResult) {
	switch ev.kind {
	case keyCtrl:
		return s.handleSearchCtrl(ev.r)
	case keyEsc:
		s.cancelSearch()
	case keyEnter:
		if s.search.found {
			match := s.search.match
			s.search = searchState{}
			s.buf.SetText(match)
			return true, composerResult{text: s.buf.Expand()}
		}
		s.cancelSearch()
	case keyLeft, keyRight, keyHome, keyEnd, keyTab:
		if s.search.found {
			s.buf.SetText(s.search.match)
		} else {
			s.buf.SetText(s.search.draft)
		}
		s.search = searchState{}
	case keyBackspace:
		if len(s.search.query) > 0 {
			s.search.query = s.search.query[:len(s.search.query)-1]
			s.runSearchFrom(s.searchHistory.Len() - 1)
		}
	case keyRune:
		s.search.query = append(s.search.query, ev.r)
		s.runSearchFrom(s.searchHistory.Len() - 1)
	}
	return false, composerResult{}
}

func (s *composerSession) handleSearchCtrl(r rune) (bool, composerResult) {
	switch r {
	case 'c':
		s.search = searchState{}
		return true, composerResult{interrupted: true}
	case 'r':
		if s.search.matchIdx > 0 {
			if idx, entry, ok := s.searchHistory.Search(string(s.search.query), s.search.matchIdx-1); ok {
				s.search.matchIdx = idx
				s.search.match = entry
				s.search.found = true
				s.buf.SetText(entry)
			}
		}
	case 'g':
		s.cancelSearch()
	}
	return false, composerResult{}
}
