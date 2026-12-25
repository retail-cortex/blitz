// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pagehost

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrefsDefaults(t *testing.T) {
	s := NewPrefsStore(filepath.Join(t.TempDir(), "blitz", "desktop.json"))
	p, err := s.Load()
	require.NoError(t, err, "defaults %+v", p)
	require.Equal(t, "system", p.Theme)
	require.Equal(t, "comfortable", p.Density)
	require.Equal(t, "full", p.Width)
	require.Equal(t, "full", p.DocWidth)
	require.Equal(t, 100, p.EditorZoom)
	require.Equal(t, "on", p.Notifications)
	require.Equal(t, "pinned", p.Composer)
	require.Equal(t, "on", p.GPU)
	require.Equal(t, "auto", p.Updates)
	require.Equal(t, "blitz", p.LightTheme)
	require.Equal(t, "blitz", p.DarkTheme)
	require.False(t, p.ExpandTools)
	require.Len(t, p.Workspaces, 0)
	// The Files tree's own (FIL-47, FIL-48, FIL-75).
	require.Equal(t, "folders", p.FilesSort)
	require.Equal(t, "on", p.FilesCompact)
	require.Equal(t, "on", p.FilesFollow)
	require.False(t, p.FilesNest)
	require.Equal(t, []string{"files", "content", "chat"}, p.PaneOrder)
	for name, tc := range map[string]struct{ sort, compact, follow, wantSort, wantCompact, wantFollow string }{
		"chosen":  {"type", "off", "off", "type", "off", "off"},
		"mixed":   {"mixed", "on", "on", "mixed", "on", "on"},
		"unknown": {"size", "maybe", "", "folders", "on", "on"},
	} {
		t.Run(name, func(t *testing.T) {
			q := Prefs{FilesSort: tc.sort, FilesCompact: tc.compact, FilesFollow: tc.follow}
			q.normalize()
			require.Equal(t, []string{tc.wantSort, tc.wantCompact, tc.wantFollow}, []string{q.FilesSort, q.FilesCompact, q.FilesFollow})
		})
	}
}

func TestPrefsRoundTripAndNormalization(t *testing.T) {
	s := NewPrefsStore(filepath.Join(t.TempDir(), "blitz", "desktop.json"))
	a, b := t.TempDir(), t.TempDir()
	p := Prefs{
		Theme: "dark", Composer: "panel", Advanced: true, ExpandTools: true,
		Workspaces: []WorkspacePrefs{
			{Dir: a + "/", Name: "  Shop  ", Color: "teal", Open: true},
			{Dir: b, Description: "old", Open: false},
			{Dir: a, Open: true},              // the same directory again
			{Dir: "relative/dir", Open: true}, // not a directory the service can open
		},
		Active: b, // closed: can't be active
		Files:  true, ShowHidden: true, ChatWidth: -3, FilesWidth: 99999,
		DocWidth: "readable", EditorZoom: 125, GPU: "off",
		LightTheme: "one-light", DarkTheme: "one-dark-pro",
		TerminalFont: " JetBrainsMono Nerd Font ", TerminalFontSize: 15,
	}
	saved, err := s.Save(p)
	require.NoError(t, err)
	require.Len(t, saved.Workspaces, 2)
	require.Equal(t, a, saved.Workspaces[0].Dir)
	require.Equal(t, "Shop", saved.Workspaces[0].Name)
	require.Equal(t, a, saved.Active)
	require.True(t, saved.Files)
	require.Equal(t, "panel", saved.Composer)
	require.True(t, saved.Advanced)
	require.True(t, saved.ExpandTools)
	require.True(t, saved.ShowHidden)
	require.Equal(t, 0, saved.ChatWidth)
	require.Equal(t, 0, saved.FilesWidth)
	require.Equal(t, "readable", saved.DocWidth)
	require.Equal(t, 125, saved.EditorZoom)
	require.Equal(t, "off", saved.GPU)
	require.Equal(t, "one-light", saved.LightTheme)
	require.Equal(t, "one-dark-pro", saved.DarkTheme)
	require.Equal(t, "JetBrainsMono Nerd Font", saved.TerminalFont)
	require.Equal(t, 15, saved.TerminalFontSize)

	p.DocWidth, p.EditorZoom = "huge", 900
	p.TerminalFont, p.TerminalFontSize = strings.Repeat("x", 201), 99
	p.VoiceMic = strings.Repeat("m", 201)
	p.LightTheme, p.DarkTheme = "one-dark-pro", "solarized" // not for light; unknown
	odd, err := s.Save(p)
	require.NoError(t, err)
	require.Equal(t, "full", odd.DocWidth)
	require.Equal(t, 100, odd.EditorZoom)
	require.Empty(t, odd.TerminalFont, "a name too long is dropped")
	require.Empty(t, odd.VoiceMic, "a microphone's ID too long is dropped")
	require.Equal(t, 13, odd.TerminalFontSize)
	require.Equal(t, "blitz", odd.LightTheme)
	require.Equal(t, "blitz", odd.DarkTheme)

	info, err := os.Stat(s.path)
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
	got, err := s.Load()
	require.NoError(t, err)
	require.Equal(t, "dark", got.Theme)
	require.Len(t, got.Workspaces, 2)
	require.Equal(t, "old", got.Workspaces[1].Description)
	require.False(t, got.Workspaces[1].Open)
}

