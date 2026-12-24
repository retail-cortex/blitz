// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package images

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/pdftext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genai"
)

type failingReaderAt struct {
	data       []byte
	failAfter  int
	readCalls  int
	errToThrow error
}

func (r *failingReaderAt) ReadAt(p []byte, off int64) (int, error) {
	r.readCalls++
	if r.readCalls > r.failAfter {
		return 0, r.errToThrow
	}
	if off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := copy(p, r.data[off:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func TestSummaryClockAndMvhdV1(t *testing.T) {
	cases := []struct {
		name string
		img  *Image
		want string
	}{
		{name: "audio without duration", img: &Image{Name: "clip.mp3", Kind: KindAudio, Size: 2048}, want: "clip.mp3 2 KB"},
		{name: "video over an hour", img: &Image{Name: "talk.mp4", Kind: KindVideo, Seconds: 3661, Size: 1 << 20}, want: "talk.mp4 1:01:01, 1.0 MB"},
		{name: "audio under an hour", img: &Image{Name: "memo.wav", Kind: KindAudio, Seconds: 65, Size: 512}, want: "memo.wav 1:05, 512 B"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.img.Summary())
		})
	}

	// Version 1 mvhd box uses 64-bit duration fields.
	v1 := make([]byte, 8+32)
	binary.BigEndian.PutUint32(v1, uint32(len(v1)))
	copy(v1[4:], "mvhd")
	v1[8] = 1
	binary.BigEndian.PutUint32(v1[8+20:], 1000)
	binary.BigEndian.PutUint64(v1[8+24:], 5000)
	assert.InDelta(t, 5.0, Duration("video/mp4", v1), 0.001)
}

func TestStorePutFileEdgeCases(t *testing.T) {
	boom := errors.New("disk I/O failed")
	wavData := wav(2)

	cases := []struct {
		name  string
		setup func(t *testing.T) (*Store, string, io.ReaderAt, int64)
		check func(t *testing.T, img *Image, err error)
	}{
		{
			name: "head read error",
			setup: func(t *testing.T) (*Store, string, io.ReaderAt, int64) {
				s, err := OpenStore(t.TempDir())
				require.NoError(t, err)
				return s, "a.wav", &failingReaderAt{data: wavData, failAfter: 0, errToThrow: boom}, int64(len(wavData))
			},
			check: func(t *testing.T, _ *Image, err error) {
				assert.ErrorIs(t, err, boom)
			},
		},
		{
			name: "small wav reads duration from head",
			setup: func(t *testing.T) (*Store, string, io.ReaderAt, int64) {
				s, err := OpenStore(t.TempDir())
				require.NoError(t, err)
				return s, "tone.wav", bytes.NewReader(wavData), int64(len(wavData))
			},
			check: func(t *testing.T, img *Image, err error) {
				require.NoError(t, err)
				assert.InDelta(t, 2.0, img.Seconds, 0.001)
			},
		},
		{
			name: "stream copy read error",
			setup: func(t *testing.T) (*Store, string, io.ReaderAt, int64) {
				s, err := OpenStore(t.TempDir())
				require.NoError(t, err)
				return s, "tone.wav", &failingReaderAt{data: wavData, failAfter: 1, errToThrow: boom}, int64(len(wavData))
			},
			check: func(t *testing.T, _ *Image, err error) {
				assert.ErrorIs(t, err, boom)
			},
		},
		{
			name: "missing store dir fails CreateTemp",
			setup: func(t *testing.T) (*Store, string, io.ReaderAt, int64) {
				dir := t.TempDir()
				s, err := OpenStore(dir)
				require.NoError(t, err)
				require.NoError(t, os.RemoveAll(dir))
				return s, "tone.wav", bytes.NewReader(wavData), int64(len(wavData))
			},
			check: func(t *testing.T, _ *Image, err error) {
				assert.Error(t, err)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, name, r, size := tc.setup(t)
			img, err := s.PutFile(name, r, size)
			tc.check(t, img, err)
		})
	}

	// Tail read failure returns 0 duration cleanly.
	failTail := &failingReaderAt{failAfter: 0, errToThrow: boom}
	assert.Zero(t, fileDuration("video/mp4", iso("isom"), failTail, 2<<20))
}

func TestStorePathPagesAndPruneBranches(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	require.NoError(t, err)

	// Invalid / nil Path lookups.
	var nilStore *Store
	for _, tc := range []struct {
		name  string
		store *Store
		uri   string
	}{
		{name: "nil store", store: nilStore, uri: URIScheme + strings.Repeat("a", 64)},
		{name: "missing scheme", store: s, uri: strings.Repeat("a", 64)},
		{name: "bad hash", store: s, uri: URIScheme + "short"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, pathErr := tc.store.Path(tc.uri)
			assert.ErrorContains(t, pathErr, "invalid image reference")
		})
	}

	// Pages on a stored PDF returns its page count.
	doc, err := Prepare("two.pdf", pdfBytes(t, "One", "Two"), Options{})
	require.NoError(t, err)
	require.NoError(t, s.Put(doc))
	assert.Equal(t, 2, s.Pages(doc.URI()))

	// Prune ignores subdirectories inside the store dir.
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "subdir"), 0o700))
	n, err := s.Prune(time.Hour)
	require.NoError(t, err)
	assert.Zero(t, n)

	// Prune(0) on a missing directory returns 0, nil.
	require.NoError(t, os.RemoveAll(dir))
	n, err = s.Prune(0)
	require.NoError(t, err)
	assert.Zero(t, n)
}

