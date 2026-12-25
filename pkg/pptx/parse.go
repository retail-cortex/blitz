// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"bytes"
	"cmp"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	layoutRegex   = regexp.MustCompile(`(?i)<!--\s*layout:\s*([a-zA-Z0-9_-]+)\s*-->`)
	noteTagRegex  = regexp.MustCompile(`(?is)<!--\s*notes?:\s*(.*?)\s*-->`)
	bgTagRegex    = regexp.MustCompile(`(?i)<!--\s*bg:\s*(#[a-fA-F0-9]{3,8}|[a-zA-Z]+)\s*-->`)
	imageTagRegex = regexp.MustCompile(`(?i)<!--\s*image:\s*([^\s>]+)\s*-->`)
	h1Regex       = regexp.MustCompile(`(?m)^\s*#\s+(.+)$`)
	h2Regex       = regexp.MustCompile(`(?m)^\s*##\s+(.+)$`)
	h3Regex       = regexp.MustCompile(`(?m)^\s*###\s+(.+)$`)
	bulletRegex   = regexp.MustCompile(`(?m)^\s*[-*+]\s+(.+)$`)
	numListRegex  = regexp.MustCompile(`(?m)^\s*\d+\.\s+(.+)$`)
	quoteRegex    = regexp.MustCompile(`(?m)^\s*>\s*(.+)$`)
)

type deckFrontmatter struct {
	Title       string `yaml:"title"`
	Subtitle    string `yaml:"subtitle"`
	Author      string `yaml:"author"`
	Date        string `yaml:"date"`
	Ratio       string `yaml:"ratio"`
	AspectRatio string `yaml:"aspect_ratio"`
	Theme       string `yaml:"theme"`
	DarkMode    *bool  `yaml:"dark_mode"`
	Dark        *bool  `yaml:"dark"`
}

// ParseMarkdown converts a Markdown presentation document into a structured SlideDeck.
func ParseMarkdown(src []byte, opts ...ParseOption) (*SlideDeck, error) {
	deck := &SlideDeck{
		AspectRatio:  "16:9",
		Theme:        DefaultBrandTheme(),
		CreationTime: time.Now().UTC(),
	}

	for _, opt := range opts {
		opt(deck)
	}

	s := strings.ReplaceAll(string(src), "\r\n", "\n")

	// Check for leading YAML frontmatter
	if strings.HasPrefix(strings.TrimSpace(s), "---") {
		trimmed := strings.TrimSpace(s)
		trimmed = strings.TrimPrefix(trimmed, "---")
		if idx := strings.Index(trimmed, "\n---"); idx >= 0 {
			fmBytes := []byte(trimmed[:idx])
			var fm deckFrontmatter
			if err := yaml.Unmarshal(fmBytes, &fm); err == nil {
				if fm.Title != "" {
					deck.Title = fm.Title
				}
				if fm.Subtitle != "" {
					deck.Subtitle = fm.Subtitle
				}
				if fm.Author != "" {
					deck.Author = fm.Author
				}
				if fm.Date != "" {
					deck.Date = fm.Date
				}
				ratio := cmp.Or(fm.AspectRatio, fm.Ratio)
				if ratio == "4:3" || ratio == "16:9" {
					deck.AspectRatio = ratio
				}
				if (fm.DarkMode != nil && *fm.DarkMode) || (fm.Dark != nil && *fm.Dark) {
					deck.Theme = DarkBrandTheme()
				}
			}
			s = trimmed[idx+4:]
		}
	}

	// Split slides by horizontal rule delimiters: \n---\n
	rawSlides := splitSlideChunks(s)
	slideIndex := 1
	for _, chunk := range rawSlides {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		slide := parseSingleSlide(chunk, slideIndex, len(deck.Slides) == 0)
		if slide.Title != "" || len(slide.Bullets) > 0 || len(slide.Columns) > 0 || len(slide.Metrics) > 0 || slide.QuoteText != "" {
			deck.Slides = append(deck.Slides, slide)
			if deck.Title == "" && slide.Layout == LayoutTitle && slide.Title != "" {
				deck.Title = slide.Title
			}
			slideIndex++
		}
	}

	if len(deck.Slides) == 0 {
		// Provide at least a blank title slide if document was empty
		deck.Slides = append(deck.Slides, Slide{
			Index:  1,
			Layout: LayoutTitle,
			Title:  cmp.Or(deck.Title, "Presentation"),
		})
	}

	return deck, nil
}

