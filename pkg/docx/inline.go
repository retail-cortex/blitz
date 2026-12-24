// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package docx

import (
	"bytes"
	"cmp"
	"fmt"
	"image"
	_ "image/gif" // registers the GIF decoder
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"strconv"
	"strings"

	"github.com/retail-cortex/blitz/pkg/i18n"
	"github.com/retail-cortex/blitz/pkg/markdown"
	"github.com/yuin/goldmark/ast"
	east "github.com/yuin/goldmark/extension/ast"
)

// maxPixels bounds an image's size, so a hostile one can't exhaust memory.
const maxPixels = 40_000_000

const (
	relHyperlink = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink"
	relImage     = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/image"
)

func (w *writer) inlines(n ast.Node) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		w.inline(c)
	}
}

func (w *writer) inline(n ast.Node) {
	switch n := n.(type) {
	case *ast.Text:
		w.inlineText(n)
	case *ast.String:
		w.run(string(n.Value))
	case *ast.Link:
		w.hyperlink(string(n.Destination), func() { w.inlines(n) })
	case *ast.AutoLink:
		w.hyperlink(string(n.URL(w.src)), func() { w.run(string(n.Label(w.src))) })
	case *ast.Image:
		w.picture(string(n.Destination), markdown.PlainText(n, w.src), 0)
	case *markdown.Math:
		w.body.WriteString("<m:oMath>" + omml(n.Source) + "</m:oMath>")
	case *ast.RawHTML:
		w.inlineRawHTML(n)
	case *east.TaskCheckBox:
		w.inlineTaskCheckBox(n)
	default:
		if !w.inlineSpan(n) {
			w.inlines(n)
		}
	}
}

func (w *writer) inlineText(n *ast.Text) {
	w.run(string(markdown.TextOf(n, w.src)))
	switch {
	case n.HardLineBreak():
		w.body.WriteString("<w:r><w:br/></w:r>")
	case n.SoftLineBreak():
		w.run(" ")
	}
}

func (w *writer) inlineSpan(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.CodeSpan:
		saved := w.code
		w.code = true
		w.inlines(n)
		w.code = saved
	case *ast.Emphasis:
		bold, italic := w.bold, w.italic
		if n.Level >= 2 {
			w.bold = true
		} else {
			w.italic = true
		}
		w.inlines(n)
		w.bold, w.italic = bold, italic
	case *east.Strikethrough:
		saved := w.strike
		w.strike = true
		w.inlines(n)
		w.strike = saved
	default:
		return false
	}
	return true
}

func (w *writer) inlineRawHTML(n *ast.RawHTML) {
	// Skipped, as in the preview, except a picture as one <img>.
	var b strings.Builder
	for i := range n.Segments.Len() {
		seg := n.Segments.At(i)
		b.Write(seg.Value(w.src))
	}
	if pic, ok := markdown.HTMLPicture(b.String()); ok {
		w.picture(pic.Src, pic.Alt, pic.Width)
	}
}

func (w *writer) inlineTaskCheckBox(n *east.TaskCheckBox) {
	if n.IsChecked {
		w.run("☒ ")
		return
	}
	w.run("☐ ")
}

// hyperlink writes a link: to a heading ("#…"), or to anything else,
// which Word opens (a web page, a file beside the document).
func (w *writer) hyperlink(dest string, inner func()) {
	if w.link || dest == "" {
		inner()
		return
	}
	if target, ok := strings.CutPrefix(dest, "#"); ok {
		fmt.Fprintf(&w.body, `<w:hyperlink w:anchor="%s" w:history="1">`, bookmarkName(target))
	} else {
		id := w.rel(relHyperlink, dest, true)
		fmt.Fprintf(&w.body, `<w:hyperlink r:id="%s" w:history="1">`, id)
	}
	w.link = true
	inner()
	w.link = false
	w.body.WriteString("</w:hyperlink>")
}

