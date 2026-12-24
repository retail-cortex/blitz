// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrNotDocx means the bytes aren't a Word document (a zip with
// word/document.xml).
var ErrNotDocx = errors.New("not a Word document")

// ErrTooLarge means the document's text (word/document.xml) is over
// maxDocumentXML: too large to preview, though it may well be a Word
// document.
var ErrTooLarge = errors.New("the document is too large to preview")

// maxDocumentXML bounds how much of word/document.xml is read (a var for
// tests).
var maxDocumentXML int64 = 64 << 20

// ToMarkdown reads a Word document's text as Markdown, for a preview:
// paragraphs, headings (Heading1–6, Title), bold and italic runs, bulleted
// and numbered list items, tables (their cells' text), hyperlinks' text and
// line breaks. Images, comments, headers and footers are left out.
func ToMarkdown(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNotDocx, err)
	}
	var doc *zip.File
	var relsFile *zip.File
	for _, f := range zr.File {
		switch f.Name {
		case "word/document.xml":
			doc = f
		case "word/_rels/document.xml.rels":
			relsFile = f
		}
	}
	if doc == nil {
		return "", fmt.Errorf("%w: no word/document.xml", ErrNotDocx)
	}
	rels := readRels(relsFile)
	rc, err := doc.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	lr := &io.LimitedReader{R: rc, N: maxDocumentXML + 1} // a byte past the limit tells a cut from an end
	md, err := readBody(xml.NewDecoder(lr), rels)
	if lr.N <= 0 {
		return "", fmt.Errorf("%w: its text is over %d MB", ErrTooLarge, maxDocumentXML>>20)
	}
	return md, err
}

// readPara is a paragraph as read: its style, whether it's a list item, and
// its text.
type readPara struct {
	style string
	list  bool
	text  strings.Builder
}

func readRels(f *zip.File) map[string]string {
	if f == nil {
		return nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil
	}
	defer rc.Close()
	dec := xml.NewDecoder(&io.LimitedReader{R: rc, N: 1 << 20})
	rels := make(map[string]string)
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "Relationship" {
			id := attr(se, "Id")
			target := attr(se, "Target")
			if id != "" && target != "" {
				rels[id] = target
			}
		}
	}
	return rels
}

// bodyReader holds the streaming state while decoding word/document.xml.
type bodyReader struct {
	rels        map[string]string
	out         []string
	p           *readPara
	bold        bool
	italic      bool
	inText      bool
	inHyperlink bool
	linkTarget  string
	linkText    strings.Builder
	// A table: its rows of cells, each cell's paragraphs joined.
	table [][]string
	row   []string
	cell  []string
	depth int // table nesting: inner tables' text joins their cell
}

func readBody(dec *xml.Decoder, rels map[string]string) (string, error) {
	r := &bodyReader{rels: rels}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("%w: %v", ErrNotDocx, err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			r.startElement(t)
		case xml.CharData:
			r.charData(t)
		case xml.EndElement:
			r.endElement(t)
		}
	}
	return strings.Join(r.out, "\n\n") + "\n", nil
}

func (r *bodyReader) startElement(t xml.StartElement) {
	if r.startTableElement(t.Name.Local) || r.startRunElement(t) {
		return
	}
	switch t.Name.Local {
	case "p":
		r.p = &readPara{}
	case "pStyle":
		if r.p != nil {
			r.p.style = attr(t, "val")
		}
	case "numPr":
		if r.p != nil {
			r.p.list = true
		}
	case "hyperlink":
		r.startHyperlink(t)
	}
}

func (r *bodyReader) startTableElement(name string) bool {
	switch name {
	case "tbl":
		r.depth++
		if r.depth == 1 {
			r.table = nil
		}
	case "tr":
		if r.depth == 1 {
			r.row = nil
		}
	case "tc":
		if r.depth == 1 {
			r.cell = nil
		}
	default:
		return false
	}
	return true
}

