// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package images

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/pdftext"
)

// Store keeps prepared images and PDFs on disk, named by their SHA-256,
// readable only by the owner. Identical files are stored once; a PDF's
// text, once read, is kept beside it (<sha>.pdf.txt).
type Store struct {
	dir    string
	pages  sync.Map // a PDF's SHA-256 -> its page count
	failed sync.Map // a PDF's SHA-256 -> why its text couldn't be read
}

// pdfText reads a PDF's text; tests replace it.
var pdfText = pdftext.Text

var shaRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// extByMIME names stored files by type: every attachable type's usual
// extension, ".txt" for text.
var extByMIME = func() map[string]string {
	out := map[string]string{}
	for _, m := range Media {
		out[m.MIME] = m.Exts[0]
	}
	out["text/plain"] = ".txt"
	return out
}()

// OpenStore creates dir (mode 700) if needed.
func OpenStore(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("image store directory not set")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

// Dir returns the store's directory.
func (s *Store) Dir() string { return s.dir }

// Put saves img unless an identical image is already stored, in which case
// its age is reset so pruning keeps it.
func (s *Store) Put(img *Image) error {
	ext, ok := extByMIME[img.MIME]
	if !ok || !shaRE.MatchString(img.SHA256) {
		return fmt.Errorf("cannot store %s image", img.MIME)
	}
	final := filepath.Join(s.dir, img.SHA256+ext)
	if _, err := os.Stat(final); err == nil {
		now := time.Now()
		os.Chtimes(filepath.Join(s.dir, img.SHA256+".pdf.txt"), now, now) // a PDF's text, if read
		return os.Chtimes(final, now, now)
	}
	return s.writeFile(final, img.Data)
}

// Get loads a stored image by the URI from Image.URI.
func (s *Store) Get(uri string) ([]byte, string, error) {
	sha, ok := strings.CutPrefix(uri, URIScheme)
	if !ok || !shaRE.MatchString(sha) {
		return nil, "", fmt.Errorf("invalid image reference %q", uri)
	}
	for mime, ext := range extByMIME {
		data, err := os.ReadFile(filepath.Join(s.dir, sha+ext))
		if err == nil {
			return data, mime, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, "", err
		}
	}
	return nil, "", fmt.Errorf("image %s: %w", sha[:12], os.ErrNotExist)
}

// PutFile stores an audio or video file as it is, streamed (it may be as
// large as MaxMediaBytes), and returns it without its data (Size set):
// its type comes from its first bytes and its name (Detect), its length
// from its header when that's cheap.
func (s *Store) PutFile(name string, f io.ReaderAt, size int64) (*Image, error) {
	if size > MaxMediaBytes {
		return nil, tooLarge(name, int(min(size, 1<<40)), MaxMediaBytes)
	}
	head := make([]byte, min(size, 1<<20))
	if _, err := f.ReadAt(head, 0); err != nil && err != io.EOF {
		return nil, err
	}
	mime := Detect(name, head[:min(len(head), 4096)])
	kind := KindOf(mime)
	if kind != KindAudio && kind != KindVideo {
		return nil, fmt.Errorf("%s: not audio or video", name)
	}
	seconds := fileDuration(mime, head, f, size)
	sha, err := s.streamToStore(f, size, extByMIME[mime])
	if err != nil {
		return nil, err
	}
	return &Image{
		Name: filepath.Base(name), MIME: mime, Kind: kind, SHA256: sha,
		Size: int(size), OriginalBytes: int(size), Seconds: seconds,
	}, nil
}

func fileDuration(mime string, head []byte, f io.ReaderAt, size int64) float64 {
	if seconds := Duration(mime, head); seconds > 0 || size <= int64(len(head)) {
		return seconds
	}
	// the movie header is often at the end
	tail := make([]byte, min(size, 1<<20))
	if _, err := f.ReadAt(tail, size-int64(len(tail))); err == nil || err == io.EOF {
		return Duration(mime, tail)
	}
	return 0
}

func (s *Store) streamToStore(f io.ReaderAt, size int64, ext string) (string, error) {
	tmp, err := os.CreateTemp(s.dir, ".img-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), io.NewSectionReader(f, 0, size)); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	sha := hex.EncodeToString(h.Sum(nil))
	final := filepath.Join(s.dir, sha+ext)
	if _, err := os.Stat(final); err == nil {
		now := time.Now()
		return sha, os.Chtimes(final, now, now)
	}
	return sha, os.Rename(tmp.Name(), final)
}

// PutMade stores a file a model made (an image, audio, a file a provider
// tool wrote: spec_056_conversation_adapters CA-70) as it is, named name,
// and returns it without its data (Size set). Its type must be one Blitz
// keeps (Media).
func (s *Store) PutMade(name, mime string, data []byte) (*Image, error) {
	ext, ok := extByMIME[mime]
	if !ok {
		return nil, fmt.Errorf("%s: Blitz doesn't keep %s files", cmp.Or(name, "a file"), mime)
	}
	if int64(len(data)) > MaxMediaBytes {
		return nil, tooLarge(name, len(data), MaxMediaBytes)
	}
	sum := sha256.Sum256(data)
	img := &Image{Name: name, MIME: mime, Kind: KindOf(mime), SHA256: hex.EncodeToString(sum[:]), Size: len(data), OriginalBytes: len(data)}
	final := filepath.Join(s.dir, img.SHA256+ext)
	if _, err := os.Stat(final); err == nil {
		now := time.Now()
		return img, os.Chtimes(final, now, now)
	}
	return img, s.writeFile(final, data)
}

// Path is a stored file's path, media type and size, by its URI: for
// sending a large one without reading it all.
func (s *Store) Path(uri string) (string, string, int64, error) {
	sha, ok := strings.CutPrefix(uri, URIScheme)
	if s == nil || !ok || !shaRE.MatchString(sha) {
		return "", "", 0, fmt.Errorf("invalid image reference %q", uri)
	}
	for mime, ext := range extByMIME {
		p := filepath.Join(s.dir, sha+ext)
		if info, err := os.Stat(p); err == nil {
			return p, mime, info.Size(), nil
		}
	}
	return "", "", 0, fmt.Errorf("file %s: %w", sha[:12], os.ErrNotExist)
}

// MaxDocumentText caps the text a model that can't read PDFs gets for one
// (about 75,000 tokens).
const MaxDocumentText = 300_000

// textHeader starts a cached text file: the page count, then the text.
const textHeader = "blitz-pdftext pages="

// Text is a stored PDF's text (see pdftext.Text) and page count, read once
// and then kept beside the PDF. A PDF whose text couldn't be read (it timed
// out, or is unreadable) isn't tried again by this process.
func (s *Store) Text(ctx context.Context, uri string) (string, int, error) {
	sha, ok := strings.CutPrefix(uri, URIScheme)
	if !ok || !shaRE.MatchString(sha) {
		return "", 0, fmt.Errorf("invalid image reference %q", uri)
	}
	cache := filepath.Join(s.dir, sha+".pdf.txt")
	if b, err := os.ReadFile(cache); err == nil {
		if head, text, ok := strings.Cut(string(b), "\n"); ok {
			if n, err := strconv.Atoi(strings.TrimPrefix(head, textHeader)); err == nil && strings.HasPrefix(head, textHeader) {
				return text, n, nil
			}
		}
	}
	if err, ok := s.failed.Load(sha); ok {
		return "", 0, err.(error)
	}
	data, mime, err := s.Get(uri)
	if err != nil {
		return "", 0, err
	}
	if mime != pdftext.MIME {
		return "", 0, fmt.Errorf("%s is not a PDF", sha[:12])
	}
	text, pages, err := pdfText(ctx, data, 0)
	if err != nil {
		if ctx.Err() == nil { // not the caller giving up: it would fail again
			s.failed.Store(sha, err)
		}
		return "", 0, err
	}
	s.writeFile(cache, []byte(fmt.Sprintf("%s%d\n%s", textHeader, pages, text))) // best effort: read again next time
	return text, pages, nil
}

// MIME is a stored file's media type, by its URI; "" when it isn't stored
// (or s is nil).
func (s *Store) MIME(uri string) string {
	sha, ok := strings.CutPrefix(uri, URIScheme)
	if s == nil || !ok || !shaRE.MatchString(sha) {
		return ""
	}
	for mime, ext := range extByMIME {
		if _, err := os.Stat(filepath.Join(s.dir, sha+ext)); err == nil {
			return mime
		}
	}
	return ""
}

// Pages is a stored PDF's page count, by its URI; 0 when it isn't one (or
// s is nil).
func (s *Store) Pages(uri string) int {
	if s == nil {
		return 0
	}
	data, mime, err := s.Get(uri)
	if err != nil || mime != pdftext.MIME {
		return 0
	}
	return s.pageCount(strings.TrimPrefix(uri, URIScheme), data)
}

// pageCount is a stored PDF's page count, counted once per process.
func (s *Store) pageCount(sha string, data []byte) int {
	if n, ok := s.pages.Load(sha); ok {
		return n.(int)
	}
	n, _ := pdftext.Pages(data)
	s.pages.Store(sha, n)
	return n
}

// writeFile writes data to final atomically, owner-only.
func (s *Store) writeFile(final string, data []byte) error {
	tmp, err := os.CreateTemp(s.dir, ".img-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), final)
}

// staleTemp is how old a temporary file (.img-*) must be before Prune
// takes it as left by a crash rather than a write in progress.
var staleTemp = time.Hour

// Prune deletes images not used for maxAge and reports how many went. It
// also deletes temporary files a crash left behind (older than an hour;
// not counted), whatever maxAge is.
func (s *Store) Prune(maxAge time.Duration) (int, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if maxAge <= 0 {
			return 0, nil
		}
		return 0, err
	}
	now := time.Now()
	n := 0
	for _, e := range entries {
		if s.pruneEntry(e, now, maxAge) {
			n++
		}
	}
	return n, nil
}

// pruneEntry removes a stale temporary file (returning false) or an expired
// stored entry (returning true if removed).
func (s *Store) pruneEntry(e os.DirEntry, now time.Time, maxAge time.Duration) bool {
	if e.IsDir() {
		return false
	}
	name := e.Name()
	if strings.HasPrefix(name, ".img-") {
		if info, err := e.Info(); err == nil && info.ModTime().Before(now.Add(-staleTemp)) {
			_ = os.Remove(filepath.Join(s.dir, name))
		}
		return false
	}
	base, _, _ := strings.Cut(name, ".") // <sha>.png, <sha>.txt, <sha>.gemini.json
	if maxAge <= 0 || !shaRE.MatchString(base) {
		return false
	}
	info, err := e.Info()
	if err != nil || !info.ModTime().Before(now.Add(-maxAge)) {
		return false
	}
	return os.Remove(filepath.Join(s.dir, name)) == nil
}
