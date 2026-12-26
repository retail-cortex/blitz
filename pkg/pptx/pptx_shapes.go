// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"fmt"
	"strings"
)

const (
	emuMonoFont    = "Menlo"
	emptyShapeBody = `<p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:endParaRPr lang="en-US"/></a:p></p:txBody>`
	shapeLocks     = `<p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr/>`
)

func formatTextBox(id int, name string, x, y, cx, cy int64, text, font, color string, sz int, bold bool, align string) string {
	bld := "0"
	if bold {
		bld = "1"
	}
	algn := "l"
	if align == "ctr" || align == "center" {
		algn = "ctr"
	}
	if align == "r" || align == "right" {
		algn = "r"
	}
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/>`+shapeLocks+`</p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>`+
		`<p:txBody><a:bodyPr wrap="square" rtlCol="0" anchor="t"><a:normAutofit/></a:bodyPr><a:lstStyle/>`+
		`<a:p><a:pPr algn="%s"/>`+
		`<a:r><a:rPr sz="%d" b="%s"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t>%s</a:t></a:r>`+
		`</a:p></p:txBody>`+
		`</p:sp>`,
		id, escapeXML(name), x, y, cx, cy, algn, sz, bld, color, font, escapeXML(text),
	)
}

func formatFlowTextBox(id int, name string, x, y, cx, cy int64, anchor string, lIns, rIns, tIns, bIns int64, paragraphsXML string) string {
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/>`+shapeLocks+`</p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>`+
		`<p:txBody><a:bodyPr wrap="square" rtlCol="0" lIns="%d" rIns="%d" tIns="%d" bIns="%d" anchor="%s"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody>`+
		`</p:sp>`,
		id, escapeXML(name), x, y, cx, cy, lIns, rIns, tIns, bIns, anchor, paragraphsXML,
	)
}

func formatRichTextBox(id int, name string, x, y, cx, cy int64, text, font, color, codeColor string, sz int, align string) string {
	algn := "l"
	if align == "ctr" || align == "center" {
		algn = "ctr"
	}
	var runs strings.Builder
	appendInlineRuns(&runs, text, font, color, codeColor, sz, false)
	para := fmt.Sprintf(`<a:p><a:pPr algn="%s"><a:lnSpc><a:spcPct val="118000"/></a:lnSpc></a:pPr>%s</a:p>`, algn, runs.String())
	return formatFlowTextBox(id, name, x, y, cx, cy, "t", 0, 0, 0, 0, para)
}

func formatCardShape(id int, name string, x, y, cx, cy int64, fillHex string, radius int64) string {
	return formatCardStyled(id, name, x, y, cx, cy, fillHex, fillHex, 9525, radius, false)
}

