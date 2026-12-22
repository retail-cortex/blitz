// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

// OptimizerSettings are a conversation's prompt and context optimizer
// settings, resolved: an unset mode or budget reads as its default
// (.agents/specs/008 OPT-01, OPT-09).
type OptimizerSettings struct {
	// Enabled is the master switch (opt:enabled).
	Enabled bool
	// Mode is "general" or "coding" (opt:mode).
	Mode string
	// MaxToolTokens is the estimated-token budget of one tool output value
	// (opt:max_tool_tokens).
	MaxToolTokens int
	// StripFiller strips conversational filler from prompts
	// (opt:strip_filler).
	StripFiller bool
}
