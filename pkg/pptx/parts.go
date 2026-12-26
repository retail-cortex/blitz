// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"cmp"
	"fmt"
	"strings"
	"time"
)

const (
	xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	nsP       = "http://schemas.openxmlformats.org/presentationml/2006/main"
	nsA       = "http://schemas.openxmlformats.org/drawingml/2006/main"
	nsR       = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	nsPkg     = "http://schemas.openxmlformats.org/package/2006/relationships"
)

func escapeXML(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		// Strip XML 1.0 illegal control characters while keeping tab, LF, and CR.
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
			continue
		}
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func hexVal(hex string) string {
	return strings.ToUpper(strings.TrimPrefix(hex, "#"))
}

func packageRels() string {
	return xmlHeader + `<Relationships xmlns="` + nsPkg + `">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/>` +
		`</Relationships>`
}

func coreProps(title, author string, when time.Time) string {
	stamp := when.Format("2006-01-02T15:04:05Z")
	return xmlHeader + `<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<dc:title>` + escapeXML(title) + `</dc:title>` +
		`<dc:creator>` + escapeXML(cmp.Or(author, "Blitz")) + `</dc:creator>` +
		`<dcterms:created xsi:type="dcterms:W3CDTF">` + stamp + `</dcterms:created>` +
		`<dcterms:modified xsi:type="dcterms:W3CDTF">` + stamp + `</dcterms:modified>` +
		`</cp:coreProperties>`
}

func appProps(numSlides, numNotes int) string {
	return xmlHeader + fmt.Sprintf(
		`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes">`+
			`<TotalTime>0</TotalTime><Application>Blitz</Application><PresentationFormat>Widescreen</PresentationFormat>`+
			`<Slides>%d</Slides><Notes>%d</Notes><HiddenSlides>0</HiddenSlides><MMClips>0</MMClips>`+
			`<ScaleCrop>false</ScaleCrop><LinksUpToDate>false</LinksUpToDate><SharedDoc>false</SharedDoc>`+
			`<HyperlinksChanged>false</HyperlinksChanged><AppVersion>16.0000</AppVersion>`+
			`</Properties>`,
		numSlides, numNotes,
	)
}

func presPropsXML() string {
	return xmlHeader + `<p:presentationPr xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `"/>`
}

func viewPropsXML() string {
	return xmlHeader + `<p:viewPr xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `" lastView="sldThumbnailView">` +
		`<p:normalViewPr><p:restoredLeft sz="15611"/><p:restoredTop sz="94648"/></p:normalViewPr>` +
		`<p:slideViewPr><p:cSldViewPr snapToGrid="0"><p:cViewPr varScale="1"><p:scale><a:sx n="100" d="100"/><a:sy n="100" d="100"/></p:scale><p:origin x="0" y="0"/></p:cViewPr><p:guideLst/></p:cSldViewPr></p:slideViewPr>` +
		`<p:notesTextViewPr><p:cViewPr><p:scale><a:sx n="1" d="1"/><a:sy n="1" d="1"/></p:scale><p:origin x="0" y="0"/></p:cViewPr></p:notesTextViewPr>` +
		`<p:gridSpacing cx="76200" cy="76200"/>` +
		`</p:viewPr>`
}

func tableStylesXML() string {
	return xmlHeader + `<a:tblStyleLst xmlns:a="` + nsA + `" def="{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}"/>`
}

func defaultLevelStyles(sz int) string {
	var b strings.Builder
	for lvl := 1; lvl <= 9; lvl++ {
		marL := (lvl - 1) * 457200
		fmt.Fprintf(&b, `<a:lvl%dpPr marL="%d" algn="l" defTabSz="914400" rtl="0" eaLnBrk="1" latinLnBrk="0" hangingPunct="1">`+
			`<a:defRPr sz="%d" kern="1200"><a:solidFill><a:schemeClr val="tx1"/></a:solidFill><a:latin typeface="+mn-lt"/><a:ea typeface="+mn-ea"/><a:cs typeface="+mn-cs"/></a:defRPr>`+
			`</a:lvl%dpPr>`, lvl, marL, sz, lvl)
	}
	return b.String()
}

