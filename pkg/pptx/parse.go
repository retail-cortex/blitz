// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"bytes"
	"cmp"
	"fmt"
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
	mdImageRegex  = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)\)`)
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
	Density     string `yaml:"density"`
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
				if fm.Density != "" {
					d := strings.ToLower(fm.Density)
					if d == "speaker" || d == "reading" {
						deck.Density = DensityMode(d)
					}
				}
				switch strings.ToLower(fm.Theme) {
				case "dark", "slate":
					deck.Theme = DarkBrandTheme()
				case "swiss", "editorial":
					deck.Theme = SwissEditorialTheme()
				case "electric", "studio":
					deck.Theme = ElectricStudioTheme()
				case "navy", "corporate":
					deck.Theme = DefaultBrandTheme()
				default:
					if (fm.DarkMode != nil && *fm.DarkMode) || (fm.Dark != nil && *fm.Dark) {
						deck.Theme = DarkBrandTheme()
					}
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
	// For non-split slides, extract the first Markdown image onto the slide itself.
	if slide.ImagePath == "" && slide.Layout != LayoutSplit && !strings.Contains(raw, "|||") && !strings.Contains(raw, "<!-- column -->") {
		if m := mdImageRegex.FindStringSubmatch(raw); len(m) > 2 {
			slide.ImageAlt = strings.TrimSpace(m[1])
			slide.ImagePath = strings.TrimSpace(m[2])
			raw = mdImageRegex.ReplaceAllString(raw, "")
		}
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
		} else if isTimelineContent(raw) {
			slide.Layout = LayoutTimeline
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

	case LayoutTimeline:
		slide.Steps = parseTimelineSteps(raw)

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
		var imgAlt, imgPath string
		if m := mdImageRegex.FindStringSubmatch(p); len(m) > 2 {
			imgAlt = strings.TrimSpace(m[1])
			imgPath = strings.TrimSpace(m[2])
			p = mdImageRegex.ReplaceAllString(p, "")
		}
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
			Header:    header,
			Content:   p,
			Items:     bullets,
			ImagePath: imgPath,
			ImageAlt:  imgAlt,
		})
	}
	return cols
}

func isMetricsContent(raw string) bool {
	h3s := h3Regex.FindAllString(raw, -1)
	return len(h3s) >= 2 && (strings.Contains(raw, "%") || strings.Contains(raw, "$") || strings.Contains(raw, "k") || strings.Contains(raw, "M") || strings.Contains(raw, "B"))
}

func isTimelineContent(raw string) bool {
	return (strings.Contains(strings.ToLower(raw), "timeline") || strings.Contains(strings.ToLower(raw), "roadmap") || strings.Contains(strings.ToLower(raw), "phase")) && len(numListRegex.FindAllString(raw, -1)) >= 2
}

func parseTimelineSteps(raw string) []TimelineStep {
	var steps []TimelineStep
	lines := strings.Split(raw, "\n")
	stepNum := 1
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if m := numListRegex.FindStringSubmatch(t); len(m) > 1 {
			lead, detail := parseLeadIn(m[1])
			steps = append(steps, TimelineStep{
				Number: stepNum,
				Title:  cmp.Or(lead, fmt.Sprintf("Phase %d", stepNum)),
				Detail: detail,
			})
			stepNum++
		} else if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
			lead, detail := parseLeadIn(t[2:])
			if lead != "" {
				steps = append(steps, TimelineStep{
					Number: stepNum,
					Title:  lead,
					Detail: detail,
				})
				stepNum++
			}
		}
	}
	return steps
}

// parseLeadIn splits "**Lead-in**: Rest of text" or "**Lead-in** - Rest of text"
func parseLeadIn(s string) (leadIn, text string) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "**") {
		rest := strings.TrimPrefix(s, "**")
		if idx := strings.Index(rest, "**"); idx >= 0 {
			lead := strings.TrimSpace(rest[:idx])
			after := strings.TrimSpace(rest[idx+2:])
			after = strings.TrimPrefix(after, ":")
			after = strings.TrimPrefix(after, "-")
			after = strings.TrimPrefix(after, "—")
			return lead, strings.TrimSpace(after)
		}
	}
	return "", s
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

// inlineSegment represents a styled run of text parsed from inline Markdown
// (plain text, **bold**, or `code`).
type inlineSegment struct {
	text string
	bold bool
	code bool
}

// parseInlineSegments splits inline Markdown text into plain, **bold**, and
// `code` segments so both PPTX and HTML renderers style them consistently.
func parseInlineSegments(s string) []inlineSegment {
	var segs []inlineSegment
	var plain strings.Builder
	flush := func() {
		if plain.Len() > 0 {
			segs = append(segs, inlineSegment{text: plain.String()})
			plain.Reset()
		}
	}
	for i := 0; i < len(s); {
		if s[i] == '`' {
			if end := strings.IndexByte(s[i+1:], '`'); end >= 0 {
				flush()
				segs = append(segs, inlineSegment{text: s[i+1 : i+1+end], code: true})
				i += end + 2
				continue
			}
		}
		if strings.HasPrefix(s[i:], "**") {
			if end := strings.Index(s[i+2:], "**"); end >= 0 {
				flush()
				segs = append(segs, inlineSegment{text: s[i+2 : i+2+end], bold: true})
				i += end + 4
				continue
			}
		}
		plain.WriteByte(s[i])
		i++
	}
	flush()
	return segs
}

func cleanMarkdownLine(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") && strings.Count(s, "**") == 2 {
		s = strings.TrimPrefix(s, "**")
		s = strings.TrimSuffix(s, "**")
	}
	return strings.TrimSpace(s)
}
