// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	maxPPTXPartBytes = 4 << 20 // 4 MiB per XML part inside the archive
	maxPPTXSlides    = 200
)

// ReadPPTX parses a PowerPoint (.pptx) OpenXML archive into a SlideDeck for
// previewing. It handles both Blitz-generated presentations (reconstructing
// exact semantic layouts) and arbitrary PowerPoint/Keynote/Google Slides decks.
func ReadPPTX(data []byte) (*SlideDeck, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("open pptx archive: %w", err)
	}
	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[path.Clean(f.Name)] = f
	}
	if _, ok := files["ppt/presentation.xml"]; !ok {
		return nil, fmt.Errorf("invalid pptx: missing ppt/presentation.xml")
	}

	deck := &SlideDeck{
		AspectRatio: "16:9",
		Theme:       DefaultBrandTheme(),
	}
	if raw, ok := readZipPart(files, "docProps/core.xml"); ok {
		readCoreProps(raw, deck)
	}
	if raw, ok := readZipPart(files, "ppt/theme/theme1.xml"); ok {
		readThemePart(raw, &deck.Theme)
	}
	slidePaths := readPresentationMeta(files, deck)
	if len(slidePaths) == 0 {
		return nil, fmt.Errorf("invalid pptx: contains no slides")
	}
	if len(slidePaths) > maxPPTXSlides {
		slidePaths = slidePaths[:maxPPTXSlides]
	}

	for i, sp := range slidePaths {
		raw, ok := readZipPart(files, sp)
		if !ok {
			continue
		}
		slide := parseSlideXML(raw, i+1)
		attachSlideImages(files, sp, raw, &slide)
		if notesPath := findNotesTarget(files, sp); notesPath != "" {
			if nRaw, ok := readZipPart(files, notesPath); ok {
				slide.SpeakerNotes = extractAllText(nRaw)
			}
		}
		deck.Slides = append(deck.Slides, slide)
	}
	if len(deck.Slides) == 0 {
		return nil, fmt.Errorf("invalid pptx: no readable slides")
	}
	if deck.Title == "" {
		deck.Title = cmp.Or(deck.Slides[0].Title, "Presentation")
	}
	return deck, nil
}

func readZipPart(files map[string]*zip.File, name string) ([]byte, bool) {
	f, ok := files[path.Clean(name)]
	if !ok {
		return nil, false
	}
	rc, err := f.Open()
	if err != nil {
		return nil, false
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxPPTXPartBytes+1))
	if err != nil || len(data) > maxPPTXPartBytes {
		return nil, false
	}
	return data, true
}

func readCoreProps(raw []byte, deck *SlideDeck) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	cur := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return
		}
		switch t := tok.(type) {
		case xml.StartElement:
			cur = t.Name.Local
		case xml.EndElement:
			cur = ""
		case xml.CharData:
			val := strings.TrimSpace(string(t))
			if val == "" {
				continue
			}
			if cur == "title" {
				deck.Title = val
			}
			if cur == "creator" {
				deck.Author = val
			}
		}
	}
}