// ParseOption configures slide parsing.
type ParseOption func(*SlideDeck)

// WithTheme overrides the initial brand theme for the slide deck.
func WithTheme(theme BrandTheme) ParseOption {
	return func(d *SlideDeck) {
		d.Theme = theme
	}
}

// splitSlideChunks separates markdown content by slide delimiter ---
func splitSlideChunks(s string) []string {
	var chunks []string
	lines := strings.Split(s, "\n")
	var current bytes.Buffer

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" || trimmed == "***" || trimmed == "___" {
			if current.Len() > 0 {
				chunks = append(chunks, current.String())
				current.Reset()
			}
		} else {
			current.WriteString(line)
			current.WriteString("\n")
		}
	}
	if current.Len() > 0 {
		chunks = append(chunks, current.String())
	}
	return chunks
}

func parseSingleSlide(raw string, index int, isFirst bool) Slide {
	slide := Slide{
		Index:        index,
		BodyMarkdown: raw,
	}

	// 1. Extract speaker notes
	if matches := noteTagRegex.FindStringSubmatch(raw); len(matches) > 1 {
		slide.SpeakerNotes = strings.TrimSpace(matches[1])
		raw = noteTagRegex.ReplaceAllString(raw, "")
	} else if idx := strings.Index(raw, "\nNote:"); idx >= 0 {
		slide.SpeakerNotes = strings.TrimSpace(raw[idx+6:])
		raw = raw[:idx]
	} else if idx := strings.Index(raw, "\nNotes:"); idx >= 0 {
		slide.SpeakerNotes = strings.TrimSpace(raw[idx+7:])
		raw = raw[:idx]
	}

	// 2. Extract visual directives (layout, background, image)
	if m := layoutRegex.FindStringSubmatch(raw); len(m) > 1 {
		slide.Layout = LayoutType(strings.ToLower(m[1]))
		raw = layoutRegex.ReplaceAllString(raw, "")
	}
	if m := bgTagRegex.FindStringSubmatch(raw); len(m) > 1 {
		slide.BackgroundColor = m[1]
		raw = bgTagRegex.ReplaceAllString(raw, "")
	}
	if m := imageTagRegex.FindStringSubmatch(raw); len(m) > 1 {
		slide.ImagePath = m[1]
		raw = imageTagRegex.ReplaceAllString(raw, "")
	}

	// 3. Extract Titles (H1, H2)
	h1Matches := h1Regex.FindStringSubmatch(raw)
	h2Matches := h2Regex.FindStringSubmatch(raw)

	if len(h1Matches) > 1 {
		slide.Title = cleanMarkdownLine(h1Matches[1])
	}
	if len(h2Matches) > 1 {
		slide.Subhead = cleanMarkdownLine(h2Matches[1])
	}

	// Infer layout if not explicitly declared
	if slide.Layout == "" {
		if isFirst && slide.Title != "" && len(bulletRegex.FindAllString(raw, -1)) == 0 {
			slide.Layout = LayoutTitle
		} else if strings.Contains(raw, "|||") || strings.Contains(raw, "<!-- column -->") {
			slide.Layout = LayoutSplit
		} else if len(quoteRegex.FindAllString(raw, -1)) > 0 && len(bulletRegex.FindAllString(raw, -1)) == 0 {
			slide.Layout = LayoutQuote
		} else if isMetricsContent(raw) {
			slide.Layout = LayoutMetrics
		} else if len(h1Matches) > 1 && len(h2Matches) <= 1 && len(bulletRegex.FindAllString(raw, -1)) == 0 && len(strings.Split(strings.TrimSpace(raw), "\n")) <= 3 {
			slide.Layout = LayoutSection
		} else {
			slide.Layout = LayoutContent
		}
	}

	// 4. Parse content based on layout
	switch slide.Layout {
	case LayoutTitle:
		if slide.Title == "" && slide.Subhead != "" {
			slide.Title = slide.Subhead
			slide.Subhead = ""
		}

	case LayoutSplit:
		slide.Columns = parseSplitColumns(raw)

	case LayoutMetrics:
		slide.Metrics = parseMetricCards(raw)

	case LayoutQuote:
		slide.QuoteText, slide.QuoteAuthor = parseQuote(raw)

	default:
		// LayoutContent / LayoutSection
		slide.Bullets = parseBullets(raw)
	}

	return slide
}

