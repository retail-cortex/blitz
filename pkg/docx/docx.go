// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package docx writes Markdown as a Word document (.docx, Office Open XML)
// in pure Go, for Export as Word, the export_docx tool and /export
// (spec_006_filetools FS-75): GitHub-flavoured Markdown parsed by
// goldmark, written as WordprocessingML with Word's own heading, list,
// quote, code and table styles, so the navigation pane, a table of
// contents and restyling work as in any Word document. Links stay links
// (to a heading too), local pictures are embedded (SVG too, and a lone HTML
// <img>), maths becomes Word equations, other raw HTML is skipped, and
// Mermaid diagrams are kept as their source.
package docx

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/markdown"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// Page sizes.
const (
	A4     = "A4"
	Letter = "Letter"
)

// Options shape a document.
type Options struct {
	// PageSize is A4 or Letter (default A4).
	PageSize string
	// Title is the document's title in its properties; default the first
	// heading.
	Title string
	// ReadImage returns the bytes of an image the Markdown refers to, by
	// its destination as written (relative to the Markdown file). nil
	// writes images as their alt text, as it does for any it can't read.
	ReadImage func(dest string) ([]byte, error)
	// Time is the document's creation date (default now).
	Time time.Time
	// Diagram returns a picture of a fenced block's diagram (a ```mermaid
	// block, by its text), and its width in pixels; ok false keeps the
	// block as its code. nil: every diagram stays code.
	Diagram func(lang, source string) (png []byte, width int, ok bool)
}

// ErrNotText is returned for input that isn't text.
var ErrNotText = errors.New("not a text file")

// Page geometry, in twentieths of a point (twips): 1 inch margins.
const (
	margin     = 1440
	emuPerTwip = 635
	emuPerPx   = 9525 // at 96 dpi
)

var pages = map[string][2]int{A4: {11906, 16838}, Letter: {12240, 15840}}

// Render writes Markdown as a .docx file's bytes.
func Render(src []byte, o Options) ([]byte, error) {
	if !utf8.Valid(src) || bytes.IndexByte(src, 0) >= 0 {
		return nil, ErrNotText
	}
	doc, src := markdown.Parse(src)
	size, ok := pages[o.PageSize]
	if !ok {
		size = pages[A4]
	}
	w := &writer{src: src, o: o, slugs: map[string]int{}, textWidth: (size[0] - 2*margin) * emuPerTwip}
	w.blocks(doc, para{})
	title := o.Title
	if title == "" {
		title = markdown.FirstHeading(doc, src)
	}
	when := o.Time
	if when.IsZero() {
		when = time.Now()
	}
	return w.pack(title, when.UTC(), size)
}

// para is how the paragraphs of a block are set: their style, list
// numbering and indent.
type para struct {
	style  string
	numID  int // 0: not numbered
	level  int // list nesting, from 0
	indent int // twips, for a list item's later paragraphs
	listed bool
}

// rel is one of the document's relationships: a hyperlink or an image.
type rel struct {
	id, kind, target string
	external         bool
}

type media struct {
	name string
	data []byte
}

// list is a numbered list's numbering instance: Word restarts a list's
// numbers only with a new one.
type list struct {
	start   int
	level   int
	ordered bool
}

type writer struct {
	src       []byte
	o         Options
	body      strings.Builder
	rels      []rel
	media     []media
	lists     []list
	slugs     map[string]int
	textWidth int // EMU
	pics      int
	marks     int
	// inline state
	bold, italic, strike, code bool
	link                       bool
}

func (w *writer) blocks(n ast.Node, p para) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		w.block(c, p)
		if p.numID != 0 {
			// Only an item's first paragraph has its number; the rest
			// line up under its text.
			p.numID, p.style = 0, "ListParagraph"
		}
	}
}

func (w *writer) block(n ast.Node, p para) {
	switch n := n.(type) {
	case *ast.Heading:
		w.heading(n)
	case *ast.Paragraph, *ast.TextBlock:
		w.paragraph(n, p)
	case *ast.ThematicBreak:
		w.body.WriteString(`<w:p><w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="BFBFBF"/></w:pBdr></w:pPr></w:p>`)
	case *ast.FencedCodeBlock:
		w.fencedCodeBlock(n, p)
	case *ast.CodeBlock:
		w.codeBlock(markdown.Lines(n, w.src), p)
	case *ast.Blockquote:
		p.style = "Quote"
		w.blocks(n, p)
	case *ast.List:
		w.list(n, p)
	case *east.Table:
		w.table(n)
	case *markdown.MathBlock:
		w.body.WriteString(`<w:p><w:pPr><w:jc w:val="center"/></w:pPr><m:oMathPara><m:oMath>` + omml(n.Source) + `</m:oMath></m:oMathPara></w:p>`)
	case *ast.HTMLBlock:
		w.htmlBlock(n, p)
	default:
		w.blocks(n, p)
	}
}

