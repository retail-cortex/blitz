// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"fmt"

	"github.com/retail-cortex/blitz/pkg/pptx"
	"google.golang.org/adk/v2/tool"
)

// ExportPptxOutputPath is where export_pptx writes: output, or path with
// its extension replaced by .pptx ("" with neither).
func ExportPptxOutputPath(p, output string) string { return exportOutputPath(p, output, ".pptx") }

// ExportHTMLSlidesOutputPath is where export_html_slides writes: output, or path with
// its extension replaced by .html ("" with neither).
func ExportHTMLSlidesOutputPath(p, output string) string { return exportOutputPath(p, output, ".html") }

// NewExportPptxTool creates an approval-gated tool that renders Markdown presentations
// as a 16:9 widescreen PowerPoint (.pptx) file beside it (or at output), automatically
// detecting and applying workspace branding when available.
func NewExportPptxTool(ws *Workspace, hooks *Hooks) (tool.Tool, error) {
	return newExportTool(ws, hooks, exportFormat{
		name: "export_pptx", ext: ".pptx", noun: "PowerPoint presentation",
		description: "Create a modern 16:9 widescreen PowerPoint presentation (.pptx) from Markdown (using --- slide dividers, headers, bullet points, metrics, quotes, and <!-- note: ... --> speaker notes). Automatically detects and applies workspace branding or theme tokens.",
		render: func(md []byte, readImage func(string) ([]byte, error)) ([]byte, string, int, error) {
			brand, _ := pptx.DetectBrand(ws.Dir())
			deck, err := pptx.ParseMarkdown(md, pptx.WithTheme(brand))
			if err != nil {
				return nil, "", 0, fmt.Errorf("parse slides: %w", err)
			}
			pptx.LoadImages(deck, readImage)
			data, err := pptx.Render(deck)
			if err != nil {
				return nil, "", 0, fmt.Errorf("render pptx: %w", err)
			}
			size := fmt.Sprintf("%d slides, %s", len(deck.Slides), humanSize(len(data)))
			return data, size, len(deck.Slides), nil
		},
	})
}

// NewExportHTMLSlidesTool creates an approval-gated tool that renders Markdown presentations
// as an interactive, standalone 16:9 responsive HTML presentation with speaker notes,
// presenter mode [P], overview grid [O], and offline CSS.
func NewExportHTMLSlidesTool(ws *Workspace, hooks *Hooks) (tool.Tool, error) {
	return newExportTool(ws, hooks, exportFormat{
		name: "export_html_slides", ext: ".html", noun: "HTML slide presentation",
		description: "Create a standalone responsive 16:9 HTML slide deck from Markdown (with interactive keyboard navigation, presenter mode [P], overview grid [O], speaker notes, and offline CSS). Automatically applies workspace branding.",
		render: func(md []byte, readImage func(string) ([]byte, error)) ([]byte, string, int, error) {
			brand, _ := pptx.DetectBrand(ws.Dir())
			deck, err := pptx.ParseMarkdown(md, pptx.WithTheme(brand))
			if err != nil {
				return nil, "", 0, fmt.Errorf("parse slides: %w", err)
			}
			pptx.LoadImages(deck, readImage)
			data, err := pptx.RenderHTML(deck)
			if err != nil {
				return nil, "", 0, fmt.Errorf("render html slides: %w", err)
			}
			size := fmt.Sprintf("%d slides, %s", len(deck.Slides), humanSize(len(data)))
			return data, size, len(deck.Slides), nil
		},
	})
}
