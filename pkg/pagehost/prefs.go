// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pagehost

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

// Prefs are the window's own settings, kept in ~/.blitz/desktop.json:
// how it looks, and the workspaces it knows with the names and colours
// the user gave them. Everything else belongs to the service.
type Prefs struct {
	// Theme is "system" (the default), "light" or "dark".
	Theme string `json:"theme"`
	// Workspaces are every workspace the window has opened, open ones in
	// tab order, then closed ones (most recent first) for reopening.
	Workspaces []WorkspacePrefs `json:"workspaces"`
	// Active is the directory of the workspace in view.
	Active string `json:"active,omitempty"`
	// ShowThoughts shows the model's thinking, collapsed.
	ShowThoughts bool `json:"show_thoughts"`
	// ExpandTools expands tool call groups while tools are running (false by default).
	ExpandTools bool `json:"expand_tools"`
	// Density is "comfortable" (the default) or "compact".
	Density string `json:"density"`
	// Composer is where the chat input sits: "pinned" (the default, across
	// the window's foot) or "panel" (under the conversation).
	Composer string `json:"composer"`
	// Notifications is "on" (the default: when the agent finishes or waits
	// while the window is elsewhere) or "off".
	Notifications string `json:"notifications"`
	// Language is the window's language: "system" (the default) or a
	// catalog's tag such as "fr-CA".
	Language string `json:"language"`
	// Files shows the Files shelf beside the conversation.
	Files bool `json:"files"`
	// ShowHidden lists hidden files in the shelf: dotfiles, files git
	// ignores, and the agent's blocked paths.
	ShowHidden bool `json:"show_hidden"`
	// ChatWidth is the chat panel's width in pixels (0: a third of the
	// window).
	ChatWidth int `json:"chat_width,omitempty"`
	// FilesWidth is the Files shelf's width in pixels (0: its default).
	FilesWidth int `json:"files_width,omitempty"`
	// FilesSort is how the tree orders a folder: "folders" (the default:
	// folders first), "mixed" or "type" (by extension) (FIL-48).
	FilesSort string `json:"files_sort"`
	// FilesNest nests related files (tests, lock files) under the file
	// they belong to (FIL-48).
	FilesNest bool `json:"files_nest"`
	// FilesCompact is "on" (the default: single-child folder chains on one
	// row) or "off" (FIL-47).
	FilesCompact string `json:"files_compact"`
	// FilesFollow is "on" (the default: the tree shows the open tab's
	// file) or "off" (FIL-75).
	FilesFollow string `json:"files_follow"`
	// Width is how wide the conversation runs: "full" (the default, the
	// whole panel) or "readable" (a column of about 860 px).
	Width string `json:"width"`
	// DocWidth is how wide a document (Markdown in Preview and Visual)
	// runs: "full" (the default, the whole editor) or "readable" (a
	// column).
	DocWidth string `json:"doc_width"`
	// EditorZoom is the editor's and documents' zoom, in percent (50–200;
	// 100 by default).
	EditorZoom int `json:"editor_zoom"`
	// TaskContinue means a background task that ends while nothing runs starts
	// a turn about it.
	TaskContinue bool `json:"task_continue"`
	// Advanced shows the advanced settings throughout the window; off (the
	// default) it shows what a newcomer needs.
	Advanced bool `json:"advanced"`
	// Transparency is "on" (the default: glass surfaces, in Blitz's own
	// themes) or "off".
	Transparency string `json:"transparency"`
	// LightTheme and DarkTheme are the colour themes for light and for
	// dark: "blitz" (the default), or "one-light" and "one-dark-pro"
	// (the page's themes.ts).
	LightTheme string `json:"light_theme"`
	DarkTheme  string `json:"dark_theme"`
	// GPU is "on" (the default: on Linux the window draws with the
	// graphics card where it can) or "off" (in software); read as the app
	// starts (gpu.go).
	GPU string `json:"gpu"`
	// Updates is "auto" (the default: the app looks for a release when it
	// opens, every five days at most, and downloads it, ready to restart)
	// or "off".
	Updates string `json:"updates"`
	// MarkdownCSSLight and MarkdownCSSDark are the user's CSS for Markdown
	// previews in each theme, over the defaults (at most maxMarkdownCSS
	// bytes each).
	MarkdownCSSLight string `json:"markdown_css_light,omitempty"`
	MarkdownCSSDark  string `json:"markdown_css_dark,omitempty"`
	// TerminalFont is the terminal's font family ("" for the bundled
	// MesloLGS Nerd Font Mono), and TerminalFontSize its size in pixels
	// (8–32; 13 by default) (spec_062_terminal TRM-25).
	TerminalFont     string `json:"terminal_font,omitempty"`
	TerminalFontSize int    `json:"terminal_font_size"`
	// VoiceMic is the microphone voice uses, by the browser's device ID
	// ("" for the system's): one computer's, so the window's, not the
	// settings file's (spec_063_voice VOX-04).
	VoiceMic string `json:"voice_mic,omitempty"`
	// PaneOrder is the horizontal left-to-right order of the three top-level
	// workspace frames ("files", "content", "chat") (Implements: DESK-14).
	PaneOrder []string `json:"pane_order"`
}

