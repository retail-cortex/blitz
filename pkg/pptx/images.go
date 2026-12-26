// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package pptx

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxSlideImageBytes = 10 << 20 // 10 MiB per embedded slide image

// slideImageRel links a slide XML part to a packaged ppt/media/ image.
type slideImageRel struct {
	relID  string
	target string // relative to ppt/slides/, e.g. "../media/image1.png"
}

// normalizeImageExt maps file extensions or MIME subtypes to the canonical
// OpenXML extension and MIME type supported across PowerPoint platforms.
func normalizeImageExt(extOrPath string) (ext, mime string, ok bool) {
	e := strings.ToLower(strings.TrimPrefix(path.Ext(extOrPath), "."))
	if e == "" {
		e = strings.ToLower(strings.TrimPrefix(extOrPath, "."))
	}
	switch e {
	case "png":
		return "png", "image/png", true
	case "jpg", "jpeg":
		return "jpeg", "image/jpeg", true
	case "gif":
		return "gif", "image/gif", true
	default:
		return "", "", false
	}
}

func isExternalImageRef(ref string) bool {
	low := strings.ToLower(strings.TrimSpace(ref))
	return strings.HasPrefix(low, "http://") ||
		strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "data:") ||
		strings.HasPrefix(low, "file://") ||
		strings.HasPrefix(low, "//")
}

// LoadImages resolves ImagePath references on slides and split columns using
// readFn (such as Blitz's sandboxed workspace reader). External URLs,
// unsupported formats, oversized images, and unreadable paths are skipped
// safely without aborting deck rendering.
func LoadImages(deck *SlideDeck, readFn func(relPath string) ([]byte, error)) {
	if deck == nil || readFn == nil {
		return
	}
	loadOne := func(imgPath string, data *[]byte, ext *string) {
		if imgPath == "" || len(*data) > 0 || isExternalImageRef(imgPath) {
			return
		}
		canonExt, _, ok := normalizeImageExt(imgPath)
		if !ok {
			return
		}
		raw, err := readFn(imgPath)
		if err != nil || len(raw) == 0 || len(raw) > maxSlideImageBytes {
			return
		}
		*data = raw
		*ext = canonExt
	}
	for i := range deck.Slides {
		s := &deck.Slides[i]
		loadOne(s.ImagePath, &s.ImageData, &s.ImageExt)
		for j := range s.Columns {
			col := &s.Columns[j]
			loadOne(col.ImagePath, &col.ImageData, &col.ImageExt)
		}
	}
}

// LoadImagesFromDir loads local slide images safely confined inside baseDir
// via os.OpenRoot (rejecting path traversal and symlinks escaping baseDir).
func LoadImagesFromDir(deck *SlideDeck, baseDir string) {
	if deck == nil || baseDir == "" {
		return
	}
	root, err := os.OpenRoot(baseDir)
	if err != nil {
		return
	}
	defer root.Close()
	LoadImages(deck, func(relPath string) ([]byte, error) {
		clean := filepath.Clean(filepath.FromSlash(relPath))
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "..") {
			return nil, fmt.Errorf("image path escapes base dir: %s", relPath)
		}
		f, err := root.Open(clean)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, maxSlideImageBytes+1))
		if err != nil {
			return nil, err
		}
		if len(b) > maxSlideImageBytes {
			return nil, fmt.Errorf("image exceeds %d bytes: %s", maxSlideImageBytes, relPath)
		}
		return b, nil
	})
}

// fitImageRect centers raw image bytes inside (boxX, boxY, boxW, boxH) while
// preserving the image's natural aspect ratio.
func fitImageRect(boxX, boxY, boxW, boxH int64, raw []byte) (x, y, w, h int64) {
	imgW, imgH := int64(16), int64(9)
	if cfg, _, err := image.DecodeConfig(bytes.NewReader(raw)); err == nil && cfg.Width > 0 && cfg.Height > 0 {
		imgW, imgH = int64(cfg.Width), int64(cfg.Height)
	}
	if boxW*imgH <= boxH*imgW {
		w = boxW
		h = (boxW * imgH) / imgW
	} else {
		h = boxH
		w = (boxH * imgW) / imgH
	}
	x = boxX + (boxW-w)/2
	y = boxY + (boxH-h)/2
	return x, y, max(w, 1), max(h, 1)
}

func imageDataURI(data []byte, ext string) string {
	_, mime, ok := normalizeImageExt(ext)
	if !ok || len(data) == 0 {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}