func TestExpandDecorateAndFallbackBranches(t *testing.T) {
	s, err := OpenStore(t.TempDir())
	require.NoError(t, err)
	pic, err := Prepare("shot.png", pngBytes(t, 8, 8), Options{})
	require.NoError(t, err)
	require.NoError(t, s.Put(pic))

	// Signed model-generated image keeps ThoughtSignature and sets DisplayName.
	signedRef := Part(pic)
	signedRef.ThoughtSignature = []byte("sig-bytes")
	modelTurn := &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{signedRef}}
	out, err := Expand(context.Background(), []*genai.Content{modelTurn}, s, nil, nil)
	require.NoError(t, err)
	require.NotNil(t, out[0].Parts[0].InlineData)
	assert.Equal(t, "shot.png", out[0].Parts[0].InlineData.DisplayName)

	// Signed user image preserves ThoughtSignature directly.
	userSigned := &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{signedRef}}
	out, err = Expand(context.Background(), []*genai.Content{userSigned}, s, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, []byte("sig-bytes"), out[0].Parts[0].ThoughtSignature)

	// Tool response without "path" falls back to the function name.
	toolNoPath := &genai.Content{Role: genai.RoleUser, Parts: []*genai.Part{{
		FunctionResponse: &genai.FunctionResponse{
			Name:     "capture_screen",
			Response: map[string]any{ToolResultKey: URIScheme + strings.Repeat("9", 64)},
		},
	}}}
	out, err = Expand(context.Background(), []*genai.Content{toolNoPath}, s, nil, nil)
	require.NoError(t, err)
	assert.Contains(t, out[0].Parts[1].Text, "[capture_screen is no longer available]")

	// Direct fallback paths when files disappear or an unsupported MIME hits RouteText.
	missingPath := filepath.Join(t.TempDir(), "missing")
	assert.Zero(t, s.pdfPages(URIScheme+strings.Repeat("0", 64), strings.Repeat("0", 64), pdftext.MIME))

	inlinePart, err := s.loadByRoute(context.Background(), RouteInline, pic.URI(), missingPath, "image/png", pic.SHA256, "gone.png", nil)
	require.NoError(t, err)
	assert.Equal(t, "[gone.png is no longer available]", inlinePart.Text)

	textPart := s.loadTextPart(context.Background(), pic.URI(), missingPath, "text/plain", "gone.txt")
	assert.Equal(t, "[gone.txt is no longer available]", textPart.Text)

	notePart := s.loadTextPart(context.Background(), pic.URI(), missingPath, "image/png", "pic.png")
	assert.Equal(t, "[pic.png: this model can't take this image type]", notePart.Text)
}
