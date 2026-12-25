// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGeminiHeliumPricing(t *testing.T) {
	before := time.Date(2027, 1, 11, 23, 59, 59, 0, time.UTC)
	after := time.Date(2027, 1, 12, 0, 0, 0, 0, time.UTC)

	wantBefore := ModelPrice{InputPerMTok: 1.50, OutputPerMTok: 7.50, CachedInputPerMTok: 0.075}
	wantAfter := ModelPrice{InputPerMTok: 1.50, OutputPerMTok: 7.50, CachedInputPerMTok: 0.075, CacheWritePerMTok: 1.875}

	for _, model := range []string{"gemini-helium", "gemini-helium-001"} {
		t.Run(model, func(t *testing.T) {
			got, ok := PriceFor(DefaultPricingAt(before), model)
			require.True(t, ok)
			assert.Equal(t, wantBefore, got)

			got, ok = PriceFor(DefaultPricingAt(after), model)
			require.True(t, ok)
			assert.Equal(t, wantAfter, got)
		})
	}
}

func TestDefaultDeprecationsValidDates(t *testing.T) {
	require.NotEmpty(t, DefaultDeprecations)
	for model, dep := range DefaultDeprecations {
		t.Run(model, func(t *testing.T) {
			_, err := time.Parse("2006-01-02", dep.Date)
			assert.NoError(t, err, "date %q must be ISO YYYY-MM-DD", dep.Date)
			assert.NotEmpty(t, dep.Replacement)
		})
	}
}

func TestDeprecationFor(t *testing.T) {
	cases := []struct {
		name        string
		model       string
		wantOK      bool
		wantDate    string
		wantReplace string
	}{
		// Exact matches across all three providers (chat + image)
		{name: "gemini-2.0-flash", model: "gemini-2.0-flash", wantOK: true, wantDate: "2026-06-01", wantReplace: "gemini-3-flash-preview"},
		{name: "gemini-2.5-pro", model: "gemini-2.5-pro", wantOK: true, wantDate: "2026-12-01", wantReplace: "gemini-3.1-pro-preview"},
		{name: "gemini-3.1-flash-lite", model: "gemini-3.1-flash-lite", wantOK: true, wantDate: "2027-05-07", wantReplace: "gemini-helium"},
		{name: "gemini-4-argon", model: "gemini-4-argon", wantOK: true, wantDate: "2026-12-15", wantReplace: "gemini-4-carbon"},
		{name: "gemini-2.5-flash-image", model: "gemini-2.5-flash-image", wantOK: true, wantDate: "2027-03-15", wantReplace: "gemini-3.1-flash-lite-image"},
		{name: "imagen-3.0-generate-002", model: "imagen-3.0-generate-002", wantOK: true, wantDate: "2025-11-10", wantReplace: "gemini-nano-banana-3"},
		{name: "claude-3-5-sonnet", model: "claude-3-5-sonnet", wantOK: true, wantDate: "2025-10-28", wantReplace: "claude-sonnet-4-6"},
		{name: "claude-sonnet-4-5", model: "claude-sonnet-4-5", wantOK: true, wantDate: "2026-11-30", wantReplace: "claude-sonnet-4-6"},
		{name: "claude-opus-4-5", model: "claude-opus-4-5", wantOK: true, wantDate: "2027-01-22", wantReplace: "claude-opus-4-6"},
		{name: "gpt-4o", model: "gpt-4o", wantOK: true, wantDate: "2027-01-14", wantReplace: "gpt-6-luna"},
		{name: "gpt-5", model: "gpt-5", wantOK: true, wantDate: "2026-12-11", wantReplace: "gpt-6.2-sol"},
		{name: "gpt-5-mini", model: "gpt-5-mini", wantOK: true, wantDate: "2026-12-11", wantReplace: "gpt-6.1-terra"},
		{name: "gpt-5.4-nano", model: "gpt-5.4-nano", wantOK: true, wantDate: "2027-04-01", wantReplace: "gpt-6-luna"},
		{name: "gpt-image-1", model: "gpt-image-1", wantOK: true, wantDate: "2026-10-23", wantReplace: "gpt-image-2.5-sunburst"},
		{name: "gpt-image-1.5", model: "gpt-image-1.5", wantOK: true, wantDate: "2026-12-01", wantReplace: "gpt-image-2.5-sunburst"},

		// Provider prefixes, casing, whitespace
		{name: "provider prefix and uppercase", model: "  OpenAI/GPT-4O  ", wantOK: true, wantDate: "2027-01-14", wantReplace: "gpt-6-luna"},
		{name: "vertex publisher path", model: "projects/p/locations/l/publishers/google/models/gemini-2.5-flash", wantOK: true, wantDate: "2026-12-01", wantReplace: "gemini-3-flash-preview"},

		// Snapshot and alias suffixes
		{name: "openai dated snapshot", model: "gpt-4o-2024-08-06", wantOK: true, wantDate: "2027-01-14", wantReplace: "gpt-6-luna"},
		{name: "openai mini dated snapshot picks longest key", model: "gpt-5-mini-2025-08-07", wantOK: true, wantDate: "2026-12-11", wantReplace: "gpt-6.1-terra"},
		{name: "claude dated snapshot", model: "claude-3-5-sonnet-20241022", wantOK: true, wantDate: "2025-10-28", wantReplace: "claude-sonnet-4-6"},
		{name: "claude latest alias", model: "claude-3-5-sonnet-latest", wantOK: true, wantDate: "2025-10-28", wantReplace: "claude-sonnet-4-6"},
		{name: "vertex at-version suffix", model: "vertex_ai/claude-opus-4-5@20251101", wantOK: true, wantDate: "2027-01-22", wantReplace: "claude-opus-4-6"},
		{name: "gemini 001 version suffix", model: "gemini-2.0-flash-001", wantOK: true, wantDate: "2026-06-01", wantReplace: "gemini-3-flash-preview"},

		// Boundary safety: siblings and active models MUST NOT match
		{name: "gpt-5.2 must not match gpt-5", model: "gpt-5.2", wantOK: false},
		{name: "gpt-5.4 must not match gpt-5", model: "gpt-5.4", wantOK: false},
		{name: "gpt-5.4-pro must not match gpt-5", model: "gpt-5.4-pro", wantOK: false},
		{name: "gemini-2.5-flash-lite must not match gemini-2.5-flash", model: "gemini-2.5-flash-lite", wantOK: false},
		{name: "claude-sonnet-4-6 must not match claude-sonnet-4", model: "claude-sonnet-4-6", wantOK: false},
		{name: "claude-opus-4-6 must not match claude-opus-4", model: "claude-opus-4-6", wantOK: false},
		{name: "gemini-helium active", model: "gemini-helium", wantOK: false},
		{name: "gemini-nano-banana-3 active", model: "gemini-nano-banana-3", wantOK: false},
		{name: "gpt-image-2.5-sunburst active", model: "gpt-image-2.5-sunburst", wantOK: false},
		{name: "o1-mini not in table", model: "o1-mini", wantOK: false},
		{name: "empty string", model: "", wantOK: false},
		{name: "whitespace only", model: "   ", wantOK: false},
		{name: "provider slash only", model: "openai/", wantOK: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := DeprecationFor(tc.model)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantDate, got.Date)
			assert.Equal(t, tc.wantReplace, got.Replacement)
		})
	}
}

