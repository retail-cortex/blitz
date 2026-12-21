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
	assert.Contains(t, ThirdParty, "Go standard library", "third-party notices miss Go or the page's packages")
	assert.Contains(t, ThirdParty, "react", "third-party notices miss Go or the page's packages")
	s := Summary("blitz license")
	assert.Contains(t, s, "blitz license third-party", "summary:\n%s", s)
	assert.Contains(t, s, "Code Puppy", "summary:\n%s", s)
}
