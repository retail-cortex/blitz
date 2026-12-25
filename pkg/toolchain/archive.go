// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

const (
	maxDownloadBytes int64 = 512 << 20 // 512 MiB
	maxExtractBytes  int64 = 1 << 30   // 1 GiB
)

var symlinkSeq atomic.Uint64

// Manifest tracks all Blitz-managed toolchain installations persisted in
// ~/.blitz/tools/manifest.json (Implements: ENV-02, ENV-04).
type Manifest struct {
	SchemaVersion int                     `json:"schema_version"`
	Tools         map[string]ManifestTool `json:"tools"`
}

// ManifestTool records the active version and all installed versions for a
// single tool in the Blitz sandbox (Implements: ENV-02, ENV-04).
type ManifestTool struct {
	ActiveVersion string                     `json:"active_version"`
	Versions      map[string]ManifestVersion `json:"versions"`
}

// ManifestVersion records metadata for one installed version of a tool
// (Implements: ENV-02, ENV-04).
type ManifestVersion struct {
	Path        string    `json:"path"`
	SHA256      string    `json:"sha256,omitempty"`
	InstalledAt time.Time `json:"installed_at"`
}

func manifestPath(toolsDir string) string {
	return filepath.Join(toolsDir, "manifest.json")
}

func readManifest(toolsDir string) Manifest {
	m := Manifest{
		SchemaVersion: 1,
		Tools:         make(map[string]ManifestTool),
	}
	ok, err := atomicfile.ReadJSONOrQuarantine(manifestPath(toolsDir), &m)
	if err != nil || !ok || m.Tools == nil {
		return Manifest{
			SchemaVersion: 1,
			Tools:         make(map[string]ManifestTool),
		}
	}
	return m
}

func writeManifest(toolsDir string, m Manifest) error {
	if m.SchemaVersion == 0 {
		m.SchemaVersion = 1
	}
	if m.Tools == nil {
		m.Tools = make(map[string]ManifestTool)
	}
	return atomicfile.WriteJSON(manifestPath(toolsDir), m, 0o644)
}