// The page reads workspaces as a list: with none it must be [], not null
// (a first start crashed the page when the service came up).
func TestPrefsSendAnEmptyListNotNull(t *testing.T) {
	s := NewPrefsStore(filepath.Join(t.TempDir(), "desktop.json"))
	p, err := s.Load()
	require.NoError(t, err)
	data, _ := json.Marshal(p)
	require.Contains(t, string(data), `"workspaces":[]`, "defaults encode as %s", data)
	saved, _ := s.Save(Prefs{})
	data, _ = json.Marshal(saved)
	require.Contains(t, string(data), `"workspaces":[]`, "saved encode as %s", data)
}

func TestPrefsKeepOpenWorkspacesFirstAndBoundRecent(t *testing.T) {
	var p Prefs
	for i := range maxRecent + 5 {
		p.Workspaces = append(p.Workspaces, WorkspacePrefs{Dir: filepath.Join("/w", string(rune('a'+i)))})
	}
	p.Workspaces = append(p.Workspaces, WorkspacePrefs{Dir: "/open", Open: true})
	p.Theme = "sepia"
	p.normalize()
	require.Equal(t, "/open", p.Workspaces[0].Dir, "%d workspaces, first %s, theme %s, active %s", len(p.Workspaces), p.Workspaces[0].Dir, p.Theme, p.Active)
	require.Len(t, p.Workspaces, maxRecent+1, "%d workspaces, first %s, theme %s, active %s", len(p.Workspaces), p.Workspaces[0].Dir, p.Theme, p.Active)
	require.Equal(t, "system", p.Theme, "%d workspaces, first %s, theme %s, active %s", len(p.Workspaces), p.Workspaces[0].Dir, p.Theme, p.Active)
	require.Equal(t, "/open", p.Active, "%d workspaces, first %s, theme %s, active %s", len(p.Workspaces), p.Workspaces[0].Dir, p.Theme, p.Active)
}

// Each theme's Markdown CSS is kept as written, up to the cap, and never
// cut inside a character.
func TestPrefsMarkdownCSS(t *testing.T) {
	cases := []struct {
		name, in string
		want     int
	}{
		{"empty", "", 0},
		{"short", ".markdown { --doc-accent: teal; }", 33},
		{"at the cap", strings.Repeat("a", maxMarkdownCSS), maxMarkdownCSS},
		{"over the cap", strings.Repeat("a", maxMarkdownCSS+10), maxMarkdownCSS},
		{"a character across the cap", strings.Repeat("a", maxMarkdownCSS-1) + "é", maxMarkdownCSS - 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := Prefs{MarkdownCSSLight: c.in, MarkdownCSSDark: c.in}
			p.normalize()
			assert.Len(t, p.MarkdownCSSLight, c.want)
			assert.Len(t, p.MarkdownCSSDark, c.want)
			assert.True(t, utf8.ValidString(p.MarkdownCSSLight))
		})
	}
}