func readThemePart(raw []byte, theme *BrandTheme) {
	type srgb struct {
		Val string `xml:"val,attr"`
	}
	type clrSlot struct {
		SRGB *srgb `xml:"srgbClr"`
	}
	type clrScheme struct {
		DK1     clrSlot `xml:"dk1"`
		LT1     clrSlot `xml:"lt1"`
		Accent1 clrSlot `xml:"accent1"`
		Accent2 clrSlot `xml:"accent2"`
		Accent3 clrSlot `xml:"accent3"`
	}
	type fontRef struct {
		Typeface string `xml:"typeface,attr"`
	}
	type fontSide struct {
		Latin fontRef `xml:"latin"`
	}
	type fontScheme struct {
		Major fontSide `xml:"majorFont"`
		Minor fontSide `xml:"minorFont"`
	}
	type themeDoc struct {
		Name     string `xml:"name,attr"`
		Elements struct {
			Colors clrScheme  `xml:"clrScheme"`
			Fonts  fontScheme `xml:"fontScheme"`
		} `xml:"themeElements"`
	}
	var doc themeDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return
	}
	applyHex := func(dst *string, slot clrSlot) {
		if slot.SRGB != nil && len(slot.SRGB.Val) == 6 {
			*dst = "#" + strings.ToUpper(slot.SRGB.Val)
		}
	}
	if doc.Name == "Blitz Dark" {
		*theme = DarkBrandTheme()
		return
	}
	if doc.Name == "Blitz Light" {
		*theme = DefaultBrandTheme()
		return
	}
	if doc.Name != "" {
		theme.Name = doc.Name
	}
	applyHex(&theme.BackgroundColor, doc.Elements.Colors.LT1)
	applyHex(&theme.TextColor, doc.Elements.Colors.DK1)
	applyHex(&theme.PrimaryColor, doc.Elements.Colors.Accent1)
	applyHex(&theme.SecondaryColor, doc.Elements.Colors.Accent2)
	applyHex(&theme.AccentColor, doc.Elements.Colors.Accent3)
	if doc.Elements.Fonts.Major.Latin.Typeface != "" {
		theme.FontHeading = doc.Elements.Fonts.Major.Latin.Typeface
	}
	if doc.Elements.Fonts.Minor.Latin.Typeface != "" {
		theme.FontBody = doc.Elements.Fonts.Minor.Latin.Typeface
	}
	if theme.BackgroundColor != "" {
		theme.DarkMode = relativeLuminance(theme.BackgroundColor) < 0.25
		if theme.DarkMode {
			theme.SurfaceColor = "#161A23"
			theme.BorderColor = "#2C3344"
			theme.CodeBGColor = "#222836"
			theme.TextMutedColor = "#A8B0BA"
		}
	}
}

func readRels(files map[string]*zip.File, relsPath string) map[string]string {
	out := map[string]string{}
	raw, ok := readZipPart(files, relsPath)
	if !ok {
		return out
	}
	type relEntry struct {
		ID     string `xml:"Id,attr"`
		Target string `xml:"Target,attr"`
		Type   string `xml:"Type,attr"`
	}
	type relsDoc struct {
		Items []relEntry `xml:"Relationship"`
	}
	var doc relsDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return out
	}
	base := path.Dir(path.Dir(relsPath))
	for _, it := range doc.Items {
		target := strings.TrimPrefix(path.Clean(path.Join(base, it.Target)), "/")
		out[it.ID] = target
	}
	return out
}

func readPresentationMeta(files map[string]*zip.File, deck *SlideDeck) []string {
	raw, ok := readZipPart(files, "ppt/presentation.xml")
	if !ok {
		return nil
	}
	type sldID struct {
		RID string `xml:"id,attr"`
	}
	type sldSz struct {
		CX int64 `xml:"cx,attr"`
		CY int64 `xml:"cy,attr"`
	}
	type presDoc struct {
		Slides []sldID `xml:"sldIdLst>sldId"`
		Size   sldSz   `xml:"sldSz"`
	}
	var doc presDoc
	if err := xml.Unmarshal(raw, &doc); err == nil && doc.Size.CX > 0 && doc.Size.CY > 0 {
		if float64(doc.Size.CX)/float64(doc.Size.CY) < 1.5 {
			deck.AspectRatio = "4:3"
		}
	}
	rels := readRels(files, "ppt/_rels/presentation.xml.rels")
	var paths []string
	for _, s := range doc.Slides {
		if tgt, ok := rels[s.RID]; ok {
			paths = append(paths, tgt)
		}
	}
	if len(paths) > 0 {
		return paths
	}
	for name := range files {
		if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
			paths = append(paths, name)
		}
	}
	sort.Slice(paths, func(i, j int) bool {
		return slideOrderNum(paths[i]) < slideOrderNum(paths[j])
	})
	return paths
}

func slideOrderNum(p string) int {
	base := strings.TrimPrefix(path.Base(p), "slide")
	base = strings.TrimSuffix(base, ".xml")
	n, _ := strconv.Atoi(base)
	return n
}

