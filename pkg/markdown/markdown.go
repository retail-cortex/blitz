// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package markdown parses Markdown the way Blitz's exporters read it
// (GitHub-flavoured, by goldmark, with $…$ and $$…$$ maths, a leading YAML
// front matter dropped, as the desktop preview reads it) and gives the plain text of its nodes, for the
// PDF and Word writers alike.
package markdown

import (
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// frontMatter is a leading YAML block.
var frontMatter = regexp.MustCompile(`\A---\r?\n(?s:.*?)\r?\n---\r?\n`)

// Parse parses src as GitHub-flavoured Markdown, without its front matter.
// It returns the document and the source its nodes point into.
func Parse(src []byte) (ast.Node, []byte) {
	src = frontMatter.ReplaceAll(src, nil)
	return goldmark.New(goldmark.WithExtensions(extension.GFM, mathExt)).Parser().Parse(text.NewReader(src)), src
}

// Unescape resolves backslash escapes and character references, as an
// HTML renderer would.
func Unescape(v []byte) []byte {
	return util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(v)))
}

// TextOf is a text node's text, unescaped unless it's raw.
func TextOf(n *ast.Text, src []byte) []byte {
	v := n.Value(src)
	if !n.IsRaw() {
		v = Unescape(v)
	}
	return v
}