func isDiagramLang(lang string) bool {
	return strings.EqualFold(lang, "mermaid") ||
		strings.EqualFold(lang, "chart") ||
		strings.EqualFold(lang, "vega-lite")
}

func (w *writer) fencedCodeBlock(n *ast.FencedCodeBlock, p para) {
	lang := string(n.Language(w.src))
	lines := markdown.Lines(n, w.src)
	if isDiagramLang(lang) && w.embedDiagram(lang, lines) {
		return
	}
	w.codeBlock(lines, p)
	if strings.EqualFold(lang, "mermaid") {
		w.note(i18n.T("docx.mermaid_note"), p)
	}
}

func (w *writer) embedDiagram(lang string, lines []string) bool {
	if w.o.Diagram == nil {
		return false
	}
	// A picture that isn't one keeps the diagram/chart as its code.
	png, width, ok := w.o.Diagram(strings.ToLower(lang), strings.Join(lines, "\n"))
	if !ok {
		return false
	}
	if kind, _, _ := pictureKind(png); kind == "" {
		return false
	}
	w.body.WriteString(`<w:p><w:pPr><w:jc w:val="center"/></w:pPr>`)
	w.embed(png, "diagram", width)
	w.body.WriteString("</w:p>")
	return true
}

func (w *writer) htmlBlock(n *ast.HTMLBlock, p para) {
	// Raw HTML isn't written, as the app's preview doesn't draw it,
	// except a picture written as one <img>.
	if pic, ok := markdown.HTMLPicture(strings.Join(markdown.Lines(n, w.src), "\n")); ok {
		w.body.WriteString("<w:p>" + w.pPr(p))
		w.picture(pic.Src, pic.Alt, pic.Width)
		w.body.WriteString("</w:p>")
	}
}

// pPr is a paragraph's properties.
func (w *writer) pPr(p para) string {
	var b strings.Builder
	if p.style != "" {
		fmt.Fprintf(&b, `<w:pStyle w:val="%s"/>`, p.style)
	}
	if p.numID != 0 {
		fmt.Fprintf(&b, `<w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>`, p.level, p.numID)
	} else if p.indent > 0 {
		fmt.Fprintf(&b, `<w:ind w:left="%d"/>`, p.indent)
	}
	if b.Len() == 0 {
		return ""
	}
	return "<w:pPr>" + b.String() + "</w:pPr>"
}

func (w *writer) heading(n *ast.Heading) {
	level := min(max(n.Level, 1), 6)
	name := w.bookmark(markdown.PlainText(n, w.src))
	w.marks++
	fmt.Fprintf(&w.body, `<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr><w:bookmarkStart w:id="%d" w:name="%s"/>`, level, w.marks, name)
	w.inlines(n)
	fmt.Fprintf(&w.body, `<w:bookmarkEnd w:id="%d"/></w:p>`, w.marks)
}

func (w *writer) paragraph(n ast.Node, p para) {
	w.body.WriteString("<w:p>" + w.pPr(p))
	w.inlines(n)
	w.body.WriteString("</w:p>")
}

// note is a short muted line, in italics.
func (w *writer) note(s string, p para) {
	w.body.WriteString("<w:p>" + w.pPr(p) + `<w:r><w:rPr><w:i/><w:color w:val="767676"/></w:rPr>` + textRun(s) + "</w:r></w:p>")
}

