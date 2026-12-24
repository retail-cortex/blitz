// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBlitzCommandGroup(t *testing.T) {
	tests := []struct {
		name string
		cmd  BlitzCommand
		want string
	}{
		{name: "two word command", cmd: BlitzCommand{Name: "connector save"}, want: "connector"},
		{name: "single word command", cmd: BlitzCommand{Name: "doctor"}, want: "doctor"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.cmd.Group())
		})
	}
}

func TestBlitzCommandUsage(t *testing.T) {
	tests := []struct {
		name         string
		cmd          BlitzCommand
		wantContains []string
	}{
		{
			name:         "no args",
			cmd:          BlitzCommand{Name: "doctor", Summary: "Check Blitz", Effect: EffectReads},
			wantContains: []string{"doctor: Check Blitz (reads)"},
		},
		{
			name: "required optional and enum values",
			cmd: BlitzCommand{
				Name:    "guardrail save",
				Summary: "Save guardrail",
				Effect:  EffectChanges,
				Args: []CommandArg{
					{Name: "stage", Type: "string", Description: "What it checks", Required: true, Values: []string{"input", "output"}},
					{Name: "action", Type: "string", Description: "What it does", Required: false, Values: []string{"block", "warn"}},
				},
			},
			wantContains: []string{
				"guardrail save: Save guardrail (changes)",
				"stage (string, required): What it checks One of: input, output.",
				"action (string, optional): What it does One of: block, warn.",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.cmd.Usage()
			for _, sub := range tc.wantContains {
				assert.Contains(t, got, sub)
			}
		})
	}
}

func TestFindBlitzCommand(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		wantOK   bool
		wantName string
	}{
		{name: "exact match", query: "connector save", wantOK: true, wantName: "connector save"},
		{name: "mixed case and extra spaces", query: "  OPEN   Studio  ", wantOK: true, wantName: "open studio"},
		{name: "single word command", query: "doctor", wantOK: true, wantName: "doctor"},
		{name: "unknown command", query: "not a command", wantOK: false, wantName: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := FindBlitzCommand(tc.query)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantName, got.Name)
		})
	}
}

func TestBlitzGroups(t *testing.T) {
	groups := BlitzGroups()
	require.NotEmpty(t, groups)

	seen := map[string]bool{}
	total := 0
	for _, grp := range groups {
		require.NotEmpty(t, grp)
		gName := grp[0].Group()
		assert.False(t, seen[gName], "duplicate group %q", gName)
		seen[gName] = true
		for _, c := range grp {
			assert.Equal(t, gName, c.Group())
			total++
		}
	}
	assert.Equal(t, len(BlitzCommands), total)
}

func TestBlitzCommandRunsInPlan(t *testing.T) {
	tests := []struct {
		name string
		cmd  string
		want bool
	}{
		{name: "reads command allowed", cmd: "doctor", want: true},
		{name: "opens command allowed", cmd: "open url", want: true},
		{name: "changes command blocked", cmd: "connector save", want: false},
		{name: "costs command blocked", cmd: "eval run", want: false},
		{name: "unknown command allowed for help refusal", cmd: "does not exist", want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, BlitzCommandRunsInPlan(tc.cmd))
		})
	}
}

func TestSecretAnswerContext(t *testing.T) {
	base := context.Background()
	assert.False(t, SecretAnswer(base))
	assert.True(t, SecretAnswer(WithSecretAnswer(base)))
}
