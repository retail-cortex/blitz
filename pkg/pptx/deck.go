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
	// LayoutTimeline is a process / milestone timeline sequence slide.
	LayoutTimeline LayoutType = "timeline"
	// LayoutTable is a slide dominated by a structured data table.
	LayoutTable LayoutType = "table"
)

// DensityMode determines the information density and typographic scale of the deck.
type DensityMode string

const (
	// DensitySpeaker is designed for live presenting: 1 core idea per slide, large type, generous whitespace.
	DensitySpeaker DensityMode = "speaker"
	// DensityReading is designed for async reading / document decks: structured cards, tables, annotations.
	DensityReading DensityMode = "reading"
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
	Header    string
	Content   string
	Items     []string
	ImagePath string
	ImageAlt  string
	ImageData []byte
	ImageExt  string
}

// TimelineStep represents a sequential step in a process or roadmap slide.
type TimelineStep struct {
	Number int
	Title  string
	Detail string
	Badge  string
}

// BulletItem represents a structured bullet point with optional bold lead-in emphasis.
type BulletItem struct {
	LeadIn string // e.g. "Core Engine:"
	Text   string // e.g. "sub-5ms orchestration"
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
	Steps   []TimelineStep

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
	ImageAlt        string
	ImageData       []byte
	ImageExt        string
}

// BrandTheme encapsulates visual branding design tokens for slides.
type BrandTheme struct {
	Name            string `json:"name"`
	PrimaryColor    string `json:"primary_color"`    // e.g. "#0B57D0"
	SecondaryColor  string `json:"secondary_color"`  // e.g. "#00838F"
	AccentColor     string `json:"accent_color"`     // e.g. "#1A73E8"
	BackgroundColor string `json:"background_color"` // e.g. "#EBF0F7" or "#0B0E15"
	SurfaceColor    string `json:"surface_color"`    // e.g. "#FFFFFF" or "#161A23"
	BorderColor     string `json:"border_color,omitempty"`
	CodeBGColor     string `json:"code_bg_color,omitempty"`
	GlowAColor      string `json:"glow_a_color,omitempty"`
	GlowBColor      string `json:"glow_b_color,omitempty"`
	GlowCColor      string `json:"glow_c_color,omitempty"`
	TextColor       string `json:"text_color"`       // e.g. "#1F1F1F" or "#E3E3E3"
	TextMutedColor  string `json:"text_muted_color"` // e.g. "#444746" or "#A8B0BA"
	FontHeading     string `json:"font_heading"`     // e.g. "Helvetica Neue" or "Inter"
	FontBody        string `json:"font_body"`        // e.g. "Helvetica Neue" or "Roboto"
	DarkMode        bool   `json:"dark_mode"`

	LogoPath string `json:"logo_path,omitempty"`
	LogoData []byte `json:"-"`
	LogoExt  string `json:"-"`
}

func (t BrandTheme) borderHex() string {
	if t.BorderColor != "" {
		return hexVal(t.BorderColor)
	}
	if t.DarkMode {
		return "2B3242"
	}
	return "CBD5E1"
}

func (t BrandTheme) borderCSS() string {
	if t.BorderColor != "" {
		return t.BorderColor
	}
	if t.DarkMode {
		return "rgba(255, 255, 255, 0.12)"
	}
	return "rgba(110, 122, 145, 0.28)"
}

func (t BrandTheme) codeBGHex() string {
	if t.CodeBGColor != "" {
		return hexVal(t.CodeBGColor)
	}
	if t.DarkMode {
		return "212734"
	}
	return "E9EEF6"
}

func (t BrandTheme) codeBGCSS() string {
	if t.CodeBGColor != "" {
		return t.CodeBGColor
	}
	if t.DarkMode {
		return "#212734"
	}
	return "#E9EEF6"
}

func (t BrandTheme) glowA() string {
	if t.GlowAColor != "" {
		return t.GlowAColor
	}
	if t.DarkMode {
		return "#1B2D5E"
	}
	return "#BCD2FB"
}

func (t BrandTheme) glowB() string {
	if t.GlowBColor != "" {
		return t.GlowBColor
	}
	if t.DarkMode {
		return "#33205A"
	}
	return "#DDD0FB"
}

func (t BrandTheme) glowC() string {
	if t.GlowCColor != "" {
		return t.GlowCColor
	}
	if t.DarkMode {
		return "#0F3A36"
	}
	return "#C2E6D4"
}

