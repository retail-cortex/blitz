// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTiersConfigResolve verifies [tiers] defaults and threshold resolution
// (Implements: TIER-01).
func TestTiersConfigResolve(t *testing.T) {
	def := DefaultConfig().Tiers
	assert.False(t, def.Enabled, "tiering is off by default")
	assert.Equal(t, DefaultEscalateAfterFailures, def.EscalateAfterFailures)
	assert.Equal(t, DefaultEscalateBudgetPct, def.EscalateBudgetPct)
	assert.False(t, def.EdgeCompress)
	assert.Equal(t, DefaultEdgeCompressBytes, def.EdgeCompressBytes)
	assert.False(t, def.VerifyDiff)
	assert.True(t, def.DynamicEffortEnabled(), "dynamic_effort defaults to true (TIER-12)")

	fVal, tVal := false, true
	assert.False(t, (TiersConfig{DynamicEffort: &fVal}).DynamicEffortEnabled())
	assert.True(t, (TiersConfig{DynamicEffort: &tVal}).DynamicEffortEnabled())

	cases := []struct {
		name string
		in   TiersConfig
		want TiersConfig
	}{
		{
			name: "zero fills defaults",
			in:   TiersConfig{},
			want: TiersConfig{
				EscalateAfterFailures: DefaultEscalateAfterFailures,
				EscalateBudgetPct:     DefaultEscalateBudgetPct,
				EdgeCompressBytes:     DefaultEdgeCompressBytes,
			},
		},
		{
			name: "negative thresholds fill defaults",
			in: TiersConfig{
				Enabled:               true,
				Lightweight:           "  gpt-5-mini  ",
				Mid:                   " gpt-5 ",
				Frontier:              " openai/gpt-5.4-pro ",
				EscalateAfterFailures: -1,
				EscalateBudgetPct:     -10,
				EdgeCompressBytes:     -5,
			},
			want: TiersConfig{
				Enabled:               true,
				Lightweight:           "gpt-5-mini",
				Mid:                   "gpt-5",
				Frontier:              "openai/gpt-5.4-pro",
				EscalateAfterFailures: DefaultEscalateAfterFailures,
				EscalateBudgetPct:     DefaultEscalateBudgetPct,
				EdgeCompressBytes:     DefaultEdgeCompressBytes,
			},
		},
		{
			name: "explicit positive values preserved",
			in: TiersConfig{
				Enabled:               true,
				Lightweight:           "claude-haiku-4-5",
				EscalateAfterFailures: 3,
				EscalateBudgetPct:     75,
				EdgeCompress:          true,
				EdgeCompressBytes:     32768,
				VerifyDiff:            true,
			},
			want: TiersConfig{
				Enabled:               true,
				Lightweight:           "claude-haiku-4-5",
				EscalateAfterFailures: 3,
				EscalateBudgetPct:     75,
				EdgeCompress:          true,
				EdgeCompressBytes:     32768,
				VerifyDiff:            true,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.in.Resolve())
		})
	}
}

// TestCheckSettingsTiers validates [tiers] settings in TOML files
// (Implements: TIER-01).
func TestCheckSettingsTiers(t *testing.T) {
	cases := []struct {
		name     string
		text     string
		wantErr  bool
		wantPart string
	}{
		{
			name: "valid tiers section",
			text: "[tiers]\nenabled = true\nlightweight = \"gpt-5-mini\"\nmid = \"gpt-5\"\nfrontier = \"gpt-5.4-pro\"\nescalate_after_failures = 2\nescalate_budget_pct = 60\nedge_compress = true\nedge_compress_bytes = 16384\nverify_diff = false\ndynamic_effort = false\n",
		},
		{
			name:     "negative escalate_after_failures",
			text:     "[tiers]\nescalate_after_failures = -1\n",
			wantErr:  true,
			wantPart: "tiers.escalate_after_failures",
		},
		{
			name:     "escalate_budget_pct out of range high",
			text:     "[tiers]\nescalate_budget_pct = 120\n",
			wantErr:  true,
			wantPart: "tiers.escalate_budget_pct",
		},
		{
			name:     "escalate_budget_pct negative",
			text:     "[tiers]\nescalate_budget_pct = -5\n",
			wantErr:  true,
			wantPart: "tiers.escalate_budget_pct",
		},
		{
			name:     "negative edge_compress_bytes",
			text:     "[tiers]\nedge_compress_bytes = -100\n",
			wantErr:  true,
			wantPart: "tiers.edge_compress_bytes",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			probs := CheckSettings(tc.text)
			if !tc.wantErr {
				assert.Empty(t, probs)
				return
			}
			require.Len(t, probs, 1)
			assert.True(t, probs[0].Error)
			assert.Contains(t, probs[0].Message, tc.wantPart)
		})
	}
}

// TestSetValueAndDescribeTiers verifies SetValue persists [tiers] settings,
// validates ranges/whitespace, and Describe reads them back (Implements: TIER-01, TIER-12).
func TestSetValueAndDescribeTiers(t *testing.T) {
	prefix := t.TempDir()
	updates := [][2]string{
		{"tiers.enabled", "true"},
		{"tiers.lightweight", "gemini/gemini-3.8-flash"},
		{"tiers.mid", "anthropic/claude-sonnet-4-5"},
		{"tiers.frontier", "openai/gpt-5"},
		{"tiers.escalate_after_failures", "3"},
		{"tiers.escalate_budget_pct", "75"},
		{"tiers.edge_compress", "true"},
		{"tiers.edge_compress_bytes", "32768"},
		{"tiers.verify_diff", "true"},
		{"tiers.dynamic_effort", "false"},
	}
	for _, kv := range updates {
		_, err := SetValue(prefix, "", kv[0], kv[1])
		require.NoError(t, err, kv[0])
	}

	info, err := Describe(prefix, "")
	require.NoError(t, err)
	assert.True(t, info.Tiers.Enabled)
	assert.Equal(t, "gemini/gemini-3.8-flash", info.Tiers.Lightweight)
	assert.Equal(t, "anthropic/claude-sonnet-4-5", info.Tiers.Mid)
	assert.Equal(t, "openai/gpt-5", info.Tiers.Frontier)
	assert.Equal(t, 3, info.Tiers.EscalateAfterFailures)
	assert.Equal(t, 75, info.Tiers.EscalateBudgetPct)
	assert.True(t, info.Tiers.EdgeCompress)
	assert.Equal(t, 32768, info.Tiers.EdgeCompressBytes)
	assert.True(t, info.Tiers.VerifyDiff)
	assert.False(t, info.Tiers.DynamicEffortEnabled())

	// Clearing a key removes it cleanly.
	_, err = SetValue(prefix, "", "tiers.lightweight", "")
	require.NoError(t, err)
	info, err = Describe(prefix, "")
	require.NoError(t, err)
	assert.Equal(t, "", info.Tiers.Lightweight)

	// Invalid values are rejected.
	badCases := [][2]string{
		{"tiers.enabled", "maybe"},
		{"tiers.escalate_after_failures", "-1"},
		{"tiers.escalate_budget_pct", "101"},
		{"tiers.escalate_budget_pct", "-5"},
		{"tiers.edge_compress_bytes", "-10"},
		{"tiers.lightweight", "gemini/bad model"},
	}
	for _, kv := range badCases {
		_, err := SetValue(prefix, "", kv[0], kv[1])
		assert.Error(t, err, "%s=%q should fail", kv[0], kv[1])
	}
}
