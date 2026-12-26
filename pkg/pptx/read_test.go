// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"archive/zip"
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadPPTXRoundTripAllLayouts(t *testing.T) {
	md := `---
title: "Round Trip Deck"
subtitle: "Every Layout Preserved"
author: "Blitz Team"
date: "2026-12-25"
theme: "dark"
---

# Round Trip Deck
## Every Layout Preserved
<!-- note: Opening speaker note -->

---
<!-- layout: section -->
# Part II
## Architecture

---
<!-- layout: split -->
# Comparison
## Left
- **Fast**: Uses ` + "`conductor`" + `
|||
## Right
- **Deep**: Uses ` + "`architect`" + `
<!-- note: Split speaker note -->

---
<!-- layout: metrics -->
# KPIs
### 80%
- Cost Savings
- +80%
### 10ms
- Startup
- -5ms

---
<!-- layout: quote -->
# Validation
> "Ships clean."
— CTO

---
<!-- layout: timeline -->
# Roadmap
1. **Phase 1**: Build
2. **Phase 2**: Ship

---
# Summary
- **Key**: Works end-to-end
`
	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	raw, err := Render(deck)
	require.NoError(t, err)

	got, err := ReadPPTX(raw)
	require.NoError(t, err)
	assert.Equal(t, "Round Trip Deck", got.Title)
	assert.Equal(t, "Blitz Team", got.Author)
	assert.Equal(t, "16:9", got.AspectRatio)
	assert.Equal(t, "Blitz Dark", got.Theme.Name)
	assert.True(t, got.Theme.DarkMode)
	require.Len(t, got.Slides, 7)

	assert.Equal(t, LayoutTitle, got.Slides[0].Layout)
	assert.Equal(t, "Round Trip Deck", got.Slides[0].Title)
	assert.Equal(t, "Opening speaker note", got.Slides[0].SpeakerNotes)

	assert.Equal(t, LayoutSection, got.Slides[1].Layout)
	assert.Equal(t, "Part II", got.Slides[1].Title)

	assert.Equal(t, LayoutSplit, got.Slides[2].Layout)
	require.Len(t, got.Slides[2].Columns, 2)
	assert.Equal(t, "Left", got.Slides[2].Columns[0].Header)
	assert.Contains(t, got.Slides[2].Columns[0].Items[0], "`conductor`")
	assert.Equal(t, "Split speaker note", got.Slides[2].SpeakerNotes)

	assert.Equal(t, LayoutMetrics, got.Slides[3].Layout)
	require.Len(t, got.Slides[3].Metrics, 2)
	assert.Equal(t, "80%", got.Slides[3].Metrics[0].Value)
	assert.Equal(t, "+80%", got.Slides[3].Metrics[0].Delta)

	assert.Equal(t, LayoutQuote, got.Slides[4].Layout)
	assert.Equal(t, `"Ships clean."`, got.Slides[4].QuoteText)
	assert.Equal(t, "CTO", got.Slides[4].QuoteAuthor)

	assert.Equal(t, LayoutTimeline, got.Slides[5].Layout)
	require.Len(t, got.Slides[5].Steps, 2)
	assert.Equal(t, "Phase 1", got.Slides[5].Steps[0].Title)

	assert.Equal(t, LayoutContent, got.Slides[6].Layout)
	assert.Contains(t, got.Slides[6].Bullets[0], "Works end-to-end")
}

func TestReadPPTXGenericPowerPointArchive(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writePart := func(name, content string) {
		f, err := zw.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}
	writePart("ppt/presentation.xml", `<?xml version="1.0"?><p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><p:sldIdLst><p:sldId id="256" r:id="rId1"/></p:sldIdLst><p:sldSz cx="9144000" cy="6858000"/></p:presentation>`)
	writePart("ppt/_rels/presentation.xml.rels", `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`)
	writePart("ppt/slides/slide1.xml", `<?xml version="1.0"?><p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:nvSpPr><p:cNvPr id="2" name="Title 1"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>External Deck</a:t></a:r></a:p></p:txBody></p:sp><p:sp><p:nvSpPr><p:cNvPr id="3" name="Content 2"/><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>Point one</a:t></a:r></a:p><a:p><a:r><a:t>Point two</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`)
	require.NoError(t, zw.Close())

	got, err := ReadPPTX(buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, "4:3", got.AspectRatio)
	require.Len(t, got.Slides, 1)
	assert.Equal(t, "External Deck", got.Slides[0].Title)
	assert.Equal(t, []string{"Point one", "Point two"}, got.Slides[0].Bullets)
}

func TestReadPPTXErrors(t *testing.T) {
	cases := []struct {
		name string
		data func(t *testing.T) []byte
	}{
		{"not-a-zip", func(*testing.T) []byte { return []byte("plain text") }},
		{"missing-presentation", func(t *testing.T) []byte {
			var b bytes.Buffer
			zw := zip.NewWriter(&b)
			f, err := zw.Create("other.xml")
			require.NoError(t, err)
			_, _ = f.Write([]byte("<x/>"))
			require.NoError(t, zw.Close())
			return b.Bytes()
		}},
		{"no-slides", func(t *testing.T) []byte {
			var b bytes.Buffer
			zw := zip.NewWriter(&b)
			f, err := zw.Create("ppt/presentation.xml")
			require.NoError(t, err)
			_, _ = f.Write([]byte(`<p:presentation xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main"><p:sldIdLst/></p:presentation>`))
			require.NoError(t, zw.Close())
			return b.Bytes()
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ReadPPTX(tc.data(t))
			assert.Error(t, err)
		})
	}
}
