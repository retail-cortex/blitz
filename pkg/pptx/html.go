// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

// RenderHTML produces a self-contained, responsive 16:9 HTML slide deck styled
// with Blitz's Material 3 and glass design tokens, presenter view, overview
// grid, working Light/Dark theme toggle, and inline Markdown code/bold runs.
func RenderHTML(deck *SlideDeck) ([]byte, error) {
	if len(deck.Slides) == 0 {
		return nil, fmt.Errorf("cannot render empty slide deck")
	}

	theme := deck.Theme
	title := html.EscapeString(cmp.Or(deck.Title, "Presentation"))

	var slidesHTML strings.Builder
	for i, s := range deck.Slides {
		slidesHTML.WriteString(renderSingleSlideHTML(s, deck, i+1, len(deck.Slides), i == 0))
	}

	notesMap := make(map[string]string, len(deck.Slides))
	for i, s := range deck.Slides {
		notesMap[fmt.Sprintf("%d", i)] = s.SpeakerNotes
	}
	notesBytes, err := json.Marshal(notesMap)
	if err != nil {
		return nil, fmt.Errorf("encode speaker notes: %w", err)
	}

	glassEdge := "rgba(255, 255, 255, 0.78)"
	cardShadow := "0 10px 34px rgba(31, 38, 70, 0.12), 0 1px 3px rgba(31, 38, 70, 0.08)"
	if theme.DarkMode {
		glassEdge = "rgba(255, 255, 255, 0.08)"
		cardShadow = "0 14px 40px rgba(0, 0, 0, 0.42), 0 1px 2px rgba(0, 0, 0, 0.35)"
	}

	styles := fmt.Sprintf(htmlDeckStyles,
		theme.FontHeading, theme.FontBody,
		theme.PrimaryColor, theme.SecondaryColor, theme.AccentColor, "#"+theme.onPrimaryHex(),
		theme.BackgroundColor, theme.SurfaceColor, theme.borderCSS(),
		theme.TextColor, theme.TextMutedColor,
		theme.codeBGCSS(), "#"+theme.codeFG(),
		theme.glowA(), theme.glowB(), theme.glowC(),
		glassEdge, cardShadow,
	)
	script := fmt.Sprintf(htmlDeckScript, string(notesBytes), theme.DarkMode)

	out := fmt.Sprintf(`<!DOCTYPE html>
<html lang="en" data-theme="deck">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>%s</title>
<style>%s</style>
</head>
<body>
<div id="edit-badge">Edit Mode Active (Press E to exit)</div>
<div id="deck-container">
%s  <div id="progress"></div>
</div>
<div id="hud">
  <button id="btn-prev" type="button" aria-label="Previous slide">‹</button>
  <span><span id="hud-index">1</span> / <span id="hud-total">%d</span></span>
  <button id="btn-next" type="button" aria-label="Next slide">›</button>
  <button id="btn-theme" type="button" title="Toggle theme (T)">Theme</button>
  <button id="btn-grid" type="button" title="Overview grid (O)">Grid</button>
  <button id="btn-notes" type="button" title="Presenter view (P)">Notes</button>
</div>
<div id="presenter-modal">
  <div class="pres-header">
    <h2>Presenter View — %s</h2>
    <div class="pres-timer" id="timer">00:00:00</div>
    <div>Slide <span id="pres-cur">1</span> / %d</div>
  </div>
  <div class="pres-preview" id="pres-preview"></div>
  <div class="pres-notes" id="pres-notes-text"><em>No speaker notes for this slide.</em></div>
</div>
<div id="grid-modal"></div>
<script>%s</script>
</body>
</html>`,
		title, styles, slidesHTML.String(), len(deck.Slides), title, len(deck.Slides), script,
	)

	return []byte(out), nil
}

func renderInlineHTML(s string) string {
	var b strings.Builder
	for _, seg := range parseInlineSegments(s) {
		esc := html.EscapeString(seg.text)
		switch {
		case seg.code:
			fmt.Fprintf(&b, `<code class="inline-code">%s</code>`, esc)
		case seg.bold:
			fmt.Fprintf(&b, `<strong>%s</strong>`, esc)
		default:
			b.WriteString(esc)
		}
	}
	return b.String()
}

func renderBulletListHTML(items []string, indent string) string {
	var b strings.Builder
	b.WriteString(indent + "<ul>\n")
	for _, it := range items {
		lead, rest := parseLeadIn(it)
		if lead != "" {
			fmt.Fprintf(&b, `%s  <li><strong>%s:</strong> %s</li>`+"\n", indent, renderInlineHTML(lead), renderInlineHTML(rest))
			continue
		}
		fmt.Fprintf(&b, `%s  <li>%s</li>`+"\n", indent, renderInlineHTML(it))
	}
	b.WriteString(indent + "</ul>\n")
	return b.String()
}