func attachSlideImages(files map[string]*zip.File, slidePath string, raw []byte, slide *Slide) {
	type picDoc struct {
		Pics []struct {
			NV struct {
				CNV struct {
					Name  string `xml:"name,attr"`
					Descr string `xml:"descr,attr"`
				} `xml:"cNvPr"`
			} `xml:"nvPicPr"`
			Blip struct {
				Inner struct {
					Embed string `xml:"embed,attr"`
				} `xml:"blip"`
			} `xml:"blipFill"`
		} `xml:"cSld>spTree>pic"`
	}
	var doc picDoc
	if err := xml.Unmarshal(raw, &doc); err != nil || len(doc.Pics) == 0 {
		return
	}
	dir, file := path.Split(slidePath)
	rels := readRels(files, path.Join(dir, "_rels", file+".rels"))
	for _, pic := range doc.Pics {
		target, ok := rels[pic.Blip.Inner.Embed]
		if !ok {
			continue
		}
		ext, _, ok := normalizeImageExt(target)
		if !ok {
			continue
		}
		imgBytes, ok := readZipPart(files, target)
		if !ok || len(imgBytes) > maxSlideImageBytes {
			continue
		}
		name := pic.NV.CNV.Name
		alt := pic.NV.CNV.Descr
		if slide.Layout == LayoutSplit && strings.HasPrefix(name, "ColImg") {
			if idx, err := strconv.Atoi(strings.TrimPrefix(name, "ColImg")); err == nil && idx >= 0 && idx < 4 {
				for len(slide.Columns) <= idx {
					slide.Columns = append(slide.Columns, Column{})
				}
				slide.Columns[idx].ImagePath = target
				slide.Columns[idx].ImageAlt = alt
				slide.Columns[idx].ImageData = imgBytes
				slide.Columns[idx].ImageExt = ext
				continue
			}
		}
		if len(slide.ImageData) == 0 {
			slide.ImagePath = target
			slide.ImageAlt = alt
			slide.ImageData = imgBytes
			slide.ImageExt = ext
		}
	}
}

func findNotesTarget(files map[string]*zip.File, slidePath string) string {
	dir, file := path.Split(slidePath)
	relsPath := path.Join(dir, "_rels", file+".rels")
	rels := readRels(files, relsPath)
	for _, target := range rels {
		if strings.Contains(target, "notesSlides/") {
			return target
		}
	}
	return ""
}

type xmlShape struct {
	name       string
	phType     string
	paragraphs []string
	plain      string
}

func parseShapes(raw []byte) []xmlShape {
	type rPr struct {
		Bold  string `xml:"b,attr"`
		Latin struct {
			Typeface string `xml:"typeface,attr"`
		} `xml:"latin"`
	}
	type run struct {
		Props rPr    `xml:"rPr"`
		Text  string `xml:"t"`
	}
	type para struct {
		Runs []run `xml:"r"`
	}
	type shape struct {
		NV struct {
			CNV struct {
				Name string `xml:"name,attr"`
			} `xml:"cNvPr"`
			NP struct {
				PH struct {
					Type string `xml:"type,attr"`
				} `xml:"ph"`
			} `xml:"nvPr"`
		} `xml:"nvSpPr"`
		Body struct {
			Paras []para `xml:"p"`
		} `xml:"txBody"`
	}
	type slideDoc struct {
		Shapes []shape `xml:"cSld>spTree>sp"`
	}
	var doc slideDoc
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	out := make([]xmlShape, 0, len(doc.Shapes))
	for _, sp := range doc.Shapes {
		var paras []string
		var plain []string
		for _, p := range sp.Body.Paras {
			var richBuf, plainBuf strings.Builder
			for _, r := range p.Runs {
				if r.Text == "" {
					continue
				}
				plainBuf.WriteString(r.Text)
				richBuf.WriteString(formatParsedRun(r.Text, r.Props.Bold == "1", isMonoFont(r.Props.Latin.Typeface)))
			}
			if s := strings.TrimSpace(richBuf.String()); s != "" {
				paras = append(paras, s)
			}
			if s := strings.TrimSpace(plainBuf.String()); s != "" {
				plain = append(plain, s)
			}
		}
		if len(plain) == 0 {
			continue
		}
		out = append(out, xmlShape{
			name:       sp.NV.CNV.Name,
			phType:     strings.ToLower(sp.NV.NP.PH.Type),
			paragraphs: paras,
			plain:      strings.Join(plain, "\n"),
		})
	}
	return out
}

