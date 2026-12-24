// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package legal

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The embedded texts are the repository's, whole.
func TestTexts(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"License":    {License, "MIT + NO CLAUDE License (MITNC-1.0)"},
		"Notice":     {Notice, "Blitz\nCopyright (c) 2026 Ryan McGuinness"},
		"ThirdParty": {ThirdParty, "THIRD-PARTY NOTICES"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, c.text, c.want, "%s doesn't contain %q", name, c.want)
		})
	}
	for _, pkg := range []string{"Go standard library", "react"} {
		assert.Contains(t, ThirdParty, pkg, "third-party notices miss Go or the page's packages")
	}
	s := Summary("blitz license")
	assert.Contains(t, s, "blitz license third-party", "summary:\n%s", s)
	assert.Contains(t, s, "Code Puppy", "summary:\n%s", s)
}

func TestSummary(t *testing.T) {
	tests := []struct {
		name      string
		command   string
		wantFull  string
		wantThird string
	}{
		{
			name:      "cli command uses space separator",
			command:   "blitz license",
			wantFull:  "The full license:    blitz license full\n",
			wantThird: "Third-party notices: blitz license third-party\n",
		},
		{
			name:      "flag with equals suffix omits space separator",
			command:   "blitzd --license=",
			wantFull:  "The full license:    blitzd --license=full\n",
			wantThird: "Third-party notices: blitzd --license=third-party\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Summary(tc.command)
			assert.Contains(t, got, "Code Puppy")
			assert.Contains(t, got, tc.wantFull)
			assert.Contains(t, got, tc.wantThird)
		})
	}
}