// PlainText is the text of a node's inlines, without formatting; raw HTML
// is left out.
func PlainText(n ast.Node, src []byte) string {
	var b strings.Builder
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			switch c := c.(type) {
			case *ast.Text:
				b.Write(TextOf(c, src))
				if c.SoftLineBreak() || c.HardLineBreak() {
					b.WriteByte(' ')
				}
			case *ast.String:
				b.Write(c.Value)
			case *ast.AutoLink:
				b.Write(c.Label(src))
			case *Math:
				b.WriteString(c.Source)
			case *ast.RawHTML:
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return strings.TrimSpace(b.String())
}

// FirstHeading is the plain text of the document's first heading, or "".
func FirstHeading(doc ast.Node, src []byte) string {
	var title string
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if h, ok := n.(*ast.Heading); ok && entering {
			title = PlainText(h, src)
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return title
}

// Lines is a block's lines (a code block's), without the final newline.
func Lines(n ast.Node, src []byte) []string {
	var b strings.Builder
	l := n.Lines()
	for i := range l.Len() {
		seg := l.At(i)
		b.Write(seg.Value(src))
	}
	return strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
}

// LocalPath is where a picture or link written dest in the document at
// docPath (workspace-relative, with "/") points in the workspace, as the
// desktop app's preview resolves it (files/mdlinks.ts): percent-escapes
// decoded, a query and a fragment dropped, a leading "/" from the
// workspace's root, else from the document's folder. ok is false for a
// URL (http:, data:, …), a fragment alone, or a path that leaves the
// workspace.
func LocalPath(dest, docPath string) (rel string, ok bool) {
	return LocalPathInRoot(dest, docPath, "")
}

func cleanDest(dest string) (string, bool) {
	d := strings.TrimSpace(dest)
	if d == "" || strings.HasPrefix(d, "#") || strings.HasPrefix(d, "//") || strings.HasPrefix(d, `\\`) {
		return "", false
	}
	if !hasWindowsDrivePrefix(d) && scheme.MatchString(d) {
		return "", false
	}
	if i := strings.IndexAny(d, "?#"); i >= 0 {
		d = d[:i]
	}
	if u, err := url.PathUnescape(d); err == nil {
		d = u
	}
	if hasWindowsDrivePrefix(d) || strings.HasPrefix(d, "/") {
		d = strings.ReplaceAll(d, `\`, "/")
	}
	return d, d != ""
}

func cleanRootDir(root string) string {
	r := strings.ReplaceAll(strings.TrimSpace(root), `\`, "/")
	if r == "/" {
		return ""
	}
	if isDriveRoot(r) {
		return r
	}
	return strings.TrimRight(r, "/")
}

func walkRelSegments(parts []string, rel string) (string, bool) {
	for _, p := range strings.Split(rel, "/") {
		switch p {
		case "", ".":
		case "..":
			if len(parts) == 0 {
				return "", false
			}
			parts = parts[:len(parts)-1]
		default:
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, "/"), true
}

func resolveDocInRoot(docPath, r string) (string, bool) {
	doc := strings.ReplaceAll(docPath, "\\", "/")
	if r == "" {
		return doc, true
	}
	return trimRootPrefix(doc, r)
}

func stripRootOrDocDir(d, r, relDoc string) (string, []string, bool) {
	switch {
	case r != "" && hasWindowsDrivePrefix(d):
		sub, inRoot := trimRootPrefix(d, r)
		return sub, nil, inRoot && sub != ""
	case r != "" && strings.HasPrefix(d, r+"/"):
		return strings.TrimPrefix(d, r+"/"), nil, true
	case r != "" && d == r:
		return "", nil, false
	case !strings.HasPrefix(d, "/") && relDoc != "":
		if dir := path.Dir(relDoc); dir != "." {
			return d, strings.Split(dir, "/"), true
		}
	}
	return d, nil, true
}

// LocalPathInRoot resolves dest written inside docPath within owning external
// root (or "" for primary workspace-relative documents), confining traversal
// inside root and supporting Windows drive prefixes without scheme confusion.
func LocalPathInRoot(dest, docPath, root string) (rel string, ok bool) {
	d, ok := cleanDest(dest)
	if !ok {
		return "", false
	}
	r := cleanRootDir(root)
	if r == "" && hasWindowsDrivePrefix(d) {
		return "", false
	}
	relDoc, ok := resolveDocInRoot(docPath, r)
	if !ok {
		return "", false
	}
	d, parts, ok := stripRootOrDocDir(d, r, relDoc)
	if !ok {
		return "", false
	}
	joined, ok := walkRelSegments(parts, d)
	if !ok {
		return "", false
	}
	if r != "" {
		return joinRootAndRel(r, joined), true
	}
	return joined, true
}

func matchMountedRoot(d, primaryDir string, extRoots []string) (bestRoot, bestSub string, bestIsPrimary bool) {
	consider := func(raw string, isPrimary bool) {
		cand := cleanRootDir(raw)
		if cand == "" {
			return
		}
		sub, in := trimRootPrefix(d, cand)
		if !in {
			return
		}
		if bestRoot == "" || len(cand) > len(bestRoot) || (len(cand) == len(bestRoot) && !isPrimary && bestIsPrimary) {
			bestRoot, bestSub, bestIsPrimary = cand, sub, isPrimary
		}
	}
	consider(primaryDir, true)
	for _, r := range extRoots {
		consider(r, false)
	}
	return bestRoot, bestSub, bestIsPrimary
}

// LocalPathInRoots resolves dest written inside docPath against explicit
// mounted workspace/external root paths first (for canonical cross-root paths),
// falling back to LocalPathInRoot for paths relative to the owning root.
func LocalPathInRoots(dest, docPath, owningRoot, primaryDir string, extRoots []string) (string, bool) {
	d, ok := cleanDest(dest)
	if !ok {
		return "", false
	}
	if strings.HasPrefix(d, "/") || hasWindowsDrivePrefix(d) {
		if bestRoot, bestSub, bestIsPrimary := matchMountedRoot(d, primaryDir, extRoots); bestRoot != "" {
			if bestSub == "" {
				return "", false
			}
			joined, wok := walkRelSegments(nil, bestSub)
			if !wok {
				return "", false
			}
			if bestIsPrimary {
				return joined, true
			}
			return joinRootAndRel(bestRoot, joined), true
		}
	}
	return LocalPathInRoot(dest, docPath, owningRoot)
}

func isDriveRoot(r string) bool { return len(r) == 3 && hasWindowsDrivePrefix(r) }

func joinRootAndRel(root, rel string) string {
	if isDriveRoot(root) {
		return root + rel
	}
	return root + "/" + rel
}

func hasWindowsDrivePrefix(s string) bool {
	return len(s) >= 3 &&
		((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) &&
		s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

func trimDrivePrefix(p, r string) (string, bool) {
	if !hasWindowsDrivePrefix(r) || !hasWindowsDrivePrefix(p) || len(p) < len(r) || !strings.EqualFold(p[:len(r)], r) {
		return "", false
	}
	if len(p) == len(r) {
		return "", true
	}
	if p[len(r)] == '/' {
		return p[len(r)+1:], true
	}
	return "", false
}

func trimRootPrefix(p, r string) (string, bool) {
	if isDriveRoot(r) {
		if hasWindowsDrivePrefix(p) && strings.EqualFold(p[:3], r) {
			return p[3:], true
		}
		return "", false
	}
	if p == r {
		return "", true
	}
	if strings.HasPrefix(p, r+"/") {
		return p[len(r)+1:], true
	}
	return trimDrivePrefix(p, r)
}

var scheme = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:`)

// Picture is a picture written as HTML.
type Picture struct {
	Src, Alt string
	// Width is its width in pixels when the tag gives one, else 0.
	Width int
}

var (
	loneImg   = regexp.MustCompile(`(?is)^\s*<img\b((?:\s+[\w:-]+(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>` + "`" + `]+))?)*)\s*/?>\s*$`)
	attribute = regexp.MustCompile(`([\w:-]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>` + "`" + `]+)))?`)
)

// HTMLPicture is the picture in html when it's nothing but one <img> tag,
// as the preview shows one (raw HTML is otherwise left out): its src,
// alt and width.
func HTMLPicture(html string) (Picture, bool) {
	m := loneImg.FindStringSubmatch(html)
	if m == nil {
		return Picture{}, false
	}
	attrs := map[string]string{}
	for _, a := range attribute.FindAllStringSubmatch(m[1], -1) {
		attrs[strings.ToLower(a[1])] = htmlUnescape(a[2] + a[3] + a[4])
	}
	if attrs["src"] == "" {
		return Picture{}, false
	}
	p := Picture{Src: attrs["src"], Alt: attrs["alt"]}
	if w, err := strconv.Atoi(strings.TrimSuffix(attrs["width"], "px")); err == nil && w > 0 {
		p.Width = w
	}
	return p, true
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'").Replace(s)
}