func (r *bodyReader) startRunElement(t xml.StartElement) bool {
	switch t.Name.Local {
	case "r":
		r.bold, r.italic = false, false
	case "b":
		r.bold = isToggleOn(t)
	case "i":
		r.italic = isToggleOn(t)
	case "t":
		r.inText = true
	case "br":
		r.writePara("  \n")
	case "tab":
		r.writePara("\t")
	default:
		return false
	}
	return true
}

func isToggleOn(t xml.StartElement) bool {
	v := attr(t, "val")
	return v != "0" && v != "false"
}

func (r *bodyReader) writePara(s string) {
	if r.p != nil {
		r.p.text.WriteString(s)
	}
}

func (r *bodyReader) startHyperlink(t xml.StartElement) {
	id := attr(t, "id")
	if id == "" || r.rels == nil {
		return
	}
	if tgt := r.rels[id]; tgt != "" {
		r.inHyperlink = true
		r.linkTarget = tgt
		r.linkText.Reset()
	}
}

func (r *bodyReader) charData(t xml.CharData) {
	if !r.inText || r.p == nil {
		return
	}
	s := formatRun(string(t), r.bold, r.italic)
	if r.inHyperlink {
		r.linkText.WriteString(s)
	} else {
		r.p.text.WriteString(s)
	}
}

func formatRun(s string, bold, italic bool) string {
	if strings.TrimSpace(s) == "" {
		return s
	}
	switch {
	case bold && italic:
		return "***" + s + "***"
	case bold:
		return "**" + s + "**"
	case italic:
		return "*" + s + "*"
	}
	return s
}

func (r *bodyReader) endElement(t xml.EndElement) {
	switch t.Name.Local {
	case "hyperlink":
		r.endHyperlink()
	case "t":
		r.inText = false
	case "p":
		r.endParagraph()
	case "tc":
		if r.depth == 1 {
			r.row = append(r.row, strings.Join(r.cell, " "))
		}
	case "tr":
		if r.depth == 1 {
			r.table = append(r.table, r.row)
		}
	case "tbl":
		if r.depth == 1 {
			r.out = append(r.out, tableMarkdown(r.table))
		}
		r.depth--
	}
}

func (r *bodyReader) endHyperlink() {
	if !r.inHyperlink {
		return
	}
	if r.p != nil {
		txt := strings.TrimSpace(r.linkText.String())
		if txt != "" && r.linkTarget != "" {
			r.p.text.WriteString("[" + txt + "](" + r.linkTarget + ")")
		} else {
			r.p.text.WriteString(r.linkText.String())
		}
	}
	r.inHyperlink = false
	r.linkTarget = ""
	r.linkText.Reset()
}

func (r *bodyReader) endParagraph() {
	if r.p == nil {
		return
	}
	line := paraMarkdown(r.p)
	if r.depth > 0 {
		r.cell = append(r.cell, strings.TrimSpace(r.p.text.String()))
	} else if line != "" {
		r.out = append(r.out, line)
	}
	r.p = nil
}

func paraMarkdown(p *readPara) string {
	text := strings.TrimRight(p.text.String(), " \t")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	style := strings.ToLower(p.style)
	switch {
	case style == "title":
		return "# " + text
	case strings.HasPrefix(style, "heading") && len(style) == len("heading")+1 && style[len(style)-1] >= '1' && style[len(style)-1] <= '6':
		return strings.Repeat("#", int(style[len(style)-1]-'0')) + " " + text
	case p.list || strings.Contains(style, "list"):
		return "- " + text
	}
	return text
}

func tableMarkdown(rows [][]string) string {
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	line := func(cells []string) string {
		parts := make([]string, width)
		for i := range parts {
			if i < len(cells) {
				parts[i] = strings.ReplaceAll(cells[i], "|", `\|`)
			}
		}
		return "| " + strings.Join(parts, " | ") + " |"
	}
	lines := []string{line(rows[0]), "|" + strings.Repeat(" --- |", width)}
	for _, r := range rows[1:] {
		lines = append(lines, line(r))
	}
	return strings.Join(lines, "\n")
}

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
