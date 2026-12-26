// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderPPTXValidArchive(t *testing.T) {
	md := `---
title: "Platform Overview"
author: "Blitz Architecture"
---

# Platform Overview
## Autonomous Coding Engine

<!-- notes: Opening remarks -->

---
<!-- layout: metrics -->

# Growth Metrics

### $20M
- Annual Revenue
- +65%

### 100K+
- Active Workspaces
- +120%

---
<!-- layout: split -->

# Core Architecture

## Daemon Core
- Persistent Go service
- Headless process orchestration

|||

## Desktop IDE
- High-performance Electron
- Real-time Connect RPC

---

# Summary & Takeaways

- Low-latency modular sub-agents
- Comprehensive TDD coverage
- Native Office export capabilities

---
<!-- layout: timeline -->

# Project Roadmap

1. **Phase 1**: Core Engine
2. **Phase 2**: Production UI
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	require.Len(t, deck.Slides, 5)

	pptxBytes, err := Render(deck)
	require.NoError(t, err)
	require.NotEmpty(t, pptxBytes)

	// Validate zip structure and ECMA-376 OpenXML invariants
	assertValidOpenXML(t, pptxBytes)
	zr, err := zip.NewReader(bytes.NewReader(pptxBytes), int64(len(pptxBytes)))
	require.NoError(t, err)

	filesFound := map[string]bool{}
	for _, f := range zr.File {
		filesFound[f.Name] = true
	}

	assert.True(t, filesFound["[Content_Types].xml"])
	assert.True(t, filesFound["_rels/.rels"])
	assert.True(t, filesFound["docProps/core.xml"])
	assert.True(t, filesFound["ppt/presentation.xml"])
	assert.True(t, filesFound["ppt/theme/theme1.xml"])
	assert.True(t, filesFound["ppt/slideMasters/slideMaster1.xml"])
	assert.True(t, filesFound["ppt/slideLayouts/slideLayout1.xml"])
	assert.True(t, filesFound["ppt/slides/slide1.xml"])
	assert.True(t, filesFound["ppt/slides/slide2.xml"])
	assert.True(t, filesFound["ppt/slides/slide3.xml"])
	assert.True(t, filesFound["ppt/slides/slide4.xml"])
	assert.True(t, filesFound["ppt/slides/slide5.xml"])
	assert.True(t, filesFound["ppt/notesSlides/notesSlide1.xml"], "slide 1 notes slide should be created")
	assert.True(t, filesFound["ppt/notesMasters/notesMaster1.xml"], "notesMaster1 should be created when notes exist")
	assert.True(t, filesFound["ppt/notesMasters/_rels/notesMaster1.xml.rels"], "notesMaster rels should be created")

	// Read and verify xml contents
	for _, f := range zr.File {
		if f.Name == "docProps/core.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.Contains(t, string(content), "Platform Overview")
			assert.Contains(t, string(content), "Blitz Architecture")
		}
		if f.Name == "[Content_Types].xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.Contains(t, string(content), `ContentType="application/vnd.openxmlformats-officedocument.theme+xml"`)
			assert.Contains(t, string(content), `notesMaster1.xml`)
		}
		if f.Name == "ppt/presentation.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.Contains(t, string(content), "<p:notesMasterIdLst>")
			assert.NotContains(t, string(content), `type="screen16x9"`, "type=screen16x9 is invalid in ECMA-376 schema")
		}
		if f.Name == "ppt/notesSlides/_rels/notesSlide1.xml.rels" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.Contains(t, string(content), "notesMaster")
		}
		if f.Name == "ppt/slideLayouts/slideLayout1.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.Contains(t, string(content), "<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>")
		}
		if f.Name == "ppt/slides/slide1.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.Contains(t, string(content), "<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>")
		}
	}
}

func TestRenderPPTXWithoutNotes(t *testing.T) {
	md := `---
title: "No Notes"
---

