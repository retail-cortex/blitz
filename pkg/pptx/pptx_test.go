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

	// Validate zip structure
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

	// Read and verify core.xml title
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
	}
}
