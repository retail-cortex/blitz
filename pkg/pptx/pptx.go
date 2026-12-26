// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"archive/zip"
	"bytes"
	"cmp"
	"compress/flate"
	"fmt"
	"hash/crc32"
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
	for i, s := range deck.Slides {
		if strings.TrimSpace(s.SpeakerNotes) != "" {
			notesIndices = append(notesIndices, i+1)
		}
	}

	hasNotes := len(notesIndices) > 0
	notesMasterRelID := ""
	if hasNotes {
		notesMasterRelID = fmt.Sprintf("rId%d", len(deck.Slides)+2)
	}

	parts := []struct {
		name string
		data []byte
	}{
		{"[Content_Types].xml", []byte(contentTypesXML(len(deck.Slides), notesIndices))},
		{"_rels/.rels", []byte(packageRels())},
		{"docProps/core.xml", []byte(coreProps(deck.Title, deck.Author, when))},
		{"docProps/app.xml", []byte(appProps(len(deck.Slides), len(notesIndices)))},
		{"ppt/presentation.xml", []byte(presentationXML(deck, hasNotes, notesMasterRelID))},
		{"ppt/_rels/presentation.xml.rels", []byte(presentationRels(len(deck.Slides), hasNotes, notesMasterRelID))},
		{"ppt/presProps.xml", []byte(presPropsXML())},
		{"ppt/viewProps.xml", []byte(viewPropsXML())},
		{"ppt/tableStyles.xml", []byte(tableStylesXML())},
		{"ppt/theme/theme1.xml", []byte(themeXML(theme))},
		{"ppt/slideMasters/slideMaster1.xml", []byte(slideMasterXML(theme))},
		{"ppt/slideMasters/_rels/slideMaster1.xml.rels", []byte(slideMasterRels())},
		{"ppt/slideLayouts/slideLayout1.xml", []byte(slideLayoutXML(theme))},
		{"ppt/slideLayouts/_rels/slideLayout1.xml.rels", []byte(slideLayoutRels())},
	}

	if hasNotes {
		parts = append(parts,
			struct {
				name string
				data []byte
			}{"ppt/theme/theme2.xml", []byte(notesThemeXML())},
			struct {
				name string
				data []byte
			}{"ppt/notesMasters/notesMaster1.xml", []byte(notesMasterXML(theme))},
			struct {
				name string
				data []byte
			}{"ppt/notesMasters/_rels/notesMaster1.xml.rels", []byte(notesMasterRels())},
		)
	}

	mediaSeq := 0
	for i, s := range deck.Slides {
		slideNum := i + 1
		hasSlideNotes := strings.TrimSpace(s.SpeakerNotes) != ""
		nextRel := 2
		if hasSlideNotes {
			nextRel = 3
		}
		slideData, imgRels, mediaParts := buildSlideXMLWithMedia(s, deck, slideNum, w, h, &mediaSeq, nextRel)
		parts = append(parts,
			struct {
				name string
				data []byte
			}{fmt.Sprintf("ppt/slides/slide%d.xml", slideNum), []byte(slideData)},
			struct {
				name string
				data []byte
			}{fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", slideNum), []byte(slideRels(hasSlideNotes, slideNum, imgRels))},
		)
		parts = append(parts, mediaParts...)
		if hasSlideNotes {
			parts = append(parts,
				struct {
					name string
					data []byte
				}{fmt.Sprintf("ppt/notesSlides/notesSlide%d.xml", slideNum), []byte(notesSlideXML(s.SpeakerNotes, slideNum))},
				struct {
					name string
					data []byte
				}{fmt.Sprintf("ppt/notesSlides/_rels/notesSlide%d.xml.rels", slideNum), []byte(notesSlideRels(slideNum))},
			)
		}
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, p := range parts {
		if err := writeDeflatedZipEntry(zw, p.name, p.data, when); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeDeflatedZipEntry writes a deflated OPC zip entry with CRC32, sizes,
// ZIP 2.0 version headers, and a valid MS-DOS timestamp directly in the local
// file header (no streaming data descriptor bit 0x8).
func writeDeflatedZipEntry(zw *zip.Writer, name string, data []byte, when time.Time) error {
	var comp bytes.Buffer
	fw, err := flate.NewWriter(&comp, flate.DefaultCompression)
	if err != nil {
		return err
	}
	if _, err := fw.Write(data); err != nil {
		return err
	}
	if err := fw.Close(); err != nil {
		return err
	}
	dosDate, dosTime := toDOSDateTime(when.UTC())
	hdr := &zip.FileHeader{
		Name:               name,
		CreatorVersion:     20,
		ReaderVersion:      20,
		Method:             zip.Deflate,
		ModifiedDate:       dosDate,
		ModifiedTime:       dosTime,
		CRC32:              crc32.ChecksumIEEE(data),
		CompressedSize:     uint32(comp.Len()),
		UncompressedSize:   uint32(len(data)),
		CompressedSize64:   uint64(comp.Len()),
		UncompressedSize64: uint64(len(data)),
	}
	w, err := zw.CreateRaw(hdr)
	if err != nil {
		return err
	}
	_, err = w.Write(comp.Bytes())
	return err
}

func toDOSDateTime(t time.Time) (date, clock uint16) {
	y := max(t.Year(), 1980)
	date = uint16((y-1980)<<9 | int(t.Month())<<5 | t.Day())
	clock = uint16(t.Hour()<<11 | t.Minute()<<5 | t.Second()/2)
	return date, clock
}

type zipPart struct {
	name string
	data []byte
}

type slideCtx struct {
	slide   Slide
	deck    *SlideDeck
	theme   BrandTheme
	w, h    int64
	bg, tx  string
	pri     string
	sec     string
	acc     string
	mut     string
	surf    string
	bdr     string
	codeFG  string
	onPri   string
	fontH   string
	fontB   string
	shadow  bool
	margin  int64
	content int64
	id      int
	mediaSq *int
	nextRel int
	imgRels []slideImageRel
	media   []zipPart
	b       strings.Builder
}

func (c *slideCtx) next() int {
	id := c.id
	c.id++
	return id
}

func (c *slideCtx) addImage(name, alt string, data []byte, ext string, boxX, boxY, boxW, boxH int64) bool {
	canonExt, _, ok := normalizeImageExt(ext)
	if !ok || len(data) == 0 {
		return false
	}
	*c.mediaSq++
	filename := fmt.Sprintf("image%d.%s", *c.mediaSq, canonExt)
	relID := fmt.Sprintf("rId%d", c.nextRel)
	c.nextRel++
	c.imgRels = append(c.imgRels, slideImageRel{relID: relID, target: "../media/" + filename})
	c.media = append(c.media, zipPart{name: "ppt/media/" + filename, data: data})
	ix, iy, iw, ih := fitImageRect(boxX, boxY, boxW, boxH, data)
	c.b.WriteString(formatPicture(c.next(), name, alt, relID, ix, iy, iw, ih, c.bdr, c.shadow))
	return true
}

func buildSlideXMLWithMedia(slide Slide, deck *SlideDeck, slideNum int, totalW, totalH int64, mediaSeq *int, nextRel int) (string, []slideImageRel, []struct {
	name string
	data []byte
}) {
	theme := deck.Theme
	c := &slideCtx{
		slide:   slide,
		deck:    deck,
		theme:   theme,
		w:       totalW,
		h:       totalH,
		bg:      hexVal(cmp.Or(slide.BackgroundColor, theme.BackgroundColor)),
		tx:      hexVal(cmp.Or(slide.TextColor, theme.TextColor)),
		pri:     hexVal(theme.PrimaryColor),
		sec:     hexVal(theme.SecondaryColor),
		acc:     hexVal(cmp.Or(slide.AccentColor, theme.AccentColor)),
		mut:     hexVal(theme.TextMutedColor),
		surf:    hexVal(theme.SurfaceColor),
		bdr:     theme.borderHex(),
		codeFG:  theme.codeFG(),
		onPri:   theme.onPrimaryHex(),
		fontH:   escapeXML(theme.FontHeading),
		fontB:   escapeXML(theme.FontBody),
		shadow:  !theme.DarkMode,
		margin:  totalW / 14,
		id:      2,
		mediaSq: mediaSeq,
		nextRel: nextRel,
	}
	c.content = totalW - 2*c.margin

	c.b.WriteString(xmlHeader)
	c.b.WriteString(`<p:sld xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `">`)
	c.b.WriteString(`<p:cSld>`)
	fmt.Fprintf(&c.b, `<p:bg><p:bgPr><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:effectLst/></p:bgPr></p:bg>`, c.bg)
	c.b.WriteString(`<p:spTree>`)
	c.b.WriteString(`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>`)
	c.b.WriteString(`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`)

	// Ambient Blitz radial-glow backdrop across every slide.
	amb, nextID := formatAmbientBackdrop(c.id, totalW, totalH, theme)
	c.b.WriteString(amb)
	c.id = nextID

	// Sleek top gradient accent strip.
	c.b.WriteString(formatGradBar(c.next(), "TopAccent", 0, 0, totalW, 56000, c.pri, c.sec, 0, 0))

	switch slide.Layout {
	case LayoutTitle:
		c.renderTitle()
	case LayoutSection:
		c.renderSection()
	case LayoutSplit:
		c.renderSplit()
	case LayoutMetrics:
		c.renderMetrics()
	case LayoutQuote:
		c.renderQuote()
	case LayoutTimeline:
		c.renderTimeline()
	default:
		c.renderContent()
	}

	if slide.Layout != LayoutTitle && slide.Layout != LayoutSection {
		foot, next := formatSlideFooter(c.id, totalW, totalH, cmp.Or(deck.Title, theme.Name), slideNum, len(deck.Slides), theme)
		c.b.WriteString(foot)
		c.id = next
	}

	c.b.WriteString(`</p:spTree>`)
	c.b.WriteString(`</p:cSld>`)
	c.b.WriteString(`<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>`)
	c.b.WriteString(`</p:sld>`)

	outMedia := make([]struct {
		name string
		data []byte
	}, len(c.media))
	for i, m := range c.media {
		outMedia[i] = struct {
			name string
			data []byte
		}{name: m.name, data: m.data}
	}
	return c.b.String(), c.imgRels, outMedia
}

func (c *slideCtx) renderHeader() int64 {
	// Accent pill bar above headline.
	c.b.WriteString(formatGradBar(c.next(), "HeaderBar", c.margin, 320000, 720000, 52000, c.pri, c.sec, 0, 50000))
	titleSz := 2900
	if len(c.slide.Title) > 42 {
		titleSz = 2500
	}
	c.b.WriteString(formatTextBox(c.next(), "Header", c.margin, 420000, c.content, 760000, c.slide.Title, c.fontH, c.pri, titleSz, true, "l"))
	return 1260000
}

func (c *slideCtx) renderTitle() {
	cardW := c.content
	cardH := int64(4300000)
	cardY := (c.h - cardH) / 2
	c.b.WriteString(formatCardStyled(c.next(), "TitleCard", c.margin, cardY, cardW, cardH, c.surf, c.bdr, 12700, 4500, c.shadow))
	c.b.WriteString(formatGradBar(c.next(), "TitleStrip", c.margin+140000, cardY+10000, cardW-280000, 64000, c.pri, c.sec, 0, 50000))

	kicker := cmp.Or(c.theme.Name, "PRESENTATION")
	if c.deck.Date != "" {
		kicker = strings.ToUpper(kicker) + "  •  " + c.deck.Date
	}
	hasImg := len(c.slide.ImageData) > 0
	if hasImg {
		textW := cardW*54/100 - 460000
		pillW := int64(3400000)
		c.b.WriteString(formatCardStyled(c.next(), "TitleKickerBG", c.margin+420000, cardY+460000, pillW, 380000, c.pri, c.pri, 0, 50000, false))
		c.b.WriteString(formatTextBox(c.next(), "TitleKicker", c.margin+420000, cardY+520000, pillW, 280000, kicker, c.fontB, c.onPri, 1100, true, "ctr"))
		var paras strings.Builder
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="l"><a:lnSpc><a:spcPct val="112000"/></a:lnSpc><a:spcAft><a:spcPts val="1600"/></a:spcAft></a:pPr><a:r><a:rPr sz="3600" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			c.pri, c.fontH, escapeXML(c.slide.Title))
		if sub := cmp.Or(c.slide.Subhead, c.deck.Subtitle); sub != "" {
			fmt.Fprintf(&paras, `<a:p><a:pPr algn="l"><a:lnSpc><a:spcPct val="122000"/></a:lnSpc><a:spcAft><a:spcPts val="1800"/></a:spcAft></a:pPr><a:r><a:rPr sz="1700" b="0"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
				c.tx, c.fontB, escapeXML(sub))
		}
		if c.deck.Author != "" {
			fmt.Fprintf(&paras, `<a:p><a:pPr algn="l"/><a:r><a:rPr sz="1200" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
				c.mut, c.fontB, escapeXML(c.deck.Author))
		}
		c.b.WriteString(formatFlowTextBox(c.next(), "TitleText", c.margin+420000, cardY+1040000, textW, 2900000, "ctr", 0, 0, 0, 0, paras.String()))
		imgX := c.margin + cardW*54/100 + 80000
		imgW := cardW*46/100 - 420000
		c.addImage("SlideImg", cmp.Or(c.slide.ImageAlt, c.slide.Title), c.slide.ImageData, c.slide.ImageExt, imgX, cardY+420000, imgW, cardH-840000)
		return
	}

	pillW := int64(3600000)
	c.b.WriteString(formatCardStyled(c.next(), "TitleKickerBG", (c.w-pillW)/2, cardY+460000, pillW, 380000, c.pri, c.pri, 0, 50000, false))
	c.b.WriteString(formatTextBox(c.next(), "TitleKicker", (c.w-pillW)/2, cardY+520000, pillW, 280000, kicker, c.fontB, c.onPri, 1100, true, "ctr"))

	// Single flowing text box prevents Title / Subtitle / Author overlap on multi-line titles.
	var paras strings.Builder
	fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:lnSpc><a:spcPct val="112000"/></a:lnSpc><a:spcAft><a:spcPts val="1800"/></a:spcAft></a:pPr><a:r><a:rPr sz="4200" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
		c.pri, c.fontH, escapeXML(c.slide.Title))
	if sub := cmp.Or(c.slide.Subhead, c.deck.Subtitle); sub != "" {
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:lnSpc><a:spcPct val="125000"/></a:lnSpc><a:spcAft><a:spcPts val="2200"/></a:spcAft></a:pPr><a:r><a:rPr sz="1900" b="0"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			c.tx, c.fontB, escapeXML(sub))
	}
	if c.deck.Author != "" {
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"/><a:r><a:rPr sz="1250" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			c.mut, c.fontB, escapeXML(c.deck.Author))
	}
	c.b.WriteString(formatFlowTextBox(c.next(), "TitleText", c.margin+560000, cardY+1040000, cardW-1120000, 2900000, "ctr", 0, 0, 0, 0, paras.String()))
}

func (c *slideCtx) renderSection() {
	cardH := int64(3400000)
	cardY := (c.h - cardH) / 2
	c.b.WriteString(formatGradBar(c.next(), "SectionCard", c.margin, cardY, c.content, cardH, c.pri, c.sec, 2700000, 4500))
	var paras strings.Builder
	fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:spcAft><a:spcPts val="1400"/></a:spcAft></a:pPr><a:r><a:rPr sz="4000" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
		c.onPri, c.fontH, escapeXML(c.slide.Title))
	if c.slide.Subhead != "" {
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"/><a:r><a:rPr sz="1900" b="0"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			c.onPri, c.fontB, escapeXML(c.slide.Subhead))
	}
	c.b.WriteString(formatFlowTextBox(c.next(), "SectionText", c.margin+560000, cardY+420000, c.content-1120000, cardH-840000, "ctr", 0, 0, 0, 0, paras.String()))
}