# Slide Without Notes
- Bullet item
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)

	pptxBytes, err := Render(deck)
	require.NoError(t, err)
	assertValidOpenXML(t, pptxBytes)

	zr, err := zip.NewReader(bytes.NewReader(pptxBytes), int64(len(pptxBytes)))
	require.NoError(t, err)

	filesFound := map[string]bool{}
	for _, f := range zr.File {
		filesFound[f.Name] = true
	}

	assert.False(t, filesFound["ppt/notesMasters/notesMaster1.xml"])
	assert.False(t, filesFound["ppt/notesSlides/notesSlide1.xml"])

	for _, f := range zr.File {
		if f.Name == "ppt/presentation.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			assert.NotContains(t, string(content), "<p:notesMasterIdLst>")
		}
	}
}

func TestRenderPPTXBulletLeadInAndWholeLineBold(t *testing.T) {
	md := `# Bullet Formatting

- **Lead**: text
- **Bold Item**
- Plain bullet
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	require.Len(t, deck.Slides, 1)

	pptxBytes, err := Render(deck)
	require.NoError(t, err)

	zr, err := zip.NewReader(bytes.NewReader(pptxBytes), int64(len(pptxBytes)))
	require.NoError(t, err)

	var slideXML string
	for _, f := range zr.File {
		if f.Name == "ppt/slides/slide1.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			slideXML = string(content)
		}
	}
	require.NotEmpty(t, slideXML)

	// Bold lead-in bullet splits into bold lead run (Blitz primary) and regular body run (Blitz on-surface).
	assert.Contains(t, slideXML, `<a:rPr sz="1750" b="1"><a:solidFill><a:srgbClr val="0B57D0"/></a:solidFill><a:latin typeface="Helvetica Neue"/></a:rPr><a:t xml:space="preserve">Lead: </a:t>`)
	assert.Contains(t, slideXML, `<a:rPr sz="1750" b="0"><a:solidFill><a:srgbClr val="1F1F1F"/></a:solidFill><a:latin typeface="Helvetica Neue"/></a:rPr><a:t>text</a:t>`)
	assert.Contains(t, slideXML, `<a:lnSpc><a:spcPct val="118000"/></a:lnSpc><a:spcBef><a:spcPts val="1300"/></a:spcBef><a:buFont typeface="Arial"/><a:buChar char="•"/>`)

	// Whole-line bold strips surrounding markdown asterisks cleanly.
	assert.Contains(t, slideXML, `<a:t>Bold Item</a:t>`)
	assert.NotContains(t, slideXML, "**Bold Item**")
	assert.Contains(t, slideXML, `<a:t>Plain bullet</a:t>`)
	assertValidOpenXML(t, pptxBytes)
}

func TestRenderPPTXAspectRatio4x3(t *testing.T) {
	md := `---
title: "Standard 4:3 Deck"
aspect_ratio: "4:3"
---

# Classic Slide
- Standard screen ratio
`

	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	assert.Equal(t, "4:3", deck.AspectRatio)
	w, h := deck.DimensionsEMU()
	assert.Equal(t, int64(9144000), w)
	assert.Equal(t, int64(6858000), h)

	pptxBytes, err := Render(deck)
	require.NoError(t, err)
	assertValidOpenXML(t, pptxBytes)

	zr, err := zip.NewReader(bytes.NewReader(pptxBytes), int64(len(pptxBytes)))
	require.NoError(t, err)

	var presXML string
	for _, f := range zr.File {
		if f.Name == "ppt/presentation.xml" {
			rc, err := f.Open()
			require.NoError(t, err)
			content, err := io.ReadAll(rc)
			rc.Close()
			require.NoError(t, err)
			presXML = string(content)
		}
	}
	require.NotEmpty(t, presXML)
	assert.Contains(t, presXML, `<p:sldSz cx="9144000" cy="6858000" type="screen4x3"/>`)
}
