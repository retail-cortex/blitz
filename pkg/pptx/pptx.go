// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"archive/zip"
	"bytes"
	"cmp"
	"fmt"
	"strings"
	"time"
)

// Render writes a SlideDeck as Office Open XML (.pptx) file bytes.
func Render(deck *SlideDeck) ([]byte, error) {
	if len(deck.Slides) == 0 {
		return nil, fmt.Errorf("cannot render empty slide deck")
	}

	w, h := deck.DimensionsEMU()
	theme := deck.Theme
	when := deck.CreationTime
	if when.IsZero() {
		when = time.Now().UTC()
	}

	var notesIndices []int
	for _, s := range deck.Slides {
		if strings.TrimSpace(s.SpeakerNotes) != "" {
			notesIndices = append(notesIndices, s.Index)
		}
	}

	parts := []struct {
		name string
		data []byte
	}{
		{"[Content_Types].xml", []byte(contentTypesXML(len(deck.Slides), notesIndices))},
		{"_rels/.rels", []byte(packageRels())},
		{"docProps/core.xml", []byte(coreProps(deck.Title, deck.Author, when))},
		{"docProps/app.xml", []byte(appProps())},
		{"ppt/presentation.xml", []byte(presentationXML(deck))},
		{"ppt/_rels/presentation.xml.rels", []byte(presentationRels(len(deck.Slides)))},
		{"ppt/theme/theme1.xml", []byte(themeXML(theme))},
		{"ppt/slideMasters/slideMaster1.xml", []byte(slideMasterXML(theme))},
		{"ppt/slideMasters/_rels/slideMaster1.xml.rels", []byte(slideMasterRels())},
		{"ppt/slideLayouts/slideLayout1.xml", []byte(slideLayoutXML(theme))},
		{"ppt/slideLayouts/_rels/slideLayout1.xml.rels", []byte(slideLayoutRels())},
	}

	// Add each slide and its relationships
	for _, s := range deck.Slides {
		hasNotes := strings.TrimSpace(s.SpeakerNotes) != ""
		slideData := buildSlideXML(s, deck, w, h)
		parts = append(parts, struct {
			name string
			data []byte
		}{fmt.Sprintf("ppt/slides/slide%d.xml", s.Index), []byte(slideData)})

		parts = append(parts, struct {
			name string
			data []byte
		}{fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", s.Index), []byte(slideRels(hasNotes, s.Index))})

		if hasNotes {
			notesData := notesSlideXML(s.SpeakerNotes, s.Index)
			parts = append(parts, struct {
				name string
				data []byte
			}{fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", s.Index), []byte(notesData)})

			parts = append(parts, struct {
				name string
				data []byte
			}{fmt.Sprintf("ppt/notesSlides/_rels/notesSlide%d.xml.rels", s.Index), []byte(notesSlideRels(s.Index))})
		}
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: p.name, Method: zip.Deflate, Modified: when})
		if err != nil {
			return nil, err
		}
		if _, err := f.Write(p.data); err != nil {
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

func buildSlideXML(slide Slide, deck *SlideDeck, totalW, totalH int64) string {
	theme := deck.Theme
	bg := hexVal(cmp.Or(slide.BackgroundColor, theme.BackgroundColor))
	tx := hexVal(cmp.Or(slide.TextColor, theme.TextColor))
	pri := hexVal(theme.PrimaryColor)
	acc := hexVal(cmp.Or(slide.AccentColor, theme.AccentColor))
	mut := hexVal(theme.TextMutedColor)
	fontH := escapeXML(theme.FontHeading)
	fontB := escapeXML(theme.FontBody)

	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<p:sld xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `">`)
	b.WriteString(`<p:cSld>`)
	fmt.Fprintf(&b, `<p:bg><p:bgPr><a:solidFill><a:srgbClr val="%s"/></a:solidFill></p:bgPr></p:bg>`, bg)
	b.WriteString(`<p:spTree>`)
	b.WriteString(`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>`)
	b.WriteString(`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`)

	shapeID := 2

	switch slide.Layout {
	case LayoutTitle:
		// Large Centered Title
		b.WriteString(formatTextBox(shapeID, "Title", 1219200, 2000000, 9753600, 1600000, slide.Title, fontH, pri, 4800, true, "ctr"))
		shapeID++
		// Subhead / Subtitle
		sub := cmp.Or(slide.Subhead, deck.Subtitle)
		if sub != "" {
			b.WriteString(formatTextBox(shapeID, "Subtitle", 1219200, 3600000, 9753600, 1000000, sub, fontB, mut, 2400, false, "ctr"))
			shapeID++
		}
		// Metadata footer (author / date)
		var footerParts []string
		if deck.Author != "" {
			footerParts = append(footerParts, deck.Author)
		}
		if deck.Date != "" {
			footerParts = append(footerParts, deck.Date)
		}
		if len(footerParts) > 0 {
			b.WriteString(formatTextBox(shapeID, "Footer", 1219200, 5600000, 9753600, 600000, strings.Join(footerParts, " • "), fontB, mut, 1400, false, "ctr"))
		}

	case LayoutSection:
		// Accent card background for section slide
		b.WriteString(formatCardShape(shapeID, "SectionCard", 1219200, 1800000, 9753600, 3200000, pri, 20000))
		shapeID++
		// Centered section title in light text
		b.WriteString(formatTextBox(shapeID, "SectionTitle", 1600000, 2200000, 8992000, 1400000, slide.Title, fontH, "FFFFFF", 4400, true, "ctr"))
		shapeID++
		if slide.Subhead != "" {
			b.WriteString(formatTextBox(shapeID, "SectionSubhead", 1600000, 3600000, 8992000, 800000, slide.Subhead, fontB, "E2E8F0", 2200, false, "ctr"))
		}

	case LayoutSplit:
		// Slide Header
		b.WriteString(formatTextBox(shapeID, "Header", 914400, 548640, 10363200, 800000, slide.Title, fontH, pri, 3600, true, "l"))
		shapeID++

		colW := int64(4800000)
		gap := int64(600000)
		colY := int64(1600000)
		colH := int64(4600000)

		for i, col := range slide.Columns {
			if i >= 2 {
				break
			}
			colX := int64(914400) + int64(i)*(colW+gap)
			// Column Card Surface
			b.WriteString(formatCardShape(shapeID, fmt.Sprintf("ColCard%d", i), colX, colY, colW, colH, hexVal(theme.SurfaceColor), 10000))
			shapeID++
			// Column Title
			if col.Header != "" {
				b.WriteString(formatTextBox(shapeID, fmt.Sprintf("ColHeader%d", i), colX+300000, colY+300000, colW-600000, 600000, col.Header, fontH, pri, 2200, true, "l"))
				shapeID++
			}
			// Column Bullets
			if len(col.Items) > 0 {
				b.WriteString(formatBulletsBox(shapeID, fmt.Sprintf("ColBullets%d", i), colX+300000, colY+900000, colW-600000, colH-1200000, col.Items, fontB, tx, 1800))
				shapeID++
			}
		}

	case LayoutMetrics:
		// Slide Header
		b.WriteString(formatTextBox(shapeID, "Header", 914400, 548640, 10363200, 800000, slide.Title, fontH, pri, 3600, true, "l"))
		shapeID++

		n := max(len(slide.Metrics), 1)
		cardW := (int64(10363200) - int64(n-1)*400000) / int64(n)
		cardY := int64(2000000)
		cardH := int64(3800000)

		for i, m := range slide.Metrics {
			cardX := int64(914400) + int64(i)*(cardW+400000)
			// Card shape
			b.WriteString(formatCardShape(shapeID, fmt.Sprintf("MetricCard%d", i), cardX, cardY, cardW, cardH, hexVal(theme.SurfaceColor), 15000))
			shapeID++
			// Big KPI Value
			b.WriteString(formatTextBox(shapeID, fmt.Sprintf("MetricVal%d", i), cardX+200000, cardY+400000, cardW-400000, 1200000, m.Value, fontH, pri, 4000, true, "ctr"))
			shapeID++
			// Metric Label
			b.WriteString(formatTextBox(shapeID, fmt.Sprintf("MetricLabel%d", i), cardX+200000, cardY+1800000, cardW-400000, 800000, m.Label, fontB, mut, 1800, false, "ctr"))
			shapeID++
			// Delta badge if present
			if m.Delta != "" {
				deltaColor := "10B981" // green
				if m.Positive != nil && !*m.Positive {
					deltaColor = "EF4444" // red
				}
				b.WriteString(formatTextBox(shapeID, fmt.Sprintf("MetricDelta%d", i), cardX+200000, cardY+2800000, cardW-400000, 600000, m.Delta, fontB, deltaColor, 1600, true, "ctr"))
				shapeID++
			}
		}

	case LayoutQuote:
		// Slide Header
		if slide.Title != "" {
			b.WriteString(formatTextBox(shapeID, "Header", 914400, 548640, 10363200, 800000, slide.Title, fontH, mut, 2400, false, "l"))
			shapeID++
		}
		// Vertical accent bar on left
		b.WriteString(formatCardShape(shapeID, "QuoteBar", 1219200, 2000000, 80000, 3200000, acc, 0))
		shapeID++
		// Big Quote text
		b.WriteString(formatTextBox(shapeID, "QuoteBody", 1600000, 2000000, 9000000, 2400000, slide.QuoteText, fontH, pri, 2800, false, "l"))
		shapeID++
		// Author
		if slide.QuoteAuthor != "" {
			b.WriteString(formatTextBox(shapeID, "QuoteAuthor", 1600000, 4600000, 9000000, 600000, "— "+slide.QuoteAuthor, fontB, mut, 1800, true, "l"))
		}

	case LayoutTimeline:
		// Slide Header
		b.WriteString(formatTextBox(shapeID, "Header", 914400, 548640, 10363200, 800000, slide.Title, fontH, pri, 3600, true, "l"))
		shapeID++

		n := max(len(slide.Steps), 1)
		stepW := (int64(10363200) - int64(n-1)*300000) / int64(n)
		stepY := int64(2200000)
		stepH := int64(3600000)

		// Horizontal connecting milestone track
		b.WriteString(formatCardShape(shapeID, "Track", 914400, stepY+400000, 10363200, 40000, acc, 0))
		shapeID++

		for i, st := range slide.Steps {
			stepX := int64(914400) + int64(i)*(stepW+300000)
			// Step card surface
			b.WriteString(formatCardShape(shapeID, fmt.Sprintf("StepCard%d", i), stepX, stepY, stepW, stepH, hexVal(theme.SurfaceColor), 12000))
			shapeID++
			// Step Number badge
			b.WriteString(formatCardShape(shapeID, fmt.Sprintf("StepBadge%d", i), stepX+stepW/2-250000, stepY-250000, 500000, 500000, pri, 250000))
			shapeID++
			b.WriteString(formatTextBox(shapeID, fmt.Sprintf("StepNum%d", i), stepX+stepW/2-250000, stepY-250000, 500000, 500000, fmt.Sprintf("%d", st.Number), fontH, "FFFFFF", 1600, true, "ctr"))
			shapeID++
			// Step Title
			b.WriteString(formatTextBox(shapeID, fmt.Sprintf("StepTitle%d", i), stepX+200000, stepY+400000, stepW-400000, 800000, st.Title, fontH, pri, 2000, true, "ctr"))
			shapeID++
			// Step Detail
			if st.Detail != "" {
				b.WriteString(formatTextBox(shapeID, fmt.Sprintf("StepDetail%d", i), stepX+200000, stepY+1200000, stepW-400000, stepH-1400000, st.Detail, fontB, mut, 1600, false, "ctr"))
				shapeID++
			}
		}

	default:
		// Standard Content Slide: Title + Bullets
		b.WriteString(formatTextBox(shapeID, "Header", 914400, 548640, 10363200, 800000, slide.Title, fontH, pri, 3600, true, "l"))
		shapeID++

		if len(slide.Bullets) > 0 {
			b.WriteString(formatBulletsBox(shapeID, "Bullets", 914400, 1600000, 10363200, 4600000, slide.Bullets, fontB, tx, 2000))
		}
	}

	b.WriteString(`</p:spTree>`)
	b.WriteString(`</p:cSld>`)
	b.WriteString(`</p:sld>`)
	return b.String()
}

func formatTextBox(id int, name string, x, y, cx, cy int64, text, font, color string, sz int, bold bool, align string) string {
	bld := "0"
	if bold {
		bld = "1"
	}
	algn := "l"
	if align == "ctr" || align == "center" {
		algn = "ctr"
	}

	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr/></p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>`+
		`<p:txBody><a:bodyPr wrap="square" rtlCol="0"/><a:lstStyle/>`+
		`<a:p><a:pPr algn="%s"/>`+
		`<a:r><a:rPr sz="%d" b="%s"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r>`+
		`</a:p></p:txBody>`+
		`</p:sp>`,
		id, name, x, y, cx, cy, algn, sz, bld, color, font, escapeXML(text),
	)
}

func formatCardShape(id int, name string, x, y, cx, cy int64, fillHex string, radius int64) string {
	geom := `prst="roundRect"`
	if radius <= 0 {
		geom = `prst="rect"`
	}
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr/></p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom %s><a:avLst/></a:prstGeom>`+
		`<a:solidFill><a:srgbClr val="%s"/></a:solidFill>`+
		`<a:ln w="9525"><a:solidFill><a:srgbClr val="%s"/></a:solidFill></a:ln>`+
		`</p:spPr>`+
		`</p:sp>`,
		id, name, x, y, cx, cy, geom, fillHex, fillHex,
	)
}

func formatBulletsBox(id int, name string, x, y, cx, cy int64, bullets []string, font, color string, sz int) string {
	var pb strings.Builder
	for _, it := range bullets {
		lead, rest := parseLeadIn(it)
		if lead != "" {
			fmt.Fprintf(&pb, `<a:p><a:pPr marL="342900" indent="-342900"><a:buFont typeface="Arial"/><a:buChar char="•"/><a:spcBef><a:spcPts val="1200"/></a:spcBef></a:pPr>`+
				`<a:r><a:rPr sz="%d" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s: </a:t></a:r>`+
				`<a:r><a:rPr sz="%d"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r>`+
				`</a:p>`,
				sz, color, font, escapeXML(lead),
				sz, color, font, escapeXML(rest),
			)
		} else {
			fmt.Fprintf(&pb, `<a:p><a:pPr marL="342900" indent="-342900"><a:buFont typeface="Arial"/><a:buChar char="•"/><a:spcBef><a:spcPts val="1200"/></a:spcBef></a:pPr>`+
				`<a:r><a:rPr sz="%d"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r>`+
				`</a:p>`,
				sz, color, font, escapeXML(it),
			)
		}
	}

	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr/></p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>`+
		`<p:txBody><a:bodyPr wrap="square"/><a:lstStyle/>%s</p:txBody>`+
		`</p:sp>`,
		id, name, x, y, cx, cy, pb.String(),
	)
}
