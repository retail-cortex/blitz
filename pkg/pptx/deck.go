// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package pptx provides pure-Go PowerPoint (.pptx, Office Open XML) and
// standalone responsive HTML presentation slide deck generation.
package pptx

import "time"

// LayoutType identifies the visual and structural layout of a slide.
type LayoutType string

const (
	// LayoutTitle is the primary presentation title slide (centered headline, subtitle, metadata).
	LayoutTitle LayoutType = "title"
	// LayoutSection is a section divider or milestone transition slide.
	LayoutSection LayoutType = "section"
	// LayoutContent is the standard single-column content slide with title and bullets.
	LayoutContent LayoutType = "content"
	// LayoutSplit is a side-by-side two-column slide (comparison, code vs text, pros/cons).
	LayoutSplit LayoutType = "split"
	// LayoutMetrics is a slide featuring KPI or metric callout cards.
	LayoutMetrics LayoutType = "metrics"
	// LayoutQuote is an emphasized quote callout with attribution.
	LayoutQuote LayoutType = "quote"
	// LayoutTable is a slide dominated by a structured data table.
	LayoutTable LayoutType = "table"
)

// MetricCard represents a prominent KPI number callout on a metrics slide.
type MetricCard struct {
	Value    string
	Label    string
	Delta    string
	Positive *bool // nil: neutral, true: green/up, false: red/down
}

// Column represents one side of a two-column split layout.
type Column struct {
	Header  string
	Content string
	Items   []string
}

// Slide represents a single presentation slide.
type Slide struct {
	Index   int
	Layout  LayoutType
	Title   string
	Subhead string

	// Body content
	Bullets []string
	Columns []Column
	Metrics []MetricCard

	// Quote layout specific
	QuoteText   string
	QuoteAuthor string

	// Raw markdown body for rich rendering
	BodyMarkdown string

	// Speaker notes for presenter view and PowerPoint notesSlides
	SpeakerNotes string

	// Optional slide-specific visual overrides
	BackgroundColor string
	TextColor       string
	AccentColor     string
	ImagePath       string
	ImageData       []byte
	ImageExt        string
}

// BrandTheme encapsulates visual branding design tokens for slides.
type BrandTheme struct {
	Name            string `json:"name"`
	PrimaryColor    string `json:"primary_color"`    // e.g. "#1B365D"
	SecondaryColor  string `json:"secondary_color"`  // e.g. "#4A90E2"
	AccentColor     string `json:"accent_color"`     // e.g. "#F5A623"
	BackgroundColor string `json:"background_color"` // e.g. "#FFFFFF" or "#0F172A"
	SurfaceColor    string `json:"surface_color"`    // e.g. "#F8FAFC" or "#1E293B"
	TextColor       string `json:"text_color"`       // e.g. "#0F172A" or "#F8FAFC"
	TextMutedColor  string `json:"text_muted_color"` // e.g. "#64748B" or "#94A3B8"
	FontHeading     string `json:"font_heading"`     // e.g. "Calibri" or "Inter"
	FontBody        string `json:"font_body"`        // e.g. "Calibri" or "Roboto"
	DarkMode        bool   `json:"dark_mode"`

	LogoPath string `json:"logo_path,omitempty"`
	LogoData []byte `json:"-"`
	LogoExt  string `json:"-"`
}

// DefaultBrandTheme returns an accessible, high-contrast default presentation theme.
func DefaultBrandTheme() BrandTheme {
	return BrandTheme{
		Name:            "Modern Navy",
		PrimaryColor:    "#0F2027",
		SecondaryColor:  "#203A43",
		AccentColor:     "#2C5364",
		BackgroundColor: "#FFFFFF",
		SurfaceColor:    "#F4F6F9",
		TextColor:       "#1A202C",
		TextMutedColor:  "#718096",
		FontHeading:     "Calibri",
		FontBody:        "Calibri",
		DarkMode:        false,
	}
}

// DarkBrandTheme returns a high-impact dark mode presentation theme.
func DarkBrandTheme() BrandTheme {
	return BrandTheme{
		Name:            "Dark Modern",
		PrimaryColor:    "#6366F1",
		SecondaryColor:  "#818CF8",
		AccentColor:     "#38BDF8",
		BackgroundColor: "#0F172A",
		SurfaceColor:    "#1E293B",
		TextColor:       "#F8FAFC",
		TextMutedColor:  "#94A3B8",
		FontHeading:     "Calibri",
		FontBody:        "Calibri",
		DarkMode:        true,
	}
}

// SlideDeck represents an entire parsed presentation.
type SlideDeck struct {
	Title        string
	Subtitle     string
	Author       string
	Date         string
	AspectRatio  string // "16:9" (default) or "4:3"
	Theme        BrandTheme
	Slides       []Slide
	CreationTime time.Time
}

// WidthEMU and HeightEMU return the slide geometry in English Metric Units (EMU).
// 1 inch = 914400 EMUs, 1 twip = 635 EMUs.
func (d *SlideDeck) DimensionsEMU() (int64, int64) {
	if d.AspectRatio == "4:3" {
		return 9144000, 6858000 // 10 x 7.5 inches
	}
	// 16:9 widescreen: 13.333 x 7.5 inches
	return 12192000, 6858000
}