func (c *slideCtx) renderSplit() {
	colY := c.renderHeader()
	gap := int64(320000)
	colW := (c.content - gap) / 2
	colH := c.h - colY - 620000
	accents := []string{c.pri, c.sec}

	for i, col := range c.slide.Columns {
		if i >= 2 {
			break
		}
		colX := c.margin + int64(i)*(colW+gap)
		barColor := accents[i]
		c.b.WriteString(formatCardStyled(c.next(), fmt.Sprintf("ColCard%d", i), colX, colY, colW, colH, c.surf, c.bdr, 12700, 3500, c.shadow))
		c.b.WriteString(formatGradBar(c.next(), fmt.Sprintf("ColBar%d", i), colX+180000, colY+10000, colW-360000, 46000, barColor, c.acc, 0, 50000))

		bodyY := colY + 240000
		if col.Header != "" {
			hdrSz := 1750
			if len(col.Header) > 30 {
				hdrSz = 1550
			}
			c.b.WriteString(formatTextBox(c.next(), fmt.Sprintf("ColHeader%d", i), colX+260000, bodyY, colW-520000, 460000, col.Header, c.fontH, barColor, hdrSz, true, "l"))
			c.b.WriteString(formatCardStyled(c.next(), fmt.Sprintf("ColDivider%d", i), colX+260000, bodyY+480000, colW-520000, 12700, c.bdr, c.bdr, 0, 0, false))
			bodyY += 600000
		}
		if len(col.Items) > 0 {
			totalChars := 0
			for _, it := range col.Items {
				totalChars += len(it)
			}
			fontSz, spc := 1380, 800
			if len(col.Items) >= 6 || totalChars > 520 {
				fontSz, spc = 1100, 450
			} else if len(col.Items) >= 4 || totalChars > 340 {
				fontSz, spc = 1220, 600
			}
			availH := colH - (bodyY - colY) - 200000
			bulH := availH
			if len(col.ImageData) > 0 {
				if len(col.Items) >= 4 || totalChars > 260 {
					fontSz, spc = 980, 300
				} else {
					fontSz, spc = min(fontSz, 1080), min(spc, 400)
				}
				if len(col.Items) >= 3 || totalChars > 220 {
					bulH = availH * 50 / 100
				} else {
					bulH = availH * 42 / 100
				}
			}
			c.b.WriteString(formatBulletsBoxStyled(c.next(), fmt.Sprintf("ColBullets%d", i), colX+260000, bodyY, colW-520000, bulH, col.Items, c.fontB, c.pri, c.tx, c.codeFG, fontSz, spc))
			if len(col.ImageData) > 0 {
				imgY := bodyY + bulH + 140000
				imgH := colH - (imgY - colY) - 180000
				if imgH > 0 {
					c.addImage(fmt.Sprintf("ColImg%d", i), cmp.Or(col.ImageAlt, col.Header), col.ImageData, col.ImageExt, colX+220000, imgY, colW-440000, imgH)
				}
			}
		} else if len(col.ImageData) > 0 {
			c.addImage(fmt.Sprintf("ColImg%d", i), cmp.Or(col.ImageAlt, col.Header), col.ImageData, col.ImageExt, colX+220000, bodyY, colW-440000, colH-(bodyY-colY)-220000)
		}
	}
}

