// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	hex6Re      = regexp.MustCompile(`^[0-9A-Fa-f]{6}$`)
	validCmpd   = []string{"sng", "dbl", "thickThin", "thinThick", "tri"}
	validSldSz  = []string{"screen4x3", "letter", "A4", "35mm", "overhead", "banner", "custom", "ledger", "A3", "B4ISO", "B5ISO", "hagakiCard"}
	pprOrder    = []string{"lnSpc", "spcBef", "spcAft", "buClrTx", "buClr", "buSzTx", "buSzPct", "buSzPts", "buFontTx", "buFont", "buNone", "buAutoNum", "buChar", "buBlip", "tabLst", "defRPr", "extLst"}
	rprOrder    = []string{"ln", "noFill", "solidFill", "gradFill", "blipFill", "pattFill", "grpFill", "effectLst", "effectDag", "highlight", "uLnTx", "uLn", "uFillTx", "uFill", "latin", "ea", "cs", "sym", "hlinkClick", "hlinkMouseOver", "rtl", "extLst"}
	spPrOrder   = []string{"xfrm", "prstGeom", "noFill", "solidFill", "gradFill", "blipFill", "pattFill", "grpFill", "ln", "effectLst", "effectDag", "scene3d", "sp3d", "extLst"}
	picOrder    = []string{"nvPicPr", "blipFill", "spPr", "style"}
	gradOrder   = []string{"gsLst", "lin", "path", "tileRect"}
	minThreeLst = []string{"fillStyleLst", "lnStyleLst", "effectStyleLst", "bgFillStyleLst"}
)

type xmlNode struct {
	name     string
	attrs    map[string]string
	children []*xmlNode
}

func attachElement(stack []*xmlNode, root *xmlNode, start xml.StartElement) ([]*xmlNode, *xmlNode) {
	attrs := make(map[string]string, len(start.Attr))
	for _, a := range start.Attr {
		attrs[a.Name.Local] = a.Value
	}
	n := &xmlNode{name: start.Name.Local, attrs: attrs}
	if len(stack) > 0 {
		parent := stack[len(stack)-1]
		parent.children = append(parent.children, n)
	}
	if len(stack) == 0 {
		root = n
	}
	return append(stack, n), root
}

func parseXMLTree(t *testing.T, name string, data []byte) *xmlNode {
	t.Helper()
	for i, b := range data {
		assert.Falsef(t, b < 0x20 && b != '\t' && b != '\n' && b != '\r', "%s: illegal XML control byte 0x%02x at offset %d", name, b, i)
	}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []*xmlNode
	var root *xmlNode
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		require.NoErrorf(t, err, "%s: invalid XML", name)
		switch tok := tok.(type) {
		case xml.StartElement:
			stack, root = attachElement(stack, root, tok)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	require.NotNilf(t, root, "%s: empty XML document", name)
	return root
}

func readZipParts(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	parts := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		rc.Close()
		require.NoError(t, err)
		parts[f.Name] = b
	}
	return parts
}

func checkContentTypes(t *testing.T, parts map[string][]byte) {
	t.Helper()
	ctRaw, ok := parts["[Content_Types].xml"]
	require.True(t, ok, "missing [Content_Types].xml")
	root := parseXMLTree(t, "[Content_Types].xml", ctRaw)
	defaults := map[string]bool{}
	overrides := map[string]bool{}
	for _, c := range root.children {
		if c.name == "Default" {
			defaults[strings.ToLower(c.attrs["Extension"])] = true
		}
		if c.name == "Override" {
			part := strings.TrimPrefix(c.attrs["PartName"], "/")
			overrides[part] = true
			_, exists := parts[part]
			assert.Truef(t, exists, "Content_Types Override references missing part %q", part)
		}
	}
	for name := range parts {
		if name == "[Content_Types].xml" {
			continue
		}
		ext := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
		assert.Truef(t, overrides[name] || defaults[ext], "part %q has no Content_Types entry", name)
	}
}

func checkRelationships(t *testing.T, parts map[string][]byte) {
	t.Helper()
	for name, raw := range parts {
		if !strings.HasSuffix(name, ".rels") {
			continue
		}
		root := parseXMLTree(t, name, raw)
		base := ""
		if name != "_rels/.rels" {
			base = strings.Split(name, "/_rels/")[0]
		}
		seenIDs := map[string]bool{}
		for _, rel := range root.children {
			if rel.name != "Relationship" {
				continue
			}
			id := rel.attrs["Id"]
			assert.Falsef(t, seenIDs[id], "%s: duplicate Relationship Id %q", name, id)
			seenIDs[id] = true
			if rel.attrs["TargetMode"] == "External" {
				continue
			}
			tgt := rel.attrs["Target"]
			resolved := path.Clean(path.Join(base, tgt))
			resolved = strings.TrimPrefix(resolved, "/")
			_, exists := parts[resolved]
			assert.Truef(t, exists, "%s: broken Target %q -> %q", name, tgt, resolved)
		}
	}
}

func checkChildOrder(t *testing.T, part string, node *xmlNode, order []string) {
	t.Helper()
	lastIdx := -1
	var names []string
	for _, c := range node.children {
		names = append(names, c.name)
		idx := slices.Index(order, c.name)
		if idx < 0 {
			continue
		}
		assert.GreaterOrEqualf(t, idx, lastIdx, "%s: <%s> child order violation: %v", part, node.name, names)
		lastIdx = idx
	}
}