// run writes text in the current style.
func (w *writer) run(s string) {
	if s == "" {
		return
	}
	var pr strings.Builder
	switch {
	case w.link:
		pr.WriteString(`<w:rStyle w:val="Hyperlink"/>`)
	case w.code:
		pr.WriteString(`<w:rStyle w:val="CodeChar"/>`)
	}
	if w.bold {
		pr.WriteString("<w:b/>")
	}
	if w.italic {
		pr.WriteString("<w:i/>")
	}
	if w.strike {
		pr.WriteString("<w:strike/>")
	}
	w.body.WriteString("<w:r>")
	if pr.Len() > 0 {
		w.body.WriteString("<w:rPr>" + pr.String() + "</w:rPr>")
	}
	w.body.WriteString(textRun(s) + "</w:r>")
}

// textRun is a run's text element, its spaces kept.
func textRun(s string) string {
	return `<w:t xml:space="preserve">` + escape(s) + "</w:t>"
}

// escape makes text safe in XML, dropping characters XML can't hold.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		default:
			if isValidXMLRune(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func isValidXMLRune(r rune) bool {
	if r == '\t' || r == '\n' || r == '\r' {
		return true
	}
	return r >= 0x20 && r != 0xFFFE && r != 0xFFFF && (r < 0xD800 || r > 0xDFFF)
}

// rel adds a relationship and returns its id.
func (w *writer) rel(kind, target string, external bool) string {
	id := fmt.Sprintf("rId%d", len(w.rels)+10) // rId1–9: the fixed parts
	w.rels = append(w.rels, rel{id: id, kind: kind, target: target, external: external})
	return id
}

// picture embeds a picture the caller lets it read, at width pixels (0:
// its own), scaled to the text width; anything else is written as its
// alt text.
func (w *writer) picture(dest, alt string, width int) {
	if w.o.ReadImage == nil || dest == "" || strings.HasPrefix(strings.TrimSpace(dest), "data:") || strings.Contains(dest, "://") {
		w.missing(alt, dest) // a data: or web picture, or nothing to read with
		return
	}
	data, err := w.o.ReadImage(dest)
	if err != nil || !w.embed(data, alt, width) {
		w.missing(alt, dest)
	}
}

// missing writes a picture that can't be embedded as its alt text.
func (w *writer) missing(alt, dest string) {
	saved := w.italic
	w.italic = true
	w.run(i18n.T("docx.image_placeholder", "name", cmp.Or(alt, dest)))
	w.italic = saved
}

// embed puts a picture's bytes in the document at width pixels (0: its
// own), scaled to the text width; false when they aren't a picture.
func (w *writer) embed(data []byte, alt string, width int) bool {
	ext, wpx, hpx := pictureKind(data)
	if ext == "" {
		return false
	}
	if width > 0 && wpx > 0 {
		wpx, hpx = width, hpx*width/wpx
	}
	w.pics++
	name := fmt.Sprintf("image%d.%s", w.pics, ext)
	w.media = append(w.media, media{name: name, data: data})
	id := w.rel(relImage, "media/"+name, false)
	blip := `<a:blip r:embed="` + id + `"/>`
	if ext == "svg" {
		// Word draws the SVG; older readers draw the fallback, a blank
		// PNG, as Word's own files carry one.
		w.pics++
		fallback := fmt.Sprintf("image%d.png", w.pics)
		w.media = append(w.media, media{name: fallback, data: blankPNG})
		fid := w.rel(relImage, "media/"+fallback, false)
		blip = `<a:blip r:embed="` + fid + `"><a:extLst><a:ext uri="{96DAC541-7B7A-43D3-8B79-37D633B846F1}"><asvg:svgBlip xmlns:asvg="http://schemas.microsoft.com/office/drawing/2016/SVG/main" r:embed="` + id + `"/></a:ext></a:extLst></a:blip>`
	}
	cx, cy := wpx*emuPerPx, hpx*emuPerPx
	if cx > w.textWidth {
		cx, cy = w.textWidth, cy*w.textWidth/cx
	}
	fmt.Fprintf(&w.body, `<w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0"><wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="Picture %d" descr="%s"/><wp:cNvGraphicFramePr><a:graphicFrameLocks noChangeAspect="1"/></wp:cNvGraphicFramePr><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic><pic:nvPicPr><pic:cNvPr id="%d" name="%s" descr="%s"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill>%s<a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r>`,
		cx, cy, w.pics, w.pics, escape(alt), w.pics, name, escape(alt), blip, cx, cy)
	return true
}

// pictureKind is a picture's extension and size in pixels, or "" when
// the bytes aren't one Word shows (PNG, JPEG, GIF, SVG).
func pictureKind(data []byte) (string, int, int) {
	if wpx, hpx, ok := svgSize(data); ok {
		return "svg", wpx, hpx
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width*cfg.Height > maxPixels {
		return "", 0, 0
	}
	return map[string]string{"jpeg": "jpeg", "png": "png", "gif": "gif"}[format], cfg.Width, cfg.Height
}

var (
	svgTag    = regexp.MustCompile(`(?is)<svg\b[^>]*>`)
	svgAttr   = regexp.MustCompile(`(?i)\b(width|height|viewBox)\s*=\s*["']([^"']*)["']`)
	svgNumber = regexp.MustCompile(`^\s*([0-9.]+)\s*(px)?\s*$`)
)

// svgStart is how an SVG file begins: its <svg> element, perhaps after an
// XML declaration, a doctype and comments.
var svgStart = regexp.MustCompile(`(?is)^\s*(<\?xml[^>]*>\s*)?(<!--.*?-->\s*|<!doctype[^>]*>\s*)*<svg\b[^>]*>`)

// svgSize is an SVG's size in pixels: its width and height, else its
// viewBox's, else 300 × 150 (as a browser draws one); ok is false when
// data isn't an SVG file (an HTML page with an <svg> in it isn't).
func svgSize(data []byte) (int, int, bool) {
	head := bytes.TrimPrefix(data[:min(len(data), 4096)], []byte("\xef\xbb\xbf")) // a UTF-8 byte order mark
	if !svgStart.Match(head) {
		return 0, 0, false
	}
	wpx, hpx, box := parseSVGAttrs(svgTag.Find(head))
	wpx, hpx = applySVGViewBox(wpx, hpx, box)
	if wpx <= 0 || hpx <= 0 {
		wpx, hpx = 300, 150
	}
	return int(wpx), int(hpx), true
}

func parseSVGAttrs(tag []byte) (wpx, hpx float64, box []string) {
	for _, m := range svgAttr.FindAllSubmatch(tag, -1) {
		v := string(m[2])
		switch strings.ToLower(string(m[1])) {
		case "width":
			if f, ok := parseSVGNumber(v); ok {
				wpx = f
			}
		case "height":
			if f, ok := parseSVGNumber(v); ok {
				hpx = f
			}
		case "viewbox":
			box = strings.Fields(strings.ReplaceAll(v, ",", " "))
		}
	}
	return wpx, hpx, box
}

func parseSVGNumber(v string) (float64, bool) {
	n := svgNumber.FindStringSubmatch(v)
	if n == nil {
		return 0, false
	}
	f, _ := strconv.ParseFloat(n[1], 64)
	return f, true
}

func applySVGViewBox(wpx, hpx float64, box []string) (float64, float64) {
	if (wpx > 0 && hpx > 0) || len(box) != 4 {
		return wpx, hpx
	}
	bw, _ := strconv.ParseFloat(box[2], 64)
	bh, _ := strconv.ParseFloat(box[3], 64)
	switch {
	case wpx > 0 && bw > 0:
		return wpx, wpx * bh / bw
	case hpx > 0 && bh > 0:
		return hpx * bw / bh, hpx
	default:
		return bw, bh
	}
}

// blankPNG is a 1 × 1 transparent PNG: an SVG's fallback.
var blankPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}