func (c *slideCtx) renderMetrics() {
	bodyY := c.renderHeader()
	n := max(len(c.slide.Metrics), 1)
	gap := int64(280000)
	cardW := (c.content - int64(n-1)*gap) / int64(n)
	cardH := int64(3600000)
	cardY := bodyY + (c.h-bodyY-620000-cardH)/2
	palette := []string{c.pri, c.acc, c.sec}

	for i, m := range c.slide.Metrics {
		cardX := c.margin + int64(i)*(cardW+gap)
		accent := palette[i%len(palette)]
		c.b.WriteString(formatCardStyled(c.next(), fmt.Sprintf("MetricCard%d", i), cardX, cardY, cardW, cardH, c.surf, c.bdr, 12700, 4000, c.shadow))
		c.b.WriteString(formatGradBar(c.next(), fmt.Sprintf("MetricBar%d", i), cardX+160000, cardY+10000, cardW-320000, 54000, accent, c.acc, 0, 50000))

		var paras strings.Builder
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:spcAft><a:spcPts val="1200"/></a:spcAft></a:pPr><a:r><a:rPr sz="3800" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			accent, c.fontH, escapeXML(m.Value))
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:lnSpc><a:spcPct val="115000"/></a:lnSpc></a:pPr><a:r><a:rPr sz="1500" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			c.tx, c.fontB, escapeXML(m.Label))
		textH := cardH - 520000
		if m.Delta != "" {
			textH = 2240000
		}
		c.b.WriteString(formatFlowTextBox(c.next(), fmt.Sprintf("MetricText%d", i), cardX+140000, cardY+280000, cardW-280000, textH, "ctr", 0, 0, 0, 0, paras.String()))
		if m.Delta != "" {
			pillBG, pillFG := "0F5223", "6DD58C"
			if !c.theme.DarkMode {
				pillBG, pillFG = "E6F4EA", "0D652D"
			}
			if m.Positive != nil && !*m.Positive {
				pillBG, pillFG = "8C1D18", "F2B8B5"
				if !c.theme.DarkMode {
					pillBG, pillFG = "FCE8E6", "A50E0E"
				}
			}
			pillW := min(cardW-320000, int64(2100000))
			pillX := cardX + (cardW-pillW)/2
			c.b.WriteString(formatCardStyled(c.next(), fmt.Sprintf("MetricDeltaBG%d", i), pillX, cardY+2640000, pillW, 420000, pillBG, pillBG, 0, 50000, false))
			c.b.WriteString(formatTextBox(c.next(), fmt.Sprintf("MetricDelta%d", i), pillX+60000, cardY+2720000, pillW-120000, 300000, m.Delta, c.fontB, pillFG, 1200, true, "ctr"))
		}
	}
}