func formatCardStyled(id int, name string, x, y, cx, cy int64, fillHex, borderHex string, borderW, radius int64, shadow bool) string {
	geom := `<a:prstGeom prst="rect"><a:avLst/></a:prstGeom>`
	if radius > 0 {
		geom = fmt.Sprintf(`<a:prstGeom prst="roundRect"><a:avLst><a:gd name="adj" fmla="val %d"/></a:avLst></a:prstGeom>`, radius)
	}
	effect := ""
	if shadow {
		effect = `<a:effectLst><a:outerShdw blurRad="177800" dist="50800" dir="5400000" algn="ctr" rotWithShape="0"><a:srgbClr val="0F172A"><a:alpha val="12000"/></a:srgbClr></a:outerShdw></a:effectLst>`
	}
	ln := `<a:ln><a:noFill/></a:ln>`
	if borderW > 0 {
		ln = fmt.Sprintf(`<a:ln w="%d"><a:solidFill><a:srgbClr val="%s"/></a:solidFill></a:ln>`, borderW, borderHex)
	}
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/>`+shapeLocks+`</p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>%s`+
		`<a:solidFill><a:srgbClr val="%s"/></a:solidFill>`+
		`%s%s</p:spPr>`+
		emptyShapeBody+`</p:sp>`,
		id, escapeXML(name), x, y, cx, cy, geom, fillHex, ln, effect,
	)
}

func formatGradBar(id int, name string, x, y, cx, cy int64, startHex, endHex string, angle int64, radius int64) string {
	geom := `<a:prstGeom prst="rect"><a:avLst/></a:prstGeom>`
	if radius > 0 {
		geom = fmt.Sprintf(`<a:prstGeom prst="roundRect"><a:avLst><a:gd name="adj" fmla="val %d"/></a:avLst></a:prstGeom>`, radius)
	}
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/>`+shapeLocks+`</p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>%s`+
		`<a:gradFill rotWithShape="1"><a:gsLst><a:gs pos="0"><a:srgbClr val="%s"/></a:gs><a:gs pos="100000"><a:srgbClr val="%s"/></a:gs></a:gsLst><a:lin ang="%d" scaled="1"/></a:gradFill>`+
		`<a:ln><a:noFill/></a:ln>`+
		`</p:spPr>`+
		emptyShapeBody+`</p:sp>`,
		id, escapeXML(name), x, y, cx, cy, geom, startHex, endHex, angle,
	)
}