func walkXML(node *xmlNode, fn func(*xmlNode)) {
	fn(node)
	for _, c := range node.children {
		walkXML(c, fn)
	}
}

func checkPartSchema(t *testing.T, name string, root *xmlNode) {
	t.Helper()
	seenCNV := map[string]bool{}
	walkXML(root, func(n *xmlNode) {
		switch n.name {
		case "cNvPr":
			id := n.attrs["id"]
			assert.Falsef(t, seenCNV[id], "%s: duplicate cNvPr id=%q", name, id)
			seenCNV[id] = true
		case "srgbClr":
			assert.Regexpf(t, hex6Re, n.attrs["val"], "%s: invalid srgbClr val %q", name, n.attrs["val"])
		case "ln":
			if cmpd, ok := n.attrs["cmpd"]; ok {
				assert.Containsf(t, validCmpd, cmpd, "%s: invalid a:ln cmpd %q", name, cmpd)
			}
			if w, ok := n.attrs["w"]; ok && w == "0" {
				for _, c := range n.children {
					assert.NotEqualf(t, "solidFill", c.name, "%s: a:ln w=0 should use <a:noFill/> instead of <a:solidFill>", name)
				}
			}
		case "sldSz":
			if typ, ok := n.attrs["type"]; ok {
				assert.Containsf(t, validSldSz, typ, "%s: invalid p:sldSz type %q", name, typ)
			}
		case "pPr", "defPPr", "lvl1pPr":
			checkChildOrder(t, name, n, pprOrder)
		case "rPr", "defRPr", "endParaRPr":
			checkChildOrder(t, name, n, rprOrder)
		case "spPr":
			checkChildOrder(t, name, n, spPrOrder)
		case "pic":
			checkChildOrder(t, name, n, picOrder)
		case "gradFill":
			checkChildOrder(t, name, n, gradOrder)
		}
		if slices.Contains(minThreeLst, n.name) {
			assert.GreaterOrEqualf(t, len(n.children), 3, "%s: <%s> requires at least 3 children per ECMA-376", name, n.name)
		}
	})
}

func assertValidOpenXML(t *testing.T, pptxBytes []byte) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(pptxBytes), int64(len(pptxBytes)))
	require.NoError(t, err)
	for _, f := range zr.File {
		assert.Zerof(t, f.Flags&0x8, "zip entry %q uses streaming data descriptor flag 0x8", f.Name)
		assert.Equalf(t, uint16(20), f.ReaderVersion, "zip entry %q must set ReaderVersion=20 for Deflate", f.Name)
		assert.Equalf(t, uint16(20), f.CreatorVersion, "zip entry %q must set CreatorVersion=20", f.Name)
		month := (f.ModifiedDate >> 5) & 0x0f
		assert.GreaterOrEqualf(t, month, uint16(1), "zip entry %q has invalid MS-DOS month 0", f.Name)
	}
	parts := readZipParts(t, pptxBytes)
	for _, req := range []string{"ppt/presProps.xml", "ppt/viewProps.xml", "ppt/tableStyles.xml"} {
		_, ok := parts[req]
		assert.Truef(t, ok, "missing required PowerPoint part %q", req)
	}
	checkContentTypes(t, parts)
	checkRelationships(t, parts)
	for name, raw := range parts {
		if !strings.HasSuffix(name, ".xml") {
			continue
		}
		checkPartSchema(t, name, parseXMLTree(t, name, raw))
	}
}

func TestRenderPPTXAllLayoutsOpenXMLValid(t *testing.T) {
	cases := []struct {
		name  string
		theme BrandTheme
	}{
		{"modern-navy", DefaultBrandTheme()},
		{"dark-slate", DarkBrandTheme()},
		{"swiss-editorial", SwissEditorialTheme()},
		{"electric-studio", ElectricStudioTheme()},
	}
	md := `---
title: "ECMA-376 Validation Deck"
subtitle: "Every Layout"
author: "Blitz"
date: "2026-12-25"
---

# Title Slide
## Subtitle Here
<!-- note: Opening note with control char ` + "\x07" + ` and <xml> & "quotes" -->

---
<!-- layout: section -->
# Part One
## Foundations

---
<!-- layout: split -->
# Split Slide
## Left Column
- **Lead A**: Detail A
- Plain item A
|||
## Right Column
- **Lead B**: Detail B
- Plain item B
<!-- note: Split notes -->

---
<!-- layout: metrics -->
# Metrics
### 80%
- Savings
- +80%
### 10ms
- Latency
- -5ms

---
<!-- layout: quote -->
# Quote
> "Fast and clean."
— Engineer

---
<!-- layout: timeline -->
# Timeline Roadmap
1. **Step 1**: First phase
2. **Step 2**: Second phase

---
# Content Slide
- **Key**: Value
- **Whole Bold**
- Regular line
`
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deck, err := ParseMarkdown([]byte(md), WithTheme(tc.theme))
			require.NoError(t, err)
			// Deliberately skew Index to verify Render uses contiguous 1-based numbering.
			deck.Slides[0].Index = 99
			out, err := Render(deck)
			require.NoError(t, err)
			assertValidOpenXML(t, out)
		})
	}
}

func TestEscapeXMLStripsControlChars(t *testing.T) {
	got := escapeXML("ok\x00\x07\x0b\t\n\r<&>\"'")
	assert.Equal(t, "ok\t\n\r&lt;&amp;&gt;&quot;&apos;", got)
}
