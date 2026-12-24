// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package images

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/retail-cortex/blitz/pkg/pdftext"
	"google.golang.org/genai"
)

// Part is the history reference for img.
func Part(img *Image) *genai.Part {
	return &genai.Part{FileData: &genai.FileData{FileURI: img.URI(), MIMEType: img.MIME, DisplayName: img.Name}}
}

// ToolResultKey marks a tool result that carries an image: its value is an
// Image.URI, and Expand places the picture right after the result.
const ToolResultKey = "image_uri"

func isRef(p *genai.Part) bool {
	return p != nil && p.FileData != nil && strings.HasPrefix(p.FileData.FileURI, URIScheme)
}

func toolImageRef(p *genai.Part) (string, bool) {
	if p == nil || p.FunctionResponse == nil {
		return "", false
	}
	uri, ok := p.FunctionResponse.Response[ToolResultKey].(string)
	return uri, ok && strings.HasPrefix(uri, URIScheme)
}

// Route is how a stored file goes to the model about to answer.
type Route int

// The routes.
const (
	// RouteInline sends the bytes in the request.
	RouteInline Route = iota
	// RouteText sends text instead: a PDF's text, a text file's content.
	RouteText
	// RouteNote sends a note that the model can't take the file.
	RouteNote
	// RouteUpload sends a reference to the file in the provider's own
	// store (Gemini's Files API), uploading it first.
	RouteUpload
)

// MediaPolicy routes a stored file of type mime, size bytes and (a PDF)
// pages for the model about to answer.
type MediaPolicy func(mime string, size int64, pages int) Route

// Uploader puts a stored file (path, of type mime, named by its SHA-256)
// in the provider's own store and returns its reference there.
type Uploader func(ctx context.Context, path, mime, sha string) (*genai.FileData, error)

// HasRefs reports whether any content refers to a stored image.
func HasRefs(contents []*genai.Content) bool {
	for _, c := range contents {
		if c == nil {
			continue
		}
		for _, p := range c.Parts {
			if _, ok := toolImageRef(p); ok || isRef(p) {
				return true
			}
		}
	}
	return false
}

// Expand returns contents with stored-file references replaced by what
// the model about to answer takes, as route says (nil: Inline for images,
// Text for PDFs and text files, Note for audio and video): the bytes; a
// PDF's text in a <document> block or a text file's in a <file> block; a
// note; or a reference to the file uploaded with up. A tool result's file
// follows the result. Inputs are never modified: they are usually the
// session's own events. A missing file, or a nil store, becomes a short
// note instead so the request still works; an upload that fails is an
// error.
func Expand(ctx context.Context, contents []*genai.Content, s *Store, route MediaPolicy, up Uploader) ([]*genai.Content, error) {
	if !HasRefs(contents) {
		return contents, nil
	}
	out := make([]*genai.Content, len(contents))
	for i, c := range contents {
		expanded, err := s.expandContent(ctx, c, route, up)
		if err != nil {
			return nil, err
		}
		out[i] = expanded
	}
	return out, nil
}

type partRefInfo struct {
	uri          string
	name         string
	keepOriginal bool
}

func partRef(p *genai.Part) (partRefInfo, bool) {
	if isRef(p) {
		return partRefInfo{uri: p.FileData.FileURI, name: p.FileData.DisplayName}, true
	}
	if uri, ok := toolImageRef(p); ok {
		return partRefInfo{uri: uri, name: toolFileName(p.FunctionResponse), keepOriginal: true}, true
	}
	return partRefInfo{}, false
}

func (s *Store) expandContent(ctx context.Context, c *genai.Content, route MediaPolicy, up Uploader) (*genai.Content, error) {
	if c == nil {
		return nil, nil
	}
	changed := false
	parts := make([]*genai.Part, 0, len(c.Parts)+1)
	for _, p := range c.Parts {
		ref, ok := partRef(p)
		if !ok {
			parts = append(parts, p)
			continue
		}
		if ref.keepOriginal {
			parts = append(parts, p)
		}
		part, err := s.load(ctx, ref.uri, ref.name, route, up)
		if err != nil {
			return nil, err
		}
		parts = append(parts, decorateExpandedPart(part, p, c.Role, ref.name))
		changed = true
	}
	if !changed {
		return c, nil
	}
	cp := *c
	cp.Parts = parts
	return &cp, nil
}

