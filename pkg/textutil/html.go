// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package textutil holds small string helpers shared by tools and the TUI.
package textutil

import (
	"strings"

	"golang.org/x/net/html"
)

type htmlTextWriter struct {
	sb   strings.Builder
	skip int
	href string
}

func (w *htmlTextWriter) newline() {
	if s := w.sb.String(); len(s) > 0 && !strings.HasSuffix(s, "\n") {
		w.sb.WriteString("\n")
	}
}

func (w *htmlTextWriter) startTag(z *html.Tokenizer, tt html.TokenType) {
	name, hasAttr := z.TagName()
	switch tag := string(name); tag {
	case "script", "style", "noscript", "svg", "template", "iframe":
		if tt == html.StartTagToken {
			w.skip++
		}
	case "br", "p", "div", "section", "article", "tr", "table", "pre", "blockquote", "hr":
		w.newline()
	case "h1", "h2", "h3", "h4", "h5", "h6":
		w.newline()
		w.sb.WriteString(strings.Repeat("#", int(tag[1]-'0')) + " ")
	case "li":
		w.newline()
		w.sb.WriteString("- ")
	case "a":
		w.href = readHref(z, hasAttr)
	}
}

func readHref(z *html.Tokenizer, hasAttr bool) string {
	href := ""
	for hasAttr {
		var k, v []byte
		k, v, hasAttr = z.TagAttr()
		if string(k) == "href" && (strings.HasPrefix(string(v), "http://") || strings.HasPrefix(string(v), "https://")) {
			href = string(v)
		}
	}
	return href
}

func (w *htmlTextWriter) endTag(z *html.Tokenizer) {
	name, _ := z.TagName()
	switch string(name) {
	case "script", "style", "noscript", "svg", "template", "iframe":
		if w.skip > 0 {
			w.skip--
		}
	case "p", "div", "section", "article", "h1", "h2", "h3", "h4", "h5", "h6", "li", "tr", "pre", "blockquote":
		w.newline()
	case "a":
		if w.href != "" {
			w.sb.WriteString(" (" + w.href + ")")
			w.href = ""
		}
	}
}

func (w *htmlTextWriter) writeText(raw []byte) {
	if w.skip > 0 {
		return
	}
	text := strings.Join(strings.Fields(string(raw)), " ")
	if text == "" {
		return
	}
	if s := w.sb.String(); len(s) > 0 && !strings.HasSuffix(s, "\n") && !strings.HasSuffix(s, " ") {
		w.sb.WriteString(" ")
	}
	w.sb.WriteString(text)
}

// HTMLToText extracts readable text from HTML: scripts and styles are
// dropped, block elements become line breaks, headings and list items keep
// light Markdown markers, and links keep their absolute targets.
func HTMLToText(src string) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var w htmlTextWriter
	for {
		switch tt := z.Next(); tt {
		case html.ErrorToken:
			return collapseBlankLines(w.sb.String())
		case html.StartTagToken, html.SelfClosingTagToken:
			w.startTag(z, tt)
		case html.EndTagToken:
			w.endTag(z)
		case html.TextToken:
			w.writeText(z.Text())
		}
	}
}

func collapseBlankLines(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	blank := 0
	for _, l := range lines {
		l = strings.TrimRight(l, " ")
		if l == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
