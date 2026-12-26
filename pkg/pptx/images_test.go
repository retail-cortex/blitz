// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 11, G: 87, B: 208, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestFitImageRectPreservesAspectRatio(t *testing.T) {
	wide := makeTestPNG(t, 400, 200)
	x, y, w, h := fitImageRect(100, 50, 1000, 1000, wide)
	assert.Equal(t, int64(1000), w)
	assert.Equal(t, int64(500), h)
	assert.Equal(t, int64(100), x)
	assert.Equal(t, int64(300), y)

	tall := makeTestPNG(t, 200, 400)
	tx, ty, tw, th := fitImageRect(100, 50, 1000, 1000, tall)
	assert.Equal(t, int64(500), tw)
	assert.Equal(t, int64(1000), th)
	assert.Equal(t, int64(350), tx)
	assert.Equal(t, int64(50), ty)
}

func TestLoadImagesFromDirSecurityAndFormats(t *testing.T) {
	dir := t.TempDir()
	pngData := makeTestPNG(t, 32, 16)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hero.png"), pngData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "photo.jpg"), pngData, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.webp"), []byte("webp"), 0o644))
	outside := filepath.Join(t.TempDir(), "secret.png")
	require.NoError(t, os.WriteFile(outside, pngData, 0o644))

	deck := &SlideDeck{
		Slides: []Slide{
			{ImagePath: "hero.png"},
			{ImagePath: "photo.jpg"},
			{ImagePath: "../secret.png"},
			{ImagePath: "https://example.com/evil.png"},
			{ImagePath: "bad.webp"},
		},
	}
	LoadImagesFromDir(deck, dir)
	assert.Equal(t, "png", deck.Slides[0].ImageExt)
	assert.Equal(t, pngData, deck.Slides[0].ImageData)
	assert.Equal(t, "jpeg", deck.Slides[1].ImageExt)
	assert.NotEmpty(t, deck.Slides[1].ImageData)
	assert.Empty(t, deck.Slides[2].ImageData, "path traversal must be blocked")
	assert.Empty(t, deck.Slides[3].ImageData, "external URL must be ignored")
	assert.Empty(t, deck.Slides[4].ImageData, "unsupported extension must be ignored")
}

func TestMarkdownImagesPPTXAndHTMLRoundTrip(t *testing.T) {
	dir := t.TempDir()
	hero := makeTestPNG(t, 160, 90)
	arch := makeTestPNG(t, 120, 120)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "assets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "assets", "hero.png"), hero, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "assets", "arch.png"), arch, 0o644))

	md := `---
title: "Visual Deck"
theme: "dark"
---

# Visual Deck
## Built with Blitz
![Hero visual](assets/hero.png)

---
<!-- layout: split -->
# Architecture
## Key Pillars
- Fast pure-Go engine
- Zero external deps
|||
![Architecture diagram](assets/arch.png)

---
# Content With Image
- Clean bullet one
- Clean bullet two
![Supporting chart](assets/hero.png)
`
	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	LoadImagesFromDir(deck, dir)

	assert.Equal(t, "assets/hero.png", deck.Slides[0].ImagePath)
	assert.Equal(t, "Hero visual", deck.Slides[0].ImageAlt)
	assert.Equal(t, "assets/arch.png", deck.Slides[1].Columns[1].ImagePath)
	assert.Empty(t, deck.Slides[1].Columns[1].Items)
	assert.Len(t, deck.Slides[2].Bullets, 2, "image markdown must not become a bullet")

	pptxBytes, err := Render(deck)
	require.NoError(t, err)
	assertValidOpenXML(t, pptxBytes)

	parts := readZipParts(t, pptxBytes)
	assert.Equal(t, hero, parts["ppt/media/image1.png"])
	assert.Equal(t, arch, parts["ppt/media/image2.png"])
	assert.Contains(t, string(parts["ppt/slides/slide1.xml"]), "<p:pic>")
	assert.Contains(t, string(parts["ppt/slides/_rels/slide1.xml.rels"]), `Target="../media/image1.png"`)

	roundTrip, err := ReadPPTX(pptxBytes)
	require.NoError(t, err)
	require.Len(t, roundTrip.Slides, 3)
	assert.Equal(t, hero, roundTrip.Slides[0].ImageData)
	assert.Equal(t, "png", roundTrip.Slides[0].ImageExt)
	assert.Equal(t, arch, roundTrip.Slides[1].Columns[1].ImageData)
	assert.Equal(t, hero, roundTrip.Slides[2].ImageData)

	htmlBytes, err := RenderHTML(deck)
	require.NoError(t, err)
	htmlStr := string(htmlBytes)
	assert.Contains(t, htmlStr, `src="data:image/png;base64,`)
	assert.Contains(t, htmlStr, `alt="Hero visual"`)
	assert.Contains(t, htmlStr, `alt="Architecture diagram"`)
	assert.Contains(t, htmlStr, `class="glass-card content-card content-with-img"`)
	assert.Contains(t, htmlStr, `class="glass-card split-card split-card-img"`)
}

func TestSplitColumnWithBulletsAndImageLayout(t *testing.T) {
	dir := t.TempDir()
	imgData := makeTestPNG(t, 200, 120)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lsp.png"), imgData, 0o644))

	md := `---
title: "LSP Layout"
---
<!-- layout: split -->
# LSP Orchestration
## Language Server
- Backend launches servers cleanly
- Desktop IDE features diagnostics
- Added native Starlark support

![Workspace Resources](lsp.png)
|||
![Full Column Preview](lsp.png)
`
	deck, err := ParseMarkdown([]byte(md))
	require.NoError(t, err)
	LoadImagesFromDir(deck, dir)

	htmlBytes, err := RenderHTML(deck)
	require.NoError(t, err)
	htmlStr := string(htmlBytes)
	assert.Contains(t, htmlStr, `class="glass-card split-card split-card-with-img"`)
	assert.Contains(t, htmlStr, `class="glass-card split-card split-card-img"`)
	assert.Contains(t, htmlStr, `.split-card.split-card-with-img .slide-img-frame`)

	pptxBytes, err := Render(deck)
	require.NoError(t, err)
	assertValidOpenXML(t, pptxBytes)
	parts := readZipParts(t, pptxBytes)
	slideXML := string(parts["ppt/slides/slide1.xml"])
	assert.Contains(t, slideXML, `name="ColBullets0"`)
	assert.Contains(t, slideXML, `name="ColImg0"`)
	assert.Contains(t, slideXML, `name="ColImg1"`)
}
