// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseMarkdownFrontmatterAndSlides(t *testing.T) {
	md := `---
title: "Q4 Engineering Review"
subtitle: "Performance & Architecture Roadmap"
author: "Engineering Lead"
date: "2026-12-25"
aspect_ratio: "16:9"
---

# Q4 Engineering Review
## Performance & Architecture Roadmap

<!-- notes: Start by thanking the team for the v1.8 release. -->

---

# Architecture Highlights

- Consolidated down to 7 orthogonal agents
- Conductor transitioned to lightweight tier
- Built-in Scribe specialist added for technical docs

<!-- notes: Highlight the 80% reduction in root conversational cost. -->

---
<!-- layout: split -->

# Migration Breakdown

## Phase 1: Engine Core
- Pure-Go OpenXML PresentationML
- Clean separation of concerns

|||

## Phase 2: User Tools
- High performance HTML slide viewer
- Integrated /presentation command

---
<!-- layout: metrics -->

# Key Performance Indicators

### $14.2M
- Total Run-Rate
- +45% YoY

### 99.99%
- Uptime SLA
- +0.05%

### 18ms
- P99 Latency
- -12ms

---
<!-- layout: quote -->

# Customer Impact

> "The speed and modularity of the new agent architecture completely transformed our engineering workflow."
— VP of Engineering, Global Retail
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	assert.Equal(t, "Q4 Engineering Review", deck.Title)
	assert.Equal(t, "Performance & Architecture Roadmap", deck.Subtitle)
	assert.Equal(t, "Engineering Lead", deck.Author)
	assert.Equal(t, "16:9", deck.AspectRatio)

	w, h := deck.DimensionsEMU()
	assert.Equal(t, int64(12192000), w)
	assert.Equal(t, int64(6858000), h)

	require.Len(t, deck.Slides, 5)

	// Slide 1: Title
	assert.Equal(t, LayoutTitle, deck.Slides[0].Layout)
	assert.Equal(t, "Q4 Engineering Review", deck.Slides[0].Title)
	assert.Equal(t, "Performance & Architecture Roadmap", deck.Slides[0].Subhead)
	assert.Contains(t, deck.Slides[0].SpeakerNotes, "thanking the team")

	// Slide 2: Content
	assert.Equal(t, LayoutContent, deck.Slides[1].Layout)
	assert.Equal(t, "Architecture Highlights", deck.Slides[1].Title)
	assert.Len(t, deck.Slides[1].Bullets, 3)
	assert.Contains(t, deck.Slides[1].SpeakerNotes, "80% reduction")

	// Slide 3: Split
	assert.Equal(t, LayoutSplit, deck.Slides[2].Layout)
	assert.Len(t, deck.Slides[2].Columns, 2)
	assert.Equal(t, "Phase 1: Engine Core", deck.Slides[2].Columns[0].Header)
	assert.Equal(t, "Phase 2: User Tools", deck.Slides[2].Columns[1].Header)

	// Slide 4: Metrics
	assert.Equal(t, LayoutMetrics, deck.Slides[3].Layout)
	assert.Len(t, deck.Slides[3].Metrics, 3)
	assert.Equal(t, "$14.2M", deck.Slides[3].Metrics[0].Value)
	assert.Equal(t, "+45% YoY", deck.Slides[3].Metrics[0].Delta)
	require.NotNil(t, deck.Slides[3].Metrics[0].Positive)
	assert.True(t, *deck.Slides[3].Metrics[0].Positive)

	// Slide 5: Quote
	assert.Equal(t, LayoutQuote, deck.Slides[4].Layout)
	assert.Contains(t, deck.Slides[4].QuoteText, "transformed our engineering workflow")
	assert.Contains(t, deck.Slides[4].QuoteAuthor, "VP of Engineering")
}

func TestParseTimelineAndDensity(t *testing.T) {
	md := `---
title: "Product Roadmap"
density: "speaker"
theme: "swiss"
---

<!-- layout: timeline -->

# 2027 Delivery Roadmap

1. **Q1 Migration**: Consolidate core engine to hermetic Bazel
2. **Q2 Automation**: Implement universal constructor tool forging
3. **Q3 Enterprise**: Deploy air-gapped security guardrails
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	assert.Equal(t, DensitySpeaker, deck.Density)
	assert.Equal(t, "Swiss Editorial", deck.Theme.Name)
	require.Len(t, deck.Slides, 1)

	slide := deck.Slides[0]
	assert.Equal(t, LayoutTimeline, slide.Layout)
	assert.Equal(t, "2027 Delivery Roadmap", slide.Title)
	require.Len(t, slide.Steps, 3)
	assert.Equal(t, "Q1 Migration", slide.Steps[0].Title)
	assert.Equal(t, "Consolidate core engine to hermetic Bazel", slide.Steps[0].Detail)
	assert.Equal(t, "Q2 Automation", slide.Steps[1].Title)
}
