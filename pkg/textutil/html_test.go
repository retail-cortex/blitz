// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package textutil holds small string helpers shared by tools and the TUI.
package textutil

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHTMLToText(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{"blocks and noscript", "<div>a</div><div>b</div><p></p><p></p><p>c</p><noscript>x</noscript>", "a\nb\nc"},
		{"plain text", "not html at all", "not html at all"},
		{"headings lists and links", `<h1>Title</h1><h2>Sub</h2><ul><li>One</li><li><a href="https://example.com" class="btn">Docs</a></li></ul>`, "# Title\n## Sub\n- One\n- Docs (https://example.com)"},
		{"relative link dropped and spans spaced", `<a href="/local">rel</a><span>alpha</span>   <span>beta</span><script>ignored()</script>`, "rel alpha beta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, HTMLToText(tc.src))
		})
	}
	assert.Equal(t, "a\n\nb", collapseBlankLines("a\n\n\n\nb"), "runs of blank lines become one")
}