func (c *slideCtx) renderQuote() {
	bodyY := c.renderHeader()
	cardH := int64(3700000)
	cardY := bodyY + (c.h-bodyY-620000-cardH)/2
	c.b.WriteString(formatCardStyled(c.next(), "QuoteCard", c.margin, cardY, c.content, cardH, c.surf, c.bdr, 12700, 4500, c.shadow))
	c.b.WriteString(formatGradBar(c.next(), "QuoteBar", c.margin+10000, cardY+280000, 88000, cardH-560000, c.pri, c.sec, 5400000, 50000))
	c.b.WriteString(formatTextBox(c.next(), "QuoteGlyph", c.margin+340000, cardY+180000, 900000, 760000, "“", c.fontH, c.acc, 6800, true, "l"))
	var paras strings.Builder
	fmt.Fprintf(&paras, `<a:p><a:pPr algn="l"><a:lnSpc><a:spcPct val="125000"/></a:lnSpc><a:spcAft><a:spcPts val="1800"/></a:spcAft></a:pPr><a:r><a:rPr sz="2300" b="0"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
		c.tx, c.fontH, escapeXML(c.slide.QuoteText))
	if c.slide.QuoteAuthor != "" {
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="l"/><a:r><a:rPr sz="1450" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>—  %s</a:t></a:r></a:p>`,
			c.pri, c.fontB, escapeXML(c.slide.QuoteAuthor))
	}
	c.b.WriteString(formatFlowTextBox(c.next(), "QuoteText", c.margin+560000, cardY+680000, c.content-1020000, cardH-960000, "ctr", 0, 0, 0, 0, paras.String()))
}

