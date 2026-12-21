// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"sync"

	"fyne.io/systray"
	"github.com/retail-cortex/blitz/apps/tray/internal/tray"
)

// submenu draws entries (tray.MCPEntries, a workspace's, a run's) under
// a menu item, again only when they change: the old items go, the new
// ones come (their icons as characters, tray.Label), each click calling
// click with its action.
type submenu struct {
	parent *systray.MenuItem
	mu     sync.Mutex
	key    string
	items  []*systray.MenuItem
	done   chan struct{} // closed when the items go, ending their clicks' goroutines
	// The parent's title as last set (setTitle; slots set it).
	title string
}

// setTitle sets the parent's title, unless it's what's shown.
func (m *submenu) setTitle(title string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.title != title {
		m.title = title
		m.parent.SetTitle(title)
	}
}

// show draws entries, unless they're what's drawn.
func (m *submenu) show(entries []tray.Entry, click func(tray.Action)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := tray.Key(entries)
	if k == m.key {
		return
	}
	m.key = k
	if m.done != nil {
		close(m.done)
	}
	for i := len(m.items) - 1; i >= 0; i-- { // a submenu's items before it
		m.items[i].Remove()
	}
	m.items, m.done = nil, make(chan struct{})
	m.add(m.parent, entries, click)
}

// add draws entries under parent, and their own under each.
func (m *submenu) add(parent *systray.MenuItem, entries []tray.Entry, click func(tray.Action)) {
	for _, e := range entries {
		var mi *systray.MenuItem
		if e.Checkbox {
			mi = parent.AddSubMenuItemCheckbox(tray.Label(e), "", e.Checked)
		} else {
			mi = parent.AddSubMenuItem(tray.Label(e), "")
		}
		if e.Disabled {
			mi.Disable()
		}
		m.items = append(m.items, mi)
		if len(e.Children) > 0 {
			m.add(mi, e.Children, click)
			continue
		}
		if e.Action.Kind == tray.NoAction {
			continue
		}
		go func(clicked chan struct{}, done chan struct{}, a tray.Action) {
			for {
				select {
				case <-clicked:
					click(a)
				case <-done:
					return
				}
			}
		}(mi.ClickedCh, m.done, e.Action)
	}
}

// slots are top-level items kept for entries that come and go, the runs
// going on and the workspaces (a menu's items can't be put in its middle
// later): each shows an entry (its title and submenu) or is hidden.
type slots struct{ items []*submenu }

// newSlots adds n hidden items where the menu is being built.
func newSlots(n int) *slots {
	s := &slots{}
	for range n {
		mi := systray.AddMenuItem("", "")
		mi.Hide()
		s.items = append(s.items, &submenu{parent: mi})
	}
	return s
}

// show shows the first entries in the slots (as many as there are) and
// hides the rest.
func (s *slots) show(entries []tray.Entry, click func(tray.Action)) {
	for i, sm := range s.items {
		if i >= len(entries) {
			sm.parent.Hide()
			continue
		}
		e := entries[i]
		sm.setTitle(tray.Label(e))
		sm.parent.Show()
		sm.show(e.Children, click)
	}
}