func decorateExpandedPart(part, orig *genai.Part, role, name string) *genai.Part {
	if isRef(orig) && len(orig.ThoughtSignature) > 0 {
		// A signed file (Gemini signs the images it makes) keeps its
		// signature on what it becomes.
		signed := *part
		signed.ThoughtSignature = orig.ThoughtSignature
		part = &signed
	}
	if role == genai.RoleModel && part.InlineData != nil {
		// A file the model made: its name says which model, for an
		// adapter that moves it to the user's turn (spec_056 CA-72);
		// Gemini's adapter clears it.
		blob := *part.InlineData
		blob.DisplayName = name
		part = &genai.Part{InlineData: &blob}
	}
	return part
}

// defaultRoute is the route without a policy: images inline, PDFs and
// text as text, other media as a note.
func defaultRoute(mime string, size int64, pages int) Route {
	switch KindOf(mime) {
	case KindImage, "":
		return RouteInline
	case KindDocument, KindText:
		return RouteText
	}
	return RouteNote
}

func unavailablePart(name string) *genai.Part {
	return genai.NewPartFromText(fmt.Sprintf("[%s is no longer available]", cmp.Or(name, "image")))
}

func (s *Store) load(ctx context.Context, uri, name string, route MediaPolicy, up Uploader) (*genai.Part, error) {
	if route == nil {
		route = defaultRoute
	}
	if s == nil {
		return unavailablePart(name), nil
	}
	path, mime, size, err := s.Path(uri)
	if err != nil {
		return unavailablePart(name), nil
	}
	sha := strings.TrimPrefix(uri, URIScheme)
	r := route(mime, size, s.pdfPages(uri, sha, mime))
	if r == RouteUpload && up == nil {
		r = RouteNote
	}
	return s.loadByRoute(ctx, r, uri, path, mime, sha, name, up)
}

func (s *Store) pdfPages(uri, sha, mime string) int {
	if mime != pdftext.MIME {
		return 0
	}
	data, _, err := s.Get(uri)
	if err != nil {
		return 0
	}
	return s.pageCount(sha, data)
}

func (s *Store) loadByRoute(ctx context.Context, r Route, uri, path, mime, sha, name string, up Uploader) (*genai.Part, error) {
	switch r {
	case RouteText:
		return s.loadTextPart(ctx, uri, path, mime, name), nil
	case RouteNote:
		return note(name, mime), nil
	case RouteUpload:
		fd, err := up(ctx, path, mime, sha)
		if err != nil {
			return nil, fmt.Errorf("sending %s: %w", cmp.Or(name, "a file"), err)
		}
		return &genai.Part{FileData: fd}, nil
	default:
		data, err := os.ReadFile(path)
		if err != nil {
			return unavailablePart(name), nil
		}
		// No DisplayName: the Gemini Developer API rejects it.
		return &genai.Part{InlineData: &genai.Blob{Data: data, MIMEType: mime}}, nil
	}
}

func (s *Store) loadTextPart(ctx context.Context, uri, path, mime, name string) *genai.Part {
	switch KindOf(mime) {
	case KindDocument:
		return s.documentText(ctx, uri, name)
	case KindText:
		data, err := os.ReadFile(path)
		if err != nil {
			return unavailablePart(name)
		}
		return genai.NewPartFromText(fmt.Sprintf("<file name=%q>\n%s\n</file>", cmp.Or(name, "file.txt"), strings.ToValidUTF8(string(data), "\uFFFD")))
	default:
		return note(name, mime)
	}
}

// note says a model can't take a file.
func note(name, mime string) *genai.Part {
	kind := KindOf(mime)
	what := map[Kind]string{KindImage: "this image type", KindAudio: "audio", KindVideo: "video"}[kind]
	return genai.NewPartFromText(fmt.Sprintf("[%s: this model can't take %s]", cmp.Or(name, "a file"), cmp.Or(what, mime)))
}

// toolFileName names a tool result's file: the base of its path, else the
// tool.
func toolFileName(fr *genai.FunctionResponse) string {
	if p, _ := fr.Response["path"].(string); p != "" {
		return filepath.Base(p)
	}
	return fr.Name
}

// documentText is a PDF for a model that can't read one: its text, read
// under the turn's ctx (a cancelled turn stops waiting for it).
func (s *Store) documentText(ctx context.Context, uri, name string) *genai.Part {
	name = cmp.Or(name, "document.pdf")
	text, pages, err := s.Text(ctx, uri)
	if err != nil {
		return genai.NewPartFromText(fmt.Sprintf("[%s: its text couldn't be read: %v]", name, err))
	}
	if r := []rune(text); len(r) > MaxDocumentText {
		text = string(r[:MaxDocumentText]) + fmt.Sprintf("\n[the text is cut short at %d characters]", MaxDocumentText)
	}
	return genai.NewPartFromText(fmt.Sprintf("<document name=%q pages=\"%d\">\nThis model can't read PDFs, so this is the text taken from it; figures and layout are lost.\n%s\n</document>", name, pages, text))
}