func parseBullets(raw string) []string {
	var bullets []string
	lines := strings.Split(raw, "\n")
	for _, l := range lines {
		trimmed := strings.TrimSpace(l)
		if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ") || strings.HasPrefix(trimmed, "+ ") {
			bullets = append(bullets, cleanMarkdownLine(trimmed[2:]))
		} else if m := numListRegex.FindStringSubmatch(trimmed); len(m) > 1 {
			bullets = append(bullets, cleanMarkdownLine(m[1]))
		}
	}
	return bullets
}

func parseSplitColumns(raw string) []Column {
	parts := strings.Split(raw, "|||")
	if len(parts) < 2 {
		parts = strings.Split(raw, "<!-- column -->")
	}
	var cols []Column
	for _, p := range parts {
		p = strings.TrimSpace(p)
		hMatch := h2Regex.FindStringSubmatch(p)
		if len(hMatch) == 0 {
			hMatch = h3Regex.FindStringSubmatch(p)
		}
		header := ""
		if len(hMatch) > 1 {
			header = cleanMarkdownLine(hMatch[1])
		}
		bullets := parseBullets(p)
		cols = append(cols, Column{
			Header:  header,
			Content: p,
			Items:   bullets,
		})
	}
	return cols
}

func isMetricsContent(raw string) bool {
	h3s := h3Regex.FindAllString(raw, -1)
	return len(h3s) >= 2 && (strings.Contains(raw, "%") || strings.Contains(raw, "$") || strings.Contains(raw, "k") || strings.Contains(raw, "M") || strings.Contains(raw, "B"))
}

func parseMetricCards(raw string) []MetricCard {
	var cards []MetricCard
	lines := strings.Split(raw, "\n")
	var curVal, curLabel, curDelta string
	var curPos *bool

	flush := func() {
		if curVal != "" {
			cards = append(cards, MetricCard{
				Value:    curVal,
				Label:    curLabel,
				Delta:    curDelta,
				Positive: curPos,
			})
			curVal, curLabel, curDelta = "", "", ""
			curPos = nil
		}
	}

	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "### ") {
			flush()
			curVal = cleanMarkdownLine(strings.TrimPrefix(t, "### "))
		} else if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
			text := cleanMarkdownLine(t[2:])
			if curLabel == "" {
				curLabel = text
			} else if strings.HasPrefix(text, "+") || strings.HasPrefix(text, "-") {
				curDelta = text
				p := strings.HasPrefix(text, "+")
				curPos = &p
			}
		} else if t != "" && !strings.HasPrefix(t, "#") && curVal != "" && curLabel == "" {
			curLabel = t
		}
	}
	flush()
	return cards
}

func parseQuote(raw string) (text, author string) {
	lines := strings.Split(raw, "\n")
	var qb strings.Builder
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, ">") {
			body := strings.TrimSpace(strings.TrimPrefix(t, ">"))
			if strings.HasPrefix(body, "--") || strings.HasPrefix(body, "—") {
				author = strings.TrimSpace(strings.TrimLeft(body, "-— "))
			} else {
				if qb.Len() > 0 {
					qb.WriteString(" ")
				}
				qb.WriteString(body)
			}
		} else if strings.HasPrefix(t, "--") || strings.HasPrefix(t, "—") {
			author = strings.TrimSpace(strings.TrimLeft(t, "-— "))
		}
	}
	return qb.String(), author
}

func cleanMarkdownLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "**")
	s = strings.TrimSuffix(s, "**")
	return strings.TrimSpace(s)
}