func safeJoin(destDir, entryPath string) (string, error) {
	if entryPath == "" {
		return "", errors.New("empty archive entry path")
	}
	if strings.HasPrefix(entryPath, "/") || strings.HasPrefix(entryPath, `\`) {
		return "", fmt.Errorf("archive entry %q uses an absolute path", entryPath)
	}
	normalized := strings.ReplaceAll(entryPath, `\`, "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", fmt.Errorf("archive entry %q contains path traversal", entryPath)
		}
	}
	cleanDest := filepath.Clean(destDir)
	return filepath.Join(cleanDest, filepath.Clean(filepath.FromSlash(normalized))), nil
}

func stripPathComponents(name string, count int) (string, bool) {
	cleaned := strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "./")
	cleaned = strings.TrimSuffix(cleaned, "/")
	if cleaned == "" || cleaned == "." {
		return "", false
	}
	if count <= 0 {
		return cleaned, true
	}
	parts := strings.Split(cleaned, "/")
	if len(parts) <= count {
		return "", false
	}
	return path.Join(parts[count:]...), true
}

func extractTarGz(archivePath, destDir string, stripComponents int) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("opening tar.gz archive: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("reading gzip stream: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	cleanDest := filepath.Clean(destDir)
	var totalBytes int64

	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading tar header: %w", err)
		}
		if err := extractTarEntry(tr, hdr, cleanDest, stripComponents, &totalBytes); err != nil {
			return err
		}
	}
}

func extractTarEntry(tr *tar.Reader, hdr *tar.Header, cleanDest string, stripComponents int, totalBytes *int64) error {
	// Validate raw entry path BEFORE stripping components so traversal paths
	// like "top/../../evil" cannot bypass zip-slip protection.
	if _, err := safeJoin(cleanDest, hdr.Name); err != nil {
		return err
	}
	rel, ok := stripPathComponents(hdr.Name, stripComponents)
	if !ok {
		return nil
	}
	target := filepath.Join(cleanDest, filepath.FromSlash(rel))

	switch hdr.Typeflag {
	case tar.TypeDir:
		return os.MkdirAll(target, 0o755)
	case tar.TypeReg:
		return writeExtractedFile(target, tr, os.FileMode(hdr.Mode)&0o777, totalBytes)
	case tar.TypeSymlink:
		return extractTarSymlink(target, hdr.Linkname, cleanDest)
	default:
		return nil
	}
}

func extractTarSymlink(target, linkname, cleanDest string) error {
	if filepath.IsAbs(linkname) {
		return fmt.Errorf("symlink %q points to absolute target %q", target, linkname)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(target), filepath.FromSlash(linkname)))
	if resolved != cleanDest && !strings.HasPrefix(resolved, cleanDest+string(filepath.Separator)) {
		return fmt.Errorf("symlink %q escapes target directory via %q", target, linkname)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	_ = os.Remove(target)
	return os.Symlink(linkname, target)
}

func extractZip(archivePath, destDir string, stripComponents int) error {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return fmt.Errorf("opening zip archive: %w", err)
	}
	defer zr.Close()

	cleanDest := filepath.Clean(destDir)
	var totalBytes int64

	for _, f := range zr.File {
		if _, err := safeJoin(cleanDest, f.Name); err != nil {
			return err
		}
		rel, ok := stripPathComponents(f.Name, stripComponents)
		if !ok {
			continue
		}
		target := filepath.Join(cleanDest, filepath.FromSlash(rel))
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := extractZipFile(f, target, &totalBytes); err != nil {
			return err
		}
	}
	return nil
}

func extractZipFile(f *zip.File, target string, totalBytes *int64) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("opening zip entry %q: %w", f.Name, err)
	}
	defer rc.Close()

	return writeExtractedFile(target, rc, f.Mode()&0o777, totalBytes)
}

func extractGzipFile(archivePath, destPath string, perm os.FileMode) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return fmt.Errorf("opening gzip file: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("reading gzip file: %w", err)
	}
	defer gzr.Close()

	var totalBytes int64
	return writeExtractedFile(destPath, gzr, perm, &totalBytes)
}

func writeExtractedFile(target string, r io.Reader, perm os.FileMode, totalBytes *int64) error {
	return writeExtractedFileWithLimit(target, r, perm, totalBytes, maxExtractBytes)
}

func writeExtractedFileWithLimit(target string, r io.Reader, perm os.FileMode, totalBytes *int64, limit int64) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	remaining := limit - *totalBytes
	if remaining < 0 {
		_ = out.Close()
		return errors.New("archive exceeds maximum extraction size")
	}
	n, copyErr := io.Copy(out, io.LimitReader(r, remaining+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	*totalBytes += n
	if *totalBytes > limit {
		return errors.New("archive exceeds maximum extraction size")
	}
	return nil
}

func parseSHA256Checksum(content, filename string) (string, error) {
	lines := strings.Split(strings.TrimSpace(content), "\n")
	base := filepath.Base(filename)
	var singleHash string

	for _, raw := range lines {
		hash, isSingle, matched := matchChecksumLine(raw, filename, base)
		if matched {
			return hash, nil
		}
		if isSingle {
			singleHash = hash
		}
	}
	if singleHash != "" && len(lines) == 1 {
		return singleHash, nil
	}
	return "", fmt.Errorf("checksum for %q not found", base)
}

func matchChecksumLine(raw, filename, base string) (hash string, isSingle, matched bool) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", false, false
	}
	fields := strings.Fields(line)
	if !isValidSHA256Hex(fields[0]) {
		return "", false, false
	}
	h := strings.ToLower(fields[0])
	if len(fields) == 1 {
		return h, true, false
	}
	entryName := strings.TrimPrefix(strings.TrimPrefix(fields[1], "*"), "./")
	if entryName == filename || entryName == base || filepath.Base(entryName) == base {
		return h, false, true
	}
	return "", false, false
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func atomicSymlink(target, linkPath string) error {
	dir := filepath.Dir(linkPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	seq := symlinkSeq.Add(1)
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s-link-%d-%d", filepath.Base(linkPath), os.Getpid(), seq))
	_ = os.Remove(tmpPath)
	if err := os.Symlink(target, tmpPath); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, linkPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