// codeBlock is a line per paragraph in the Code style, spaces and tabs
// kept, with room above and below the block.
func (w *writer) codeBlock(lines []string, p para) {
	for i, l := range lines {
		w.body.WriteString(`<w:p><w:pPr><w:pStyle w:val="Code"/>`)
		switch {
		case len(lines) == 1:
			w.body.WriteString(`<w:spacing w:before="120" w:after="200"/>`)
		case i == 0:
			w.body.WriteString(`<w:spacing w:before="120"/>`)
		case i == len(lines)-1:
			w.body.WriteString(`<w:spacing w:after="200"/>`)
		}
		if p.indent > 0 || p.numID != 0 {
			fmt.Fprintf(&w.body, `<w:ind w:left="%d"/>`, max(p.indent, 720*(p.level+1)))
		}
		w.body.WriteString("</w:pPr><w:r>")
		for i, part := range strings.Split(l, "\t") {
			if i > 0 {
				w.body.WriteString("<w:tab/>")
			}
			w.body.WriteString(textRun(part))
		}
		w.body.WriteString("</w:r></w:p>")
	}
}

// maxListLevel is the deepest list level the numbering defines (Word's
// 0 to 8); a list nested deeper is drawn at it.
const maxListLevel = 8

func (w *writer) list(n *ast.List, p para) {
	level := 0
	if p.listed {
		level = min(p.level+1, maxListLevel)
	}
	numID := 1 // bullets: one shared list
	if n.IsOrdered() {
		w.lists = append(w.lists, list{start: n.Start, level: level, ordered: true})
		numID = len(w.lists) + 1
	}
	for item := n.FirstChild(); item != nil; item = item.NextSibling() {
		ip := para{style: "ListParagraph", numID: numID, level: level, indent: 720 * (level + 1), listed: true}
		if isTask(item) {
			ip.numID = 0 // its checkbox stands in for the bullet
		}
		w.blocks(item, ip)
	}
}

func isTask(item ast.Node) bool {
	if first := item.FirstChild(); first != nil {
		_, ok := first.FirstChild().(*east.TaskCheckBox)
		return ok
	}
	return false
}

func (w *writer) table(t *east.Table) {
	cols := len(t.Alignments)
	w.body.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/><w:tblLook w:val="04A0" w:firstRow="1" w:lastRow="0" w:firstColumn="0" w:lastColumn="0" w:noHBand="0" w:noVBand="1"/></w:tblPr><w:tblGrid>`)
	for range cols {
		fmt.Fprintf(&w.body, `<w:gridCol w:w="%d"/>`, (w.textWidth/emuPerTwip)/max(cols, 1))
	}
	w.body.WriteString("</w:tblGrid>")
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		_, header := row.(*east.TableHeader)
		w.body.WriteString("<w:tr>")
		if header {
			w.body.WriteString(`<w:trPr><w:tblHeader/></w:trPr>`)
		}
		i := 0
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			w.body.WriteString(`<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr><w:p><w:pPr><w:spacing w:after="0"/>`)
			if i < cols {
				if jc := justify(t.Alignments[i]); jc != "" {
					fmt.Fprintf(&w.body, `<w:jc w:val="%s"/>`, jc)
				}
			}
			w.body.WriteString("</w:pPr>")
			saved := w.bold
			w.bold = w.bold || header
			w.inlines(cell)
			w.bold = saved
			w.body.WriteString("</w:p></w:tc>")
			i++
		}
		// A row short of cells is filled out, as Word wants every row whole.
		for ; i < cols; i++ {
			w.body.WriteString(`<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr><w:p/></w:tc>`)
		}
		w.body.WriteString("</w:tr>")
	}
	// A table right after a table would merge with it; an empty
	// paragraph keeps them apart.
	w.body.WriteString(`</w:tbl><w:p/>`)
}

func justify(a east.Alignment) string {
	switch a {
	case east.AlignCenter:
		return "center"
	case east.AlignRight:
		return "right"
	}
	return ""
}

// bookmark is a heading's bookmark name, from its GitHub-style anchor
// ("Getting started" → "getting-started", a repeat "-1"), so a link to
// "#getting-started" finds it.
func (w *writer) bookmark(heading string) string {
	slug := anchor(heading)
	if n := w.slugs[slug]; n > 0 {
		w.slugs[slug] = n + 1
		slug = fmt.Sprintf("%s-%d", slug, n)
	} else {
		w.slugs[slug] = 1
	}
	return bookmarkName(slug)
}

// anchor is a heading's anchor as GitHub makes it: lower case, spaces as
// hyphens, punctuation dropped.
func anchor(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// bookmarkName is an anchor as Word allows a bookmark's name: letters,
// digits and underscores, a letter first, at most 40 characters.
func bookmarkName(slug string) string {
	var b strings.Builder
	b.WriteString("h_")
	for _, r := range slug {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	name := b.String()
	for utf8.RuneCountInString(name) > 40 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	return name
}