func presentationXML(deck *SlideDeck, hasNotes bool, notesMasterRelID string) string {
	w, h := deck.DimensionsEMU()
	var b strings.Builder
	b.WriteString(xmlHeader)
	b.WriteString(`<p:presentation xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `">`)
	b.WriteString(`<p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>`)
	if hasNotes && notesMasterRelID != "" {
		fmt.Fprintf(&b, `<p:notesMasterIdLst><p:notesMasterId r:id="%s"/></p:notesMasterIdLst>`, notesMasterRelID)
	}
	b.WriteString(`<p:sldIdLst>`)
	for i := range deck.Slides {
		fmt.Fprintf(&b, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, 2+i)
	}
	b.WriteString(`</p:sldIdLst>`)
	if deck.AspectRatio == "4:3" {
		fmt.Fprintf(&b, `<p:sldSz cx="%d" cy="%d" type="screen4x3"/>`, w, h)
	} else {
		fmt.Fprintf(&b, `<p:sldSz cx="%d" cy="%d"/>`, w, h)
	}
	b.WriteString(`<p:notesSz cx="6858000" cy="9144000"/>`)
	b.WriteString(`<p:defaultTextStyle><a:defPPr><a:defRPr lang="en-US"/></a:defPPr>` + defaultLevelStyles(1800) + `</p:defaultTextStyle>`)
	b.WriteString(`</p:presentation>`)
	return b.String()
}

func presentationRels(numSlides int, hasNotes bool, notesMasterRelID string) string {
	var b strings.Builder
	b.WriteString(xmlHeader + `<Relationships xmlns="` + nsPkg + `">`)
	b.WriteString(`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="slideMasters/slideMaster1.xml"/>`)
	nextID := 2
	for i := range numSlides {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide%d.xml"/>`, nextID, i+1)
		nextID++
	}
	if hasNotes && notesMasterRelID != "" {
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesMaster" Target="notesMasters/notesMaster1.xml"/>`, notesMasterRelID)
		nextID++
	}
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/presProps" Target="presProps.xml"/>`, nextID)
	nextID++
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/viewProps" Target="viewProps.xml"/>`, nextID)
	nextID++
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="theme/theme1.xml"/>`, nextID)
	nextID++
	fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/tableStyles" Target="tableStyles.xml"/>`, nextID)
	b.WriteString(`</Relationships>`)
	return b.String()
}

func themeXML(theme BrandTheme) string {
	pri := hexVal(theme.PrimaryColor)
	sec := hexVal(theme.SecondaryColor)
	acc := hexVal(theme.AccentColor)
	bg := hexVal(theme.BackgroundColor)
	tx := hexVal(theme.TextColor)
	fontH := escapeXML(theme.FontHeading)
	fontB := escapeXML(theme.FontBody)

	// ECMA-376 requires at least 3 entries in each fmtScheme style list,
	// and ST_CompoundLine uses "sng" (not "s").
	return xmlHeader + fmt.Sprintf(`<a:theme xmlns:a="%s" name="%s">`+
		`<a:themeElements>`+
		`<a:clrScheme name="BlitzTheme">`+
		`<a:dk1><a:srgbClr val="%s"/></a:dk1>`+
		`<a:lt1><a:srgbClr val="%s"/></a:lt1>`+
		`<a:dk2><a:srgbClr val="%s"/></a:dk2>`+
		`<a:lt2><a:srgbClr val="%s"/></a:lt2>`+
		`<a:accent1><a:srgbClr val="%s"/></a:accent1>`+
		`<a:accent2><a:srgbClr val="%s"/></a:accent2>`+
		`<a:accent3><a:srgbClr val="%s"/></a:accent3>`+
		`<a:accent4><a:srgbClr val="%s"/></a:accent4>`+
		`<a:accent5><a:srgbClr val="%s"/></a:accent5>`+
		`<a:accent6><a:srgbClr val="%s"/></a:accent6>`+
		`<a:hlink><a:srgbClr val="%s"/></a:hlink>`+
		`<a:folHlink><a:srgbClr val="%s"/></a:folHlink>`+
		`</a:clrScheme>`+
		`<a:fontScheme name="BlitzFonts">`+
		`<a:majorFont><a:latin typeface="%s"/><a:ea typeface=""/><a:cs typeface=""/></a:majorFont>`+
		`<a:minorFont><a:latin typeface="%s"/><a:ea typeface=""/><a:cs typeface=""/></a:minorFont>`+
		`</a:fontScheme>`+
		`<a:fmtScheme name="BlitzFormat">`+
		`<a:fillStyleLst>`+
		`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`+
		`<a:solidFill><a:schemeClr val="accent1"/></a:solidFill>`+
		`<a:solidFill><a:schemeClr val="accent2"/></a:solidFill>`+
		`</a:fillStyleLst>`+
		`<a:lnStyleLst>`+
		`<a:ln w="12700" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>`+
		`<a:ln w="19050" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>`+
		`<a:ln w="25400" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>`+
		`</a:lnStyleLst>`+
		`<a:effectStyleLst>`+
		`<a:effectStyle><a:effectLst/></a:effectStyle>`+
		`<a:effectStyle><a:effectLst/></a:effectStyle>`+
		`<a:effectStyle><a:effectLst/></a:effectStyle>`+
		`</a:effectStyleLst>`+
		`<a:bgFillStyleLst>`+
		`<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`+
		`<a:solidFill><a:schemeClr val="accent1"/></a:solidFill>`+
		`<a:solidFill><a:schemeClr val="accent2"/></a:solidFill>`+
		`</a:bgFillStyleLst>`+
		`</a:fmtScheme>`+
		`</a:themeElements>`+
		`<a:objectDefaults/>`+
		`<a:extraClrSchemeLst/>`+
		`</a:theme>`,
		nsA, escapeXML(theme.Name),
		tx, bg, sec, pri,
		pri, sec, acc, "38BDF8", "10B981", "F59E0B",
		acc, sec,
		fontH, fontB,
	)
}