func renderSingleSlideHTML(s Slide, deck *SlideDeck, slideNum, totalSlides int, isFirst bool) string {
	var b strings.Builder
	layoutClass := "layout-" + string(s.Layout)
	activeClass := ""
	if isFirst {
		activeClass = " active"
	}
	fmt.Fprintf(&b, `  <div class="slide %s%s" data-index="%d">`+"\n", layoutClass, activeClass, slideNum)

	switch s.Layout {
	case LayoutTitle:
		renderTitleHTML(&b, s, deck)
	case LayoutSection:
		fmt.Fprintf(&b, `    <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
		if s.Subhead != "" {
			fmt.Fprintf(&b, `    <h2>%s</h2>`+"\n", renderInlineHTML(s.Subhead))
		}
	case LayoutSplit:
		renderSplitHTML(&b, s)
	case LayoutMetrics:
		renderMetricsHTML(&b, s)
	case LayoutQuote:
		renderQuoteHTML(&b, s)
	case LayoutTimeline:
		renderTimelineHTML(&b, s)
	default:
		renderContentHTML(&b, s)
	}

	if s.Layout != LayoutTitle && s.Layout != LayoutSection {
		fmt.Fprintf(&b, `    <div class="slide-footer"><strong>%s</strong><span>%02d / %02d</span></div>`+"\n",
			html.EscapeString(cmp.Or(deck.Title, deck.Theme.Name)), slideNum, totalSlides)
	}
	b.WriteString("  </div>\n")
	return b.String()
}

func renderTitleHTML(b *strings.Builder, s Slide, deck *SlideDeck) {
	src := imageDataURI(s.ImageData, s.ImageExt)
	if src != "" {
		b.WriteString(`    <div class="glass-card title-hero title-with-img">` + "\n")
		b.WriteString(`      <div class="title-copy">` + "\n")
	} else {
		b.WriteString(`    <div class="glass-card title-hero">` + "\n")
	}
	kicker := cmp.Or(deck.Theme.Name, "Presentation")
	if deck.Date != "" {
		kicker += " • " + deck.Date
	}
	fmt.Fprintf(b, `      <div class="title-kicker">%s</div>`+"\n", html.EscapeString(kicker))
	fmt.Fprintf(b, `      <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
	if sub := cmp.Or(s.Subhead, deck.Subtitle); sub != "" {
		fmt.Fprintf(b, `      <div class="subtitle">%s</div>`+"\n", renderInlineHTML(sub))
	}
	if deck.Author != "" {
		fmt.Fprintf(b, `      <div class="meta">%s</div>`+"\n", html.EscapeString(deck.Author))
	}
	if src != "" {
		b.WriteString("      </div>\n")
		fmt.Fprintf(b, `      <div class="slide-img-frame"><img class="slide-img" src="%s" alt="%s"></div>`+"\n", src, html.EscapeString(cmp.Or(s.ImageAlt, s.Title)))
	}
	b.WriteString("    </div>\n")
}

func renderSplitHTML(b *strings.Builder, s Slide) {
	b.WriteString(`    <div class="header-bar"></div>` + "\n")
	fmt.Fprintf(b, `    <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
	b.WriteString(`    <div class="split-grid">` + "\n")
	for _, col := range s.Columns {
		src := imageDataURI(col.ImageData, col.ImageExt)
		classes := "glass-card split-card"
		if len(col.Items) >= 5 {
			classes += " is-dense"
		}
		if src != "" && len(col.Items) > 0 {
			classes += " split-card-with-img"
		} else if src != "" {
			classes += " split-card-img"
		}
		fmt.Fprintf(b, `      <div class="%s">`+"\n", classes)
		if col.Header != "" {
			fmt.Fprintf(b, `        <h3>%s</h3>`+"\n", renderInlineHTML(col.Header))
		}
		if len(col.Items) > 0 {
			b.WriteString(renderBulletListHTML(col.Items, "        "))
		}
		if src != "" {
			fmt.Fprintf(b, `        <div class="slide-img-frame"><img class="slide-img" src="%s" alt="%s"></div>`+"\n", src, html.EscapeString(cmp.Or(col.ImageAlt, col.Header)))
		}
		b.WriteString("      </div>\n")
	}
	b.WriteString("    </div>\n")
}

func renderMetricsHTML(b *strings.Builder, s Slide) {
	b.WriteString(`    <div class="header-bar"></div>` + "\n")
	fmt.Fprintf(b, `    <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
	cols := min(max(len(s.Metrics), 1), 4)
	fmt.Fprintf(b, `    <div class="metrics-grid" style="--metric-cols:%d">`+"\n", cols)
	for _, m := range s.Metrics {
		b.WriteString(`      <div class="glass-card metric-card">` + "\n")
		fmt.Fprintf(b, `        <div class="metric-val">%s</div>`+"\n", html.EscapeString(m.Value))
		fmt.Fprintf(b, `        <div class="metric-lbl">%s</div>`+"\n", renderInlineHTML(m.Label))
		if m.Delta != "" {
			deltaClass := "pos"
			if m.Positive != nil && !*m.Positive {
				deltaClass = "neg"
			}
			fmt.Fprintf(b, `        <div class="metric-delta %s">%s</div>`+"\n", deltaClass, html.EscapeString(m.Delta))
		}
		b.WriteString("      </div>\n")
	}
	b.WriteString("    </div>\n")
}

func renderQuoteHTML(b *strings.Builder, s Slide) {
	b.WriteString(`    <div class="header-bar"></div>` + "\n")
	if s.Title != "" {
		fmt.Fprintf(b, `    <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
	}
	b.WriteString(`    <div class="glass-card quote-box">` + "\n")
	b.WriteString(`      <div class="quote-glyph">“</div>` + "\n")
	fmt.Fprintf(b, `      <div class="quote-text">%s</div>`+"\n", renderInlineHTML(s.QuoteText))
	if s.QuoteAuthor != "" {
		fmt.Fprintf(b, `      <div class="quote-author">— %s</div>`+"\n", html.EscapeString(s.QuoteAuthor))
	}
	b.WriteString("    </div>\n")
}

func renderTimelineHTML(b *strings.Builder, s Slide) {
	b.WriteString(`    <div class="header-bar"></div>` + "\n")
	fmt.Fprintf(b, `    <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
	cols := max(len(s.Steps), 1)
	b.WriteString(`    <div class="timeline-wrap">` + "\n")
	fmt.Fprintf(b, `      <div class="timeline-inner" style="--step-cols:%d">`+"\n", cols)
	b.WriteString(`        <div class="timeline-track"></div>` + "\n")
	b.WriteString(`        <div class="timeline-grid">` + "\n")
	for _, st := range s.Steps {
		b.WriteString(`          <div class="timeline-col">` + "\n")
		fmt.Fprintf(b, `            <div class="step-num-badge">%d</div>`+"\n", st.Number)
		b.WriteString(`            <div class="glass-card timeline-step">` + "\n")
		fmt.Fprintf(b, `              <h3>%s</h3>`+"\n", renderInlineHTML(st.Title))
		if st.Detail != "" {
			fmt.Fprintf(b, `              <p>%s</p>`+"\n", renderInlineHTML(st.Detail))
		}
		b.WriteString("            </div>\n")
		b.WriteString("          </div>\n")
	}
	b.WriteString("        </div>\n")
	b.WriteString("      </div>\n")
	b.WriteString("    </div>\n")
}

func renderContentHTML(b *strings.Builder, s Slide) {
	b.WriteString(`    <div class="header-bar"></div>` + "\n")
	fmt.Fprintf(b, `    <h1>%s</h1>`+"\n", renderInlineHTML(s.Title))
	dense := ""
	if len(s.Bullets) >= 6 {
		dense = " is-dense"
	}
	src := imageDataURI(s.ImageData, s.ImageExt)
	if src != "" && len(s.Bullets) > 0 {
		fmt.Fprintf(b, `    <div class="glass-card content-card content-with-img%s">`+"\n", dense)
		b.WriteString(renderBulletListHTML(s.Bullets, "      "))
		fmt.Fprintf(b, `      <div class="slide-img-frame"><img class="slide-img" src="%s" alt="%s"></div>`+"\n", src, html.EscapeString(cmp.Or(s.ImageAlt, s.Title)))
		b.WriteString("    </div>\n")
		return
	}
	fmt.Fprintf(b, `    <div class="glass-card content-card%s">`+"\n", dense)
	if len(s.Bullets) > 0 {
		b.WriteString(renderBulletListHTML(s.Bullets, "      "))
	}
	if src != "" {
		fmt.Fprintf(b, `      <div class="slide-img-frame"><img class="slide-img" src="%s" alt="%s"></div>`+"\n", src, html.EscapeString(cmp.Or(s.ImageAlt, s.Title)))
	}
	b.WriteString("    </div>\n")
}