func formatGlowOrb(id int, name string, x, y, cx, cy int64, colorHex string, alphaPct int) string {
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/>`+shapeLocks+`</p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="ellipse"><a:avLst/></a:prstGeom>`+
		`<a:solidFill><a:srgbClr val="%s"><a:alpha val="%d"/></a:srgbClr></a:solidFill>`+
		`<a:ln><a:noFill/></a:ln>`+
		`</p:spPr>`+
		emptyShapeBody+`</p:sp>`,
		id, escapeXML(name), x, y, cx, cy, colorHex, alphaPct,
	)
}

func formatAmbientBackdrop(startID int, totalW, totalH int64, theme BrandTheme) (string, int) {
	id := startID
	alpha := 26000
	if theme.DarkMode {
		alpha = 32000
	}
	var b strings.Builder
	b.WriteString(formatGlowOrb(id, "GlowTopLeft", -totalW/6, -totalH/3, totalW*2/3, totalH, hexVal(theme.glowA()), alpha))
	id++
	b.WriteString(formatGlowOrb(id, "GlowRight", totalW*3/5, -totalH/10, totalW*3/5, totalH*5/6, hexVal(theme.glowB()), alpha*8/10))
	id++
	b.WriteString(formatGlowOrb(id, "GlowBottom", totalW/4, totalH*3/5, totalW*3/5, totalH*3/4, hexVal(theme.glowC()), alpha*8/10))
	id++
	return b.String(), id
}

func formatSlideFooter(startID int, totalW, totalH int64, deckTitle string, slideNum, totalSlides int, theme BrandTheme) (string, int) {
	id := startID
	mut := hexVal(theme.TextMutedColor)
	bdr := theme.borderHex()
	fontB := escapeXML(theme.FontBody)
	margin := totalW / 14
	lineY := totalH - 460000
	var b strings.Builder
	b.WriteString(formatCardStyled(id, "FooterRule", margin, lineY, totalW-2*margin, 12700, bdr, bdr, 0, 0, false))
	id++
	if deckTitle != "" {
		b.WriteString(formatTextBox(id, "FooterTitle", margin, lineY+70000, totalW*2/3, 280000, deckTitle, fontB, mut, 1000, false, "l"))
		id++
	}
	label := fmt.Sprintf("%02d / %02d", slideNum, totalSlides)
	b.WriteString(formatTextBox(id, "FooterNum", totalW-margin-1600000, lineY+70000, 1600000, 280000, label, fontB, mut, 1000, true, "r"))
	id++
	return b.String(), id
}

func formatBulletsBox(id int, name string, x, y, cx, cy int64, bullets []string, font, color string, sz int) string {
	return formatBulletsBoxStyled(id, name, x, y, cx, cy, bullets, font, color, color, color, sz, 1100)
}

func formatBulletsBoxStyled(id int, name string, x, y, cx, cy int64, bullets []string, font, leadColor, color, codeColor string, sz, spcBef int) string {
	var pb strings.Builder
	for _, it := range bullets {
		lead, rest := parseLeadIn(it)
		// ECMA-376 CT_TextParagraphProperties requires spcBef before buFont/buChar.
		fmt.Fprintf(&pb, `<a:p><a:pPr marL="304800" indent="-228600"><a:lnSpc><a:spcPct val="118000"/></a:lnSpc><a:spcBef><a:spcPts val="%d"/></a:spcBef><a:buFont typeface="Arial"/><a:buChar char="•"/></a:pPr>`, spcBef)
		if lead != "" {
			fmt.Fprintf(&pb, `<a:r><a:rPr sz="%d" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t xml:space="preserve">%s: </a:t></a:r>`,
				sz, leadColor, font, escapeXML(lead),
			)
			appendInlineRuns(&pb, rest, font, color, codeColor, sz, false)
		} else {
			appendInlineRuns(&pb, it, font, color, codeColor, sz, false)
		}
		pb.WriteString(`</a:p>`)
	}
	return fmt.Sprintf(`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="%d" name="%s"/>`+shapeLocks+`</p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>`+
		`<p:txBody><a:bodyPr wrap="square" lIns="0" rIns="0" tIns="0" bIns="0"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody>`+
		`</p:sp>`,
		id, escapeXML(name), x, y, cx, cy, pb.String(),
	)
}

func formatPicture(id int, name, alt, relID string, x, y, cx, cy int64, borderHex string, shadow bool) string {
	effect := ""
	if shadow {
		effect = `<a:effectLst><a:outerShdw blurRad="177800" dist="50800" dir="5400000" algn="ctr" rotWithShape="0"><a:srgbClr val="0F172A"><a:alpha val="14000"/></a:srgbClr></a:outerShdw></a:effectLst>`
	}
	return fmt.Sprintf(`<p:pic>`+
		`<p:nvPicPr><p:cNvPr id="%d" name="%s" descr="%s"/><p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr>`+
		`<p:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></p:blipFill>`+
		`<p:spPr><a:xfrm><a:off x="%d" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm>`+
		`<a:prstGeom prst="roundRect"><a:avLst><a:gd name="adj" fmla="val 3500"/></a:avLst></a:prstGeom>`+
		`<a:ln w="12700"><a:solidFill><a:srgbClr val="%s"/></a:solidFill></a:ln>`+
		`%s</p:spPr>`+
		`</p:pic>`,
		id, escapeXML(name), escapeXML(alt), escapeXML(relID), x, y, cx, cy, borderHex, effect,
	)
}

func appendInlineRuns(b *strings.Builder, text, font, color, codeColor string, sz int, defaultBold bool) {
	segs := parseInlineSegments(text)
	if len(segs) == 0 {
		return
	}
	for _, seg := range segs {
		t := escapeXML(seg.text)
		spaceAttr := ""
		if strings.HasPrefix(seg.text, " ") || strings.HasSuffix(seg.text, " ") {
			spaceAttr = ` xml:space="preserve"`
		}
		if seg.code {
			codeSz := max(sz-150, 900)
			fmt.Fprintf(b, `<a:r><a:rPr sz="%d" b="0"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t%s>%s</a:t></a:r>`,
				codeSz, codeColor, emuMonoFont, spaceAttr, t,
			)
			continue
		}
		bld := "0"
		if seg.bold || defaultBold {
			bld = "1"
		}
		fmt.Fprintf(b, `<a:r><a:rPr sz="%d" b="%s"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:rPr><a:t%s>%s</a:t></a:r>`,
			sz, bld, color, font, spaceAttr, t,
		)
	}
}