func TestDeprecationSeverityAndIsRetired(t *testing.T) {
	now := time.Date(2026, 12, 23, 18, 30, 0, 0, time.UTC)
	cases := []struct {
		name        string
		date        string
		now         time.Time
		wantSev     string
		wantRetired bool
	}{
		{name: "empty", date: "", now: now, wantSev: "", wantRetired: false},
		{name: "invalid", date: "2026-99-99", now: now, wantSev: "", wantRetired: false},
		{name: "past retired", date: "2026-06-01", now: now, wantSev: DeprecationDanger, wantRetired: true},
		{name: "today retired", date: "2026-12-23", now: now, wantSev: DeprecationDanger, wantRetired: true},
		{name: "tomorrow imminent", date: "2026-12-24", now: now, wantSev: DeprecationDanger, wantRetired: false},
		{name: "exactly 30 days away", date: "2027-01-22", now: now, wantSev: DeprecationDanger, wantRetired: false},
		{name: "31 days away warn", date: "2027-01-23", now: now, wantSev: DeprecationWarn, wantRetired: false},
		{name: "far future warn", date: "2027-06-28", now: now, wantSev: DeprecationWarn, wantRetired: false},
		{
			name:        "non-UTC now converts to UTC date",
			date:        "2026-12-24",
			now:         time.Date(2026, 12, 23, 22, 0, 0, 0, time.FixedZone("EST", -5*3600)), // 2026-12-24 03:00 UTC
			wantSev:     DeprecationDanger,
			wantRetired: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantSev, DeprecationSeverity(tc.date, tc.now))
			assert.Equal(t, tc.wantRetired, IsRetired(tc.date, tc.now))
		})
	}
}