// maxFontName caps the terminal font's name.
const maxFontName = 200

// maxMarkdownCSS caps each theme's Markdown CSS: a stylesheet, not a
// place to keep files.
const maxMarkdownCSS = 64 << 10

// WorkspacePrefs is a workspace as the window shows it.
type WorkspacePrefs struct {
	Dir         string `json:"dir"`
	Name        string `json:"name,omitempty"` // "" shows the directory's name
	Description string `json:"description,omitempty"`
	Color       string `json:"color,omitempty"` // one of the palette's names
	Open        bool   `json:"open"`
	// WorkersSeen is when (Unix milliseconds) the workspace's Workers view
	// was last shown: failed runs since are badged.
	WorkersSeen int64 `json:"workers_seen,omitempty"`
}

// languageTag is what the language setting may hold.
var languageTag = regexp.MustCompile(`^(system|[A-Za-z]{2,3}(-[A-Za-z0-9]+)*)$`)

// maxRecent bounds the closed workspaces remembered.
const maxRecent = 20

// lightThemes and darkThemes are the colour themes' IDs, as
// pkg/webui/src/themes.ts lists them (a test holds them equal): another
// is reset to "blitz".
var (
	lightThemes = []string{"blitz", "one-light"}
	darkThemes  = []string{"blitz", "one-dark-pro"}
	// defaultPaneOrder is the default horizontal left-to-right frame order (Implements: DESK-14).
	defaultPaneOrder = []string{"files", "content", "chat"}
)

// normalizePaneOrder returns a fresh 3-element permutation of
// {"files", "content", "chat"}, resetting invalid values to defaultPaneOrder
// (Implements: DESK-14).
func normalizePaneOrder(in []string) []string {
	if len(in) != len(defaultPaneOrder) {
		return slices.Clone(defaultPaneOrder)
	}
	var hasFiles, hasContent, hasChat bool
	for _, pane := range in {
		switch pane {
		case "files":
			hasFiles = true
		case "content":
			hasContent = true
		case "chat":
			hasChat = true
		default:
			return slices.Clone(defaultPaneOrder)
		}
	}
	if !hasFiles || !hasContent || !hasChat {
		return slices.Clone(defaultPaneOrder)
	}
	return slices.Clone(in)
}

// normalizeChoice resets *v to def unless *v is one of allowed.
func normalizeChoice(v *string, def string, allowed ...string) {
	if !slices.Contains(allowed, *v) {
		*v = def
	}
}

// normalizeRange resets *v to def when *v is outside [lo, hi].
func normalizeRange(v *int, lo, hi, def int) {
	if *v < lo || *v > hi {
		*v = def
	}
}

// normalize fills in defaults and drops what can't be right: unknown
// themes, duplicate or relative directories, and old closed workspaces.
func (p *Prefs) normalize() {
	p.normalizeChoices()
	p.normalizeBounds()
	p.normalizeWorkspaces()
}

