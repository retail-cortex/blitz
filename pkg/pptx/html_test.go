// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderHTMLSlides(t *testing.T) {
	md := `---
title: "Product Launch Deck"
author: "Design Lead"
theme: "dark"
dark_mode: true
---

# Product Launch Deck
## Next Gen Platform

<!-- notes: Introduce the product launch context -->

---
<!-- layout: split -->

# Core Capabilities

## Developer Experience
- Fast local compilation
- Type safe schemas

|||

## Operational Scale
- Multi-cloud federation
- Sub-5ms latency

---
<!-- layout: metrics -->

# Performance Benchmarks

### 5.2x
- Speedup vs Baseline
- +420%

### 12ms
- P99 Roundtrip
- -18ms
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	require.Len(t, deck.Slides, 3)

	htmlBytes, err := RenderHTML(deck)
	require.NoError(t, err)
	require.NotEmpty(t, htmlBytes)

	s := string(htmlBytes)
	assert.Contains(t, s, "<title>Product Launch Deck</title>")
	assert.Contains(t, s, `class="slide layout-title active"`)
	assert.Contains(t, s, `class="slide layout-split"`)
	assert.Contains(t, s, `class="slide layout-metrics"`)
	assert.Contains(t, s, "5.2x")
	assert.Contains(t, s, "Developer Experience")
	assert.Contains(t, s, "Presenter View")
	assert.Contains(t, s, "Introduce the product launch context")
	assert.Contains(t, s, "1920px")
	assert.Contains(t, s, "edit-badge")
}

func TestRenderHTMLTimelineLayout(t *testing.T) {
	md := `---
title: "Quarterly Roadmap"
---

<!-- layout: timeline -->

# Strategic Execution

1. **Sprint 1**: Backend API Migration
2. **Sprint 2**: Frontend Canvas Integration
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	htmlBytes, err := RenderHTML(deck)
	require.NoError(t, err)

	s := string(htmlBytes)
	assert.Contains(t, s, `class="slide layout-timeline active"`)
	assert.Contains(t, s, `class="glass-card timeline-step"`)
	assert.Contains(t, s, `class="timeline-track"`)
	assert.Contains(t, s, `Backend API Migration`)
	assert.Contains(t, s, `class="step-num-badge">1</div>`)
}

func TestRenderHTMLInlineCodeAndBlitzThemes(t *testing.T) {
	md := `---
title: "Blitz Theme Test"
theme: "dark"
---

# Inline ` + "`conductor`" + ` & **Bold**

- Uses ` + "`pkg/pptx`" + ` with **zero** dependencies
`
	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	assert.Equal(t, "Blitz Dark", deck.Theme.Name)
	assert.Equal(t, "#0B0E15", deck.Theme.BackgroundColor)

	out, err := RenderHTML(deck)
	require.NoError(t, err)
	s := string(out)
	assert.Contains(t, s, `<code class="inline-code">conductor</code>`)
	assert.Contains(t, s, `<code class="inline-code">pkg/pptx</code>`)
	assert.Contains(t, s, `<strong>zero</strong>`)
	assert.Contains(t, s, `data-theme="light"`)
	assert.Contains(t, s, `data-theme="dark"`)
	assert.Contains(t, s, `backdrop-filter: blur(24px)`)
	assert.Contains(t, s, `btn-theme`)
}