func (t BrandTheme) onPrimaryHex() string {
	pLum := relativeLuminance(t.PrimaryColor)
	if contrastRatio(pLum, relativeLuminance("#FFFFFF")) >= contrastRatio(pLum, relativeLuminance("#062E6F")) {
		return "FFFFFF"
	}
	return "062E6F"
}

func (t BrandTheme) codeFG() string {
	if t.DarkMode {
		return hexVal(cmpOr(t.AccentColor, "#7FCFFF"))
	}
	return hexVal(cmpOr(t.PrimaryColor, "#0B57D0"))
}

func cmpOr(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

// Curated Blitz Aesthetic Presets (aligned with pkg/webui/src/m3.css & glass.css)

// DefaultBrandTheme returns Blitz's signature Light theme (Google Blue -> Teal
// accent over luminous frosted surfaces and subtle blue/violet/mint glows).
func DefaultBrandTheme() BrandTheme {
	return BrandTheme{
		Name:            "Blitz Light",
		PrimaryColor:    "#0B57D0",
		SecondaryColor:  "#00838F",
		AccentColor:     "#1A73E8",
		BackgroundColor: "#EDF2F8",
		SurfaceColor:    "#FFFFFF",
		BorderColor:     "#CBD5E1",
		CodeBGColor:     "#E9EEF6",
		GlowAColor:      "#BCD2FB",
		GlowBColor:      "#DDD0FB",
		GlowCColor:      "#C2E6D4",
		TextColor:       "#1F1F1F",
		TextMutedColor:  "#444746",
		FontHeading:     "Helvetica Neue",
		FontBody:        "Helvetica Neue",
		DarkMode:        false,
	}
}

// DarkBrandTheme returns Blitz's signature Dark theme (obsidian glass with
// luminous sky-blue, cyan, and mint accents over deep indigo/violet/teal glows).
func DarkBrandTheme() BrandTheme {
	return BrandTheme{
		Name:            "Blitz Dark",
		PrimaryColor:    "#A8C7FA",
		SecondaryColor:  "#6DD58C",
		AccentColor:     "#7FCFFF",
		BackgroundColor: "#0B0E15",
		SurfaceColor:    "#161A23",
		BorderColor:     "#2C3344",
		CodeBGColor:     "#222836",
		GlowAColor:      "#1B2D5E",
		GlowBColor:      "#33205A",
		GlowCColor:      "#0F3A36",
		TextColor:       "#E3E3E3",
		TextMutedColor:  "#A8B0BA",
		FontHeading:     "Helvetica Neue",
		FontBody:        "Helvetica Neue",
		DarkMode:        true,
	}
}

// SwissEditorialTheme returns a minimalist, typography-led editorial theme.
func SwissEditorialTheme() BrandTheme {
	return BrandTheme{
		Name:            "Swiss Editorial",
		PrimaryColor:    "#18181B",
		SecondaryColor:  "#E11D48",
		AccentColor:     "#BE123C",
		BackgroundColor: "#F8F8FA",
		SurfaceColor:    "#FFFFFF",
		BorderColor:     "#E4E4E7",
		CodeBGColor:     "#F1F1F4",
		GlowAColor:      "#FECDD3",
		GlowBColor:      "#E4E4E7",
		GlowCColor:      "#FFE4E6",
		TextColor:       "#18181B",
		TextMutedColor:  "#52525B",
		FontHeading:     "Georgia",
		FontBody:        "Helvetica Neue",
		DarkMode:        false,
	}
}

// ElectricStudioTheme returns an energetic creative studio theme with vibrant neon accents.
func ElectricStudioTheme() BrandTheme {
	return BrandTheme{
		Name:            "Electric Studio",
		PrimaryColor:    "#34D399",
		SecondaryColor:  "#A78BFA",
		AccentColor:     "#FBBF24",
		BackgroundColor: "#090A0F",
		SurfaceColor:    "#141720",
		BorderColor:     "#2A2F40",
		CodeBGColor:     "#1E2331",
		GlowAColor:      "#064E3B",
		GlowBColor:      "#3B0764",
		GlowCColor:      "#78350F",
		TextColor:       "#F4F4F5",
		TextMutedColor:  "#A1A1AA",
		FontHeading:     "Helvetica Neue",
		FontBody:        "Helvetica Neue",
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
	Density      DensityMode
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