func isMonoFont(f string) bool {
	low := strings.ToLower(f)
	return strings.Contains(low, "menlo") || strings.Contains(low, "consolas") || strings.Contains(low, "courier") || strings.Contains(low, "mono")
}

func formatParsedRun(text string, bold, mono bool) string {
	if mono {
		return "`" + text + "`"
	}
	if bold {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return text
		}
		// Keep trailing colon/space outside bold markers when matching Blitz lead-ins.
		lead := text[:len(text)-len(strings.TrimLeft(text, " "))]
		trail := text[len(strings.TrimRight(text, " ")):]
		return lead + "**" + strings.TrimSpace(text) + "**" + trail
	}
	return text
}

func parseSlideXML(raw []byte, index int) Slide {
	shapes := parseShapes(raw)
	byName := make(map[string]xmlShape, len(shapes))
	for _, sp := range shapes {
		byName[sp.name] = sp
	}

	if s, ok := reconstructBlitzSlide(byName, index); ok {
		return s
	}

	slide := Slide{Index: index, Layout: LayoutContent}
	for _, sp := range shapes {
		if (sp.phType == "title" || sp.phType == "ctrtitle") && slide.Title == "" {
			slide.Title = stripOuterBold(sp.plain)
			continue
		}
		if sp.phType == "subtitle" && slide.Subhead == "" {
			slide.Subhead = sp.plain
			continue
		}
		if slide.Title == "" && len(sp.paragraphs) == 1 && !strings.Contains(sp.plain, "\n") {
			slide.Title = stripOuterBold(sp.plain)
			continue
		}
		slide.Bullets = append(slide.Bullets, sp.paragraphs...)
	}
	if slide.Subhead != "" && len(slide.Bullets) == 0 {
		slide.Layout = LayoutTitle
	}
	if slide.Title == "" {
		slide.Title = fmt.Sprintf("Slide %d", index)
	}
	return slide
}

func stripOuterBold(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "**") && strings.HasSuffix(s, "**") && strings.Count(s, "**") == 2 {
		return strings.TrimSuffix(strings.TrimPrefix(s, "**"), "**")
	}
	return s
}

