// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package optimizer shrinks what a session sends to the model just before
// each call: prompts by profile (coding keeps code byte-for-byte, general
// compresses prose) and noisy tool output by head/tail windowing. It works
// on copies, so stored history keeps everything (.agents/specs/008).
package optimizer

import "strings"

// Profiles a session's optimizer runs (opt:mode).
const (
	// ModeGeneral compresses prose: filler, whitespace, JSON (OPT-05).
	ModeGeneral = "general"
	// ModeCoding only trims what cannot change meaning (OPT-04).
	ModeCoding = "coding"
)

// The settings' names, as status output and the specification spell them.
const (
	KeyEnabled       = "opt:enabled"
	KeyMode          = "opt:mode"
	KeyMaxToolTokens = "opt:max_tool_tokens"
	KeyStripFiller   = "opt:strip_filler"
)

// DefaultMaxToolTokens is the estimated-token budget of one tool output
// value (about 8000 characters).
const DefaultMaxToolTokens = 2000

// Settings are a session's optimizer settings (OPT-01). The zero value is
// off; Resolve fills in the defaults.
type Settings struct {
	// Enabled is the master switch (opt:enabled).
	Enabled bool `json:"enabled,omitempty"`
	// Mode is ModeGeneral or ModeCoding (opt:mode).
	Mode string `json:"mode,omitempty"`
	// MaxToolTokens bounds one tool output value (opt:max_tool_tokens).
	MaxToolTokens int `json:"max_tool_tokens,omitempty"`
	// StripFiller, when set, overrides the default of stripping leading
	// pleasantries (opt:strip_filler).
	StripFiller *bool `json:"strip_filler,omitempty"`
}

// ValidMode reports whether m names a profile.
func ValidMode(m string) bool { return m == ModeGeneral || m == ModeCoding }

// Resolve is s with defaults in place of unset or invalid values.
func (s Settings) Resolve() Settings {
	s.Mode = strings.ToLower(strings.TrimSpace(s.Mode))
	if !ValidMode(s.Mode) {
		s.Mode = ModeGeneral
	}
	if s.MaxToolTokens <= 0 {
		s.MaxToolTokens = DefaultMaxToolTokens
	}
	if s.StripFiller == nil {
		on := true
		s.StripFiller = &on
	}
	return s
}

// Filler reports whether leading filler is stripped (default true).
func (s Settings) Filler() bool { return s.StripFiller == nil || *s.StripFiller }

// MaxToolChars is the tool output budget in characters (four per token).
func (s Settings) MaxToolChars() int {
	if s.MaxToolTokens <= 0 {
		return DefaultMaxToolTokens * 4
	}
	return s.MaxToolTokens * 4
}