func (c *slideCtx) renderTimeline() {
	bodyY := c.renderHeader()
	n := max(len(c.slide.Steps), 1)
	margin := c.margin
	gap := int64(220000)
	if n >= 5 {
		// Use slightly tighter outer margin & gap on 5-step timelines so cards stay wide and crisp.
		margin = c.w / 22
		gap = 150000
	}
	contentW := c.w - 2*margin
	stepW := (contentW - int64(n-1)*gap) / int64(n)
	badgeSz := int64(480000)
	badgeY := bodyY + 140000
	trackY := badgeY + badgeSz/2 - 20000
	cardY := badgeY + badgeSz + 200000
	cardH := c.h - cardY - 620000

	titleSz, detailSz := 1450, 1180
	if n >= 5 {
		titleSz, detailSz = 1280, 1020
	}

	// Horizontal track cleanly connects badge centers ABOVE the cards.
	c.b.WriteString(formatGradBar(c.next(), "Track", margin+stepW/2, trackY, contentW-stepW, 40000, c.pri, c.sec, 0, 50000))

	for i, st := range c.slide.Steps {
		stepX := margin + int64(i)*(stepW+gap)
		badgeX := stepX + (stepW-badgeSz)/2
		c.b.WriteString(formatGlowOrb(c.next(), fmt.Sprintf("StepBadge%d", i), badgeX, badgeY, badgeSz, badgeSz, c.pri, 100000))
		c.b.WriteString(formatTextBox(c.next(), fmt.Sprintf("StepNum%d", i), badgeX, badgeY+90000, badgeSz, 300000, fmt.Sprintf("%d", st.Number), c.fontH, c.onPri, 1650, true, "ctr"))

		c.b.WriteString(formatCardStyled(c.next(), fmt.Sprintf("StepCard%d", i), stepX, cardY, stepW, cardH, c.surf, c.bdr, 12700, 3500, c.shadow))
		c.b.WriteString(formatGradBar(c.next(), fmt.Sprintf("StepBar%d", i), stepX+120000, cardY+10000, stepW-240000, 42000, c.pri, c.acc, 0, 50000))

		// Single flowing text box guarantees StepTitle and StepDetail NEVER overlap.
		var paras strings.Builder
		fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:lnSpc><a:spcPct val="112000"/></a:lnSpc><a:spcAft><a:spcPts val="800"/></a:spcAft></a:pPr><a:r><a:rPr sz="%d" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r></a:p>`,
			titleSz, c.pri, c.fontH, escapeXML(st.Title))
		if st.Detail != "" {
			var detailRuns strings.Builder
			appendInlineRuns(&detailRuns, st.Detail, c.fontB, c.tx, c.codeFG, detailSz, false)
			fmt.Fprintf(&paras, `<a:p><a:pPr algn="ctr"><a:lnSpc><a:spcPct val="118000"/></a:lnSpc></a:pPr>%s</a:p>`, detailRuns.String())
		}
		c.b.WriteString(formatFlowTextBox(c.next(), fmt.Sprintf("StepText%d", i), stepX+20000, cardY+80000, stepW-40000, cardH-140000, "t", 100000, 100000, 100000, 100000, paras.String()))
	}
}

func (c *slideCtx) renderContent() {
	bodyY := c.renderHeader()
	cardH := c.h - bodyY - 620000
	c.b.WriteString(formatCardStyled(c.next(), "ContentCard", c.margin, bodyY, c.content, cardH, c.surf, c.bdr, 12700, 4000, c.shadow))
	c.b.WriteString(formatGradBar(c.next(), "ContentBar", c.margin+200000, bodyY+10000, c.content-400000, 48000, c.pri, c.sec, 0, 50000))
	hasImg := len(c.slide.ImageData) > 0
	if hasImg && len(c.slide.Bullets) > 0 {
		bulW := c.content*52/100 - 420000
		fontSz, spc := 1500, 950
		if len(c.slide.Bullets) >= 6 {
			fontSz, spc = 1280, 650
		}
		c.b.WriteString(formatBulletsBoxStyled(c.next(), "Bullets", c.margin+320000, bodyY+300000, bulW, cardH-520000, c.slide.Bullets, c.fontB, c.pri, c.tx, c.codeFG, fontSz, spc))
		imgX := c.margin + c.content*52/100 + 60000
		imgW := c.content*48/100 - 340000
		c.addImage("SlideImg", cmp.Or(c.slide.ImageAlt, c.slide.Title), c.slide.ImageData, c.slide.ImageExt, imgX, bodyY+280000, imgW, cardH-520000)
		return
	}
	if hasImg {
		c.addImage("SlideImg", cmp.Or(c.slide.ImageAlt, c.slide.Title), c.slide.ImageData, c.slide.ImageExt, c.margin+340000, bodyY+280000, c.content-680000, cardH-520000)
		return
	}
	if len(c.slide.Bullets) > 0 {
		fontSz, spc := 1750, 1300
		if len(c.slide.Bullets) >= 6 {
			fontSz, spc = 1480, 850
		}
		c.b.WriteString(formatBulletsBoxStyled(c.next(), "Bullets", c.margin+380000, bodyY+340000, c.content-760000, cardH-560000, c.slide.Bullets, c.fontB, c.pri, c.tx, c.codeFG, fontSz, spc))
	}
}