func slideMasterXML(theme BrandTheme) string {
	bg := hexVal(theme.BackgroundColor)
	tx := hexVal(theme.TextColor)
	fontH := escapeXML(theme.FontHeading)
	fontB := escapeXML(theme.FontBody)

	return xmlHeader + fmt.Sprintf(`<p:sldMaster xmlns:a="%s" xmlns:r="%s" xmlns:p="%s">`+
		`<p:cSld>`+
		`<p:bg><p:bgPr><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:effectLst/></p:bgPr></p:bg>`+
		`<p:spTree>`+
		`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>`+
		`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`+
		`</p:spTree>`+
		`</p:cSld>`+
		`<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`+
		`<p:sldLayoutIdLst>`+
		`<p:sldLayoutId id="2147483649" r:id="rId1"/>`+
		`</p:sldLayoutIdLst>`+
		`<p:txStyles>`+
		`<p:titleStyle><a:lvl1pPr algn="l"><a:defRPr sz="4400" b="1"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:defRPr></a:lvl1pPr></p:titleStyle>`+
		`<p:bodyStyle><a:lvl1pPr algn="l"><a:defRPr sz="2000"><a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:latin typeface="%s"/></a:defRPr></a:lvl1pPr></p:bodyStyle>`+
		`<p:otherStyle><a:defPPr><a:defRPr lang="en-US"/></a:defPPr>`+defaultLevelStyles(1800)+`</p:otherStyle>`+
		`</p:txStyles>`+
		`</p:sldMaster>`,
		nsA, nsR, nsP, bg, tx, fontH, tx, fontB,
	)
}

func slideMasterRels() string {
	return xmlHeader + `<Relationships xmlns="` + nsPkg + `">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme1.xml"/>` +
		`</Relationships>`
}

func notesThemeXML() string {
	return themeXML(BrandTheme{
		Name:            "Office Theme",
		PrimaryColor:    "#156082",
		SecondaryColor:  "#E97132",
		AccentColor:     "#196B24",
		BackgroundColor: "#FFFFFF",
		TextColor:       "#000000",
		FontHeading:     "Calibri",
		FontBody:        "Calibri",
	})
}

func notesMasterXML(theme BrandTheme) string {
	return xmlHeader + `<p:notesMaster xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `">` +
		`<p:cSld>` +
		`<p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg>` +
		`<p:spTree>` +
		`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` +
		`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>` +
		`</p:spTree>` +
		`</p:cSld>` +
		`<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>` +
		`<p:notesStyle>` + defaultLevelStyles(1200) + `</p:notesStyle>` +
		`</p:notesMaster>`
}