func TestDamagedPrefsAreSetAside(t *testing.T) {
	dir := t.TempDir()
	s := NewPrefsStore(filepath.Join(dir, "desktop.json"))
	os.WriteFile(s.path, []byte("{nope"), 0o600)
	p, err := s.Load()
	require.Error(t, err, "%+v", p)
	require.Contains(t, err.Error(), "set aside", "%+v %v", p, err)
	require.Equal(t, "system", p.Theme, "%+v %v", p, err)
	_, err = os.Stat(s.path + ".damaged")
	assert.NoError(t, err, "the damaged file wasn't kept")
	_, err = s.Load()
	assert.NoError(t, err, "after setting it aside")
}

// A damaged file that can't be set aside says so.
func TestDamagedPrefsNotSetAside(t *testing.T) {
	dir := t.TempDir()
	s := NewPrefsStore(filepath.Join(dir, "desktop.json"))
	require.NoError(t, os.WriteFile(s.path, []byte("{not json"), 0o600))
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	p, err := s.Load()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "couldn't be set aside")
	assert.ErrorIs(t, err, fs.ErrPermission)
	assert.Equal(t, "system", p.Theme, "the defaults")
}

// The themes the preferences keep are those the page offers.
func TestThemesMatchThePage(t *testing.T) {
	raw, err := os.ReadFile("../webui/src/themes.ts")
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"lightThemes", lightThemes},
		{"darkThemes", darkThemes},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := regexp.MustCompile(`(?s)export const ` + tc.name + ` = \[(.*?)\] as const`).FindSubmatch(raw)
			require.NotNil(t, list, "themes.ts has no %s", tc.name)
			var ids []string
			for _, m := range regexp.MustCompile(`id: "([^"]+)"`).FindAllSubmatch(list[1], -1) {
				ids = append(ids, string(m[1]))
			}
			assert.Equal(t, tc.want, ids)
		})
	}
}

// Preferences that can't be written say so.
func TestPrefsUnwritable(t *testing.T) {
	dir := t.TempDir()
	s := &PrefsStore{path: filepath.Join(dir, "desktop.json")}
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err := s.Save(Prefs{})
	assert.Error(t, err)
}

// TestPrefsPaneOrder verifies horizontal frame arrangement defaults, round-trip
// persistence across all 6 valid permutations, and malformed input recovery
// (Implements: DESK-14).
func TestPrefsPaneOrder(t *testing.T) {
	t.Parallel()
	valid := []struct {
		name  string
		order []string
	}{
		{"files-content-chat", []string{"files", "content", "chat"}},
		{"files-chat-content", []string{"files", "chat", "content"}},
		{"content-files-chat", []string{"content", "files", "chat"}},
		{"content-chat-files", []string{"content", "chat", "files"}},
		{"chat-files-content", []string{"chat", "files", "content"}},
		{"chat-content-files", []string{"chat", "content", "files"}},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			s := NewPrefsStore(filepath.Join(t.TempDir(), "desktop.json"))
			saved, err := s.Save(Prefs{PaneOrder: tc.order})
			require.NoError(t, err)
			assert.Equal(t, tc.order, saved.PaneOrder)
			loaded, err := s.Load()
			require.NoError(t, err)
			assert.Equal(t, tc.order, loaded.PaneOrder)
		})
	}

	invalid := []struct {
		name string
		in   []string
	}{
		{"nil", nil},
		{"empty", []string{}},
		{"too short", []string{"files", "content"}},
		{"too long", []string{"files", "content", "chat", "extra"}},
		{"duplicates", []string{"files", "files", "chat"}},
		{"unknown id", []string{"files", "editor", "chat"}},
	}
	wantDefault := []string{"files", "content", "chat"}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			s := NewPrefsStore(filepath.Join(t.TempDir(), "desktop.json"))
			saved, err := s.Save(Prefs{PaneOrder: tc.in})
			require.NoError(t, err)
			assert.Equal(t, wantDefault, saved.PaneOrder)
			loaded, err := s.Load()
			require.NoError(t, err)
			assert.Equal(t, wantDefault, loaded.PaneOrder)
			data, err := json.Marshal(loaded)
			require.NoError(t, err)
			assert.Contains(t, string(data), `"pane_order":["files","content","chat"]`)
		})
	}

	t.Run("returns fresh copy", func(t *testing.T) {
		t.Parallel()
		p := Defaults()
		p.PaneOrder[0] = "mutated"
		assert.Equal(t, wantDefault, Defaults().PaneOrder)
	})
}