func (p *Prefs) normalizeChoices() {
	normalizeChoice(&p.Theme, "system", "system", "light", "dark")
	normalizeChoice(&p.Density, "comfortable", "compact")
	normalizeChoice(&p.Composer, "pinned", "panel")
	normalizeChoice(&p.Width, "full", "readable")
	normalizeChoice(&p.DocWidth, "full", "readable")
	normalizeChoice(&p.Notifications, "on", "off")
	normalizeChoice(&p.Transparency, "on", "off")
	normalizeChoice(&p.Updates, "auto", "off")
	normalizeChoice(&p.LightTheme, "blitz", lightThemes...)
	normalizeChoice(&p.DarkTheme, "blitz", darkThemes...)
	normalizeChoice(&p.GPU, "on", "off")
	normalizeChoice(&p.FilesSort, "folders", "mixed", "type")
	normalizeChoice(&p.FilesCompact, "on", "off")
	normalizeChoice(&p.FilesFollow, "on", "off")
	p.PaneOrder = normalizePaneOrder(p.PaneOrder)
}

func (p *Prefs) normalizeBounds() {
	normalizeRange(&p.EditorZoom, 50, 200, 100)
	normalizeRange(&p.TerminalFontSize, 8, 32, 13)
	normalizeRange(&p.ChatWidth, 0, 10000, 0)
	normalizeRange(&p.FilesWidth, 0, 10000, 0)
	if len(p.VoiceMic) > maxFontName {
		p.VoiceMic = ""
	}
	if p.TerminalFont = strings.TrimSpace(p.TerminalFont); len(p.TerminalFont) > maxFontName {
		p.TerminalFont = ""
	}
	for _, css := range []*string{&p.MarkdownCSSLight, &p.MarkdownCSSDark} {
		if len(*css) > maxMarkdownCSS {
			*css = strings.ToValidUTF8((*css)[:maxMarkdownCSS], "")
		}
	}
	if !languageTag.MatchString(p.Language) {
		p.Language = "system"
	}
}

func (p *Prefs) normalizeWorkspaces() {
	seen := map[string]bool{}
	var open, closed []WorkspacePrefs
	for _, w := range p.Workspaces {
		w.Dir = filepath.Clean(w.Dir)
		if !filepath.IsAbs(w.Dir) || seen[w.Dir] {
			continue
		}
		seen[w.Dir] = true
		w.Name = strings.TrimSpace(w.Name)
		w.Description = strings.TrimSpace(w.Description)
		if w.Open {
			open = append(open, w)
		} else if len(closed) < maxRecent {
			closed = append(closed, w)
		}
	}
	// Never nil: the page reads a list (JSON null would break it).
	p.Workspaces = append(append([]WorkspacePrefs{}, open...), closed...)
	if !slices.ContainsFunc(open, func(w WorkspacePrefs) bool { return w.Dir == p.Active }) {
		p.Active = ""
	}
	if p.Active == "" && len(open) > 0 {
		p.Active = open[0].Dir
	}
}

// PrefsStore reads and writes the preferences file.
type PrefsStore struct {
	mu   sync.Mutex
	path string
}

// NewPrefsStore keeps the preferences in the file at path
// (~/.blitz/desktop.json).
func NewPrefsStore(path string) *PrefsStore { return &PrefsStore{path: path} }

// Load returns the saved preferences, or the defaults when there are none.
// An unreadable file is set aside (desktop.json.damaged) rather than lost.
func (s *PrefsStore) Load() (Prefs, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var p Prefs
	data, err := os.ReadFile(s.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		err = nil // nothing saved yet
	case err != nil:
		return Defaults(), err
	default:
		if jerr := json.Unmarshal(data, &p); jerr != nil {
			p = Prefs{}
			err = fmt.Errorf("the desktop settings were unreadable and were set aside: %w", jerr)
			if rerr := os.Rename(s.path, s.path+".damaged"); rerr != nil {
				err = fmt.Errorf("the desktop settings were unreadable (%w) and couldn't be set aside: %w", jerr, rerr)
			}
		}
	}
	p.normalize()
	return p, err
}

// Defaults are the preferences before any are saved.
func Defaults() Prefs {
	var p Prefs
	p.normalize()
	return p
}

// Save writes the preferences atomically, owner-only, and returns them as
// saved (normalized).
func (s *PrefsStore) Save(p Prefs) (Prefs, error) {
	p.normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	return p, atomicfile.WriteJSON(s.path, p, 0o600)
}