func notesMasterRels() string {
	return xmlHeader + `<Relationships xmlns="` + nsPkg + `">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="../theme/theme2.xml"/>` +
		`</Relationships>`
}

func slideLayoutXML(theme BrandTheme) string {
	return xmlHeader + `<p:sldLayout xmlns:a="` + nsA + `" xmlns:r="` + nsR + `" xmlns:p="` + nsP + `" type="blank">` +
		`<p:cSld name="Blank"><p:spTree>` +
		`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` +
		`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>` +
		`</p:spTree></p:cSld>` +
		`<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>` +
		`</p:sldLayout>`
}

func slideLayoutRels() string {
	return xmlHeader + `<Relationships xmlns="` + nsPkg + `">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideMaster" Target="../slideMasters/slideMaster1.xml"/>` +
		`</Relationships>`
}

func slideRels(hasNotes bool, slideIndex int, images []slideImageRel) string {
	var b strings.Builder
	b.WriteString(xmlHeader + `<Relationships xmlns="` + nsPkg + `">`)
	b.WriteString(`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>`)
	if hasNotes {
		fmt.Fprintf(&b, `<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notesSlide%d.xml"/>`, slideIndex)
	}
	for _, img := range images {
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="%s"/>`, img.relID, escapeXML(img.target))
	}
	b.WriteString(`</Relationships>`)
	return b.String()
}

func notesSlideXML(notes string, slideIndex int) string {
	return xmlHeader + fmt.Sprintf(`<p:notes xmlns:a="%s" xmlns:r="%s" xmlns:p="%s">`+
		`<p:cSld><p:spTree>`+
		`<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>`+
		`<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>`+
		`<p:sp>`+
		`<p:nvSpPr><p:cNvPr id="2" name="Notes Placeholder"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr><p:ph type="body" idx="1"/></p:nvPr></p:nvSpPr>`+
		`<p:spPr><a:xfrm><a:off x="685800" y="685800"/><a:ext cx="5486400" cy="7772400"/></a:xfrm></p:spPr>`+
		`<p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r><a:rPr sz="1200"/><a:t>%s</a:t></a:r></a:p></p:txBody>`+
		`</p:sp>`+
		`</p:spTree></p:cSld>`+
		`<p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>`+
		`</p:notes>`,
		nsA, nsR, nsP, escapeXML(notes),
	)
}

func notesSlideRels(slideIndex int) string {
	return xmlHeader + fmt.Sprintf(`<Relationships xmlns="%s">`+
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesMaster" Target="../notesMasters/notesMaster1.xml"/>`+
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="../slides/slide%d.xml"/>`+
		`</Relationships>`,
		nsPkg, slideIndex,
	)
}

func contentTypesXML(numSlides int, notesIndices []int) string {
	var b strings.Builder
	b.WriteString(xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">`)
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>`)
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>`)
	b.WriteString(`<Default Extension="png" ContentType="image/png"/>`)
	b.WriteString(`<Default Extension="jpeg" ContentType="image/jpeg"/>`)
	b.WriteString(`<Default Extension="gif" ContentType="image/gif"/>`)
	b.WriteString(`<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>`)
	b.WriteString(`<Override PartName="/ppt/presProps.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presProps+xml"/>`)
	b.WriteString(`<Override PartName="/ppt/viewProps.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.viewProps+xml"/>`)
	b.WriteString(`<Override PartName="/ppt/tableStyles.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.tableStyles+xml"/>`)
	b.WriteString(`<Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/>`)
	b.WriteString(`<Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/>`)
	b.WriteString(`<Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>`)
	b.WriteString(`<Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`)
	b.WriteString(`<Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>`)

	for i := range numSlides {
		fmt.Fprintf(&b, `<Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`, i+1)
	}
	if len(notesIndices) > 0 {
		b.WriteString(`<Override PartName="/ppt/notesMasters/notesMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.notesMaster+xml"/>`)
		b.WriteString(`<Override PartName="/ppt/theme/theme2.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>`)
	}
	for _, n := range notesIndices {
		fmt.Fprintf(&b, `<Override PartName="/ppt/notesSlides/notesSlide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.notesSlide+xml"/>`, n)
	}

	b.WriteString(`</Types>`)
	return b.String()
}