func reconstructBlitzSlide(byName map[string]xmlShape, index int) (Slide, bool) {
	if tt, ok := byName["TitleText"]; ok && len(tt.paragraphs) > 0 {
		s := Slide{Index: index, Layout: LayoutTitle, Title: stripOuterBold(tt.paragraphs[0])}
		if len(tt.paragraphs) > 1 {
			s.Subhead = tt.paragraphs[1]
		}
		return s, true
	}
	if t, ok := byName["Title"]; ok {
		if _, hasSub := byName["Subtitle"]; hasSub || byName["Footer"].plain != "" || byName["TitleKicker"].plain != "" {
			return Slide{
				Index:   index,
				Layout:  LayoutTitle,
				Title:   stripOuterBold(t.plain),
				Subhead: byName["Subtitle"].plain,
			}, true
		}
	}
	if st, ok := byName["SectionText"]; ok && len(st.paragraphs) > 0 {
		s := Slide{Index: index, Layout: LayoutSection, Title: stripOuterBold(st.paragraphs[0])}
		if len(st.paragraphs) > 1 {
			s.Subhead = st.paragraphs[1]
		}
		return s, true
	}
	if t, ok := byName["SectionTitle"]; ok {
		return Slide{
			Index:   index,
			Layout:  LayoutSection,
			Title:   stripOuterBold(t.plain),
			Subhead: byName["SectionSubhead"].plain,
		}, true
	}
	header, hasHeader := byName["Header"]
	if !hasHeader {
		return Slide{}, false
	}
	s := Slide{Index: index, Title: stripOuterBold(header.plain)}
	if _, ok := byName["ColHeader0"]; ok || byName["ColBullets0"].plain != "" {
		s.Layout = LayoutSplit
		for i := 0; i < 2; i++ {
			hdr := byName[fmt.Sprintf("ColHeader%d", i)]
			bul := byName[fmt.Sprintf("ColBullets%d", i)]
			if hdr.plain == "" && bul.plain == "" {
				continue
			}
			s.Columns = append(s.Columns, Column{
				Header: stripOuterBold(hdr.plain),
				Items:  bul.paragraphs,
			})
		}
		return s, true
	}
	if _, ok := byName["MetricText0"]; ok {
		s.Layout = LayoutMetrics
		for i := 0; ; i++ {
			mt, exists := byName[fmt.Sprintf("MetricText%d", i)]
			if !exists || len(mt.paragraphs) == 0 {
				break
			}
			val := stripOuterBold(mt.paragraphs[0])
			lbl := ""
			if len(mt.paragraphs) > 1 {
				lbl = stripOuterBold(mt.paragraphs[1])
			}
			delta := byName[fmt.Sprintf("MetricDelta%d", i)].plain
			var pos *bool
			if delta != "" {
				p := !strings.HasPrefix(delta, "-")
				pos = &p
			}
			s.Metrics = append(s.Metrics, MetricCard{Value: val, Label: lbl, Delta: delta, Positive: pos})
		}
		return s, true
	}
	if _, ok := byName["MetricVal0"]; ok {
		s.Layout = LayoutMetrics
		for i := 0; ; i++ {
			v, exists := byName[fmt.Sprintf("MetricVal%d", i)]
			if !exists {
				break
			}
			delta := byName[fmt.Sprintf("MetricDelta%d", i)].plain
			var pos *bool
			if delta != "" {
				p := !strings.HasPrefix(delta, "-")
				pos = &p
			}
			s.Metrics = append(s.Metrics, MetricCard{
				Value:    stripOuterBold(v.plain),
				Label:    stripOuterBold(byName[fmt.Sprintf("MetricLabel%d", i)].plain),
				Delta:    delta,
				Positive: pos,
			})
		}
		return s, true
	}
	if qt, ok := byName["QuoteText"]; ok && len(qt.paragraphs) > 0 {
		s.Layout = LayoutQuote
		s.QuoteText = qt.paragraphs[0]
		if len(qt.paragraphs) > 1 {
			author := strings.TrimPrefix(stripOuterBold(qt.paragraphs[1]), "—")
			s.QuoteAuthor = strings.TrimSpace(author)
		}
		return s, true
	}
	if q, ok := byName["QuoteBody"]; ok {
		s.Layout = LayoutQuote
		s.QuoteText = q.plain
		author := strings.TrimPrefix(byName["QuoteAuthor"].plain, "—")
		s.QuoteAuthor = strings.TrimSpace(author)
		return s, true
	}
	if _, ok := byName["StepText0"]; ok {
		s.Layout = LayoutTimeline
		for i := 0; ; i++ {
			st, exists := byName[fmt.Sprintf("StepText%d", i)]
			if !exists || len(st.paragraphs) == 0 {
				break
			}
			detail := ""
			if len(st.paragraphs) > 1 {
				detail = strings.Join(st.paragraphs[1:], "\n")
			}
			s.Steps = append(s.Steps, TimelineStep{
				Number: i + 1,
				Title:  stripOuterBold(st.paragraphs[0]),
				Detail: detail,
			})
		}
		return s, true
	}
	if _, ok := byName["StepTitle0"]; ok {
		s.Layout = LayoutTimeline
		for i := 0; ; i++ {
			st, exists := byName[fmt.Sprintf("StepTitle%d", i)]
			if !exists {
				break
			}
			s.Steps = append(s.Steps, TimelineStep{
				Number: i + 1,
				Title:  stripOuterBold(st.plain),
				Detail: byName[fmt.Sprintf("StepDetail%d", i)].plain,
			})
		}
		return s, true
	}
	if bul, ok := byName["Bullets"]; ok {
		s.Layout = LayoutContent
		s.Bullets = bul.paragraphs
		return s, true
	}
	return Slide{}, false
}

func extractAllText(raw []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	inT := false
	var parts []string
	var cur strings.Builder
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inT = true
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inT = false
			}
			if t.Name.Local == "p" && cur.Len() > 0 {
				parts = append(parts, strings.TrimSpace(cur.String()))
				cur.Reset()
			}
		case xml.CharData:
			if inT {
				cur.Write(t)
			}
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, strings.TrimSpace(cur.String()))
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}
