// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package textutil holds small string helpers shared by tools and the TUI.
package textutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHTMLToText(t *testing.T) {
	got := HTMLToText("<div>a</div><div>b</div><p></p><p></p><p>c</p><noscript>x</noscript>")
	assert.Equal(t, "a\nb\nc", got, "HTMLToText = %q", got)
	got = HTMLToText("not html at all")
	assert.Equal(t, "not html at all", got, "plain text = %q", got)
	assert.Equal(t, "a\n\nb", collapseBlankLines("a\n\n\n\nb"), "runs of blank lines become one")
}
