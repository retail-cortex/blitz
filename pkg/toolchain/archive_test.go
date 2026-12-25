// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestSafeJoinAndStripPathComponents verifies archive path confinement and
// leading-component stripping edge cases (Implements: ENV-02).
func TestSafeJoinAndStripPathComponents(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	joinCases := []struct {
		name    string
		entry   string
		wantErr string
	}{
		{name: "valid nested file", entry: "bin/node"},
		{name: "empty entry", entry: "", wantErr: "empty archive entry"},
		{name: "leading slash", entry: "/etc/passwd", wantErr: "absolute path"},
		{name: "leading backslash", entry: `\windows\sys`, wantErr: "absolute path"},
		{name: "dot-dot traversal", entry: "a/../../evil", wantErr: "path traversal"},
	}
	for _, tc := range joinCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := safeJoin(root, tc.entry)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, filepath.Join(root, "bin", "node"), got)
		})
	}

	stripCases := []struct {
		name   string
		in     string
		count  int
		want   string
		wantOK bool
	}{
		{name: "empty", in: "", count: 0, wantOK: false},
		{name: "dot only", in: "./", count: 0, wantOK: false},
		{name: "no strip", in: "bin/node", count: 0, want: "bin/node", wantOK: true},
		{name: "strip top dir", in: "node-v22/bin/node", count: 1, want: "bin/node", wantOK: true},
		{name: "strip drops top dir itself", in: "node-v22/", count: 1, wantOK: false},
	}
	for _, tc := range stripCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := stripPathComponents(tc.in, tc.count)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestArchiveExtractionErrors verifies corrupt streams, absolute symlinks,
// extraction size caps, and unknown tar entry types (Implements: ENV-02).
func TestArchiveExtractionErrors(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Missing archive files.
	require.Error(t, extractTarGz(filepath.Join(dir, "missing.tar.gz"), dir, 0))
	require.Error(t, extractZip(filepath.Join(dir, "missing.zip"), dir, 0))
	require.Error(t, extractGzipFile(filepath.Join(dir, "missing.gz"), filepath.Join(dir, "out"), 0o755))

	// Corrupt gzip stream.
	badGz := filepath.Join(dir, "bad.gz")
	require.NoError(t, os.WriteFile(badGz, []byte("not-gzip"), 0o644))
	require.ErrorContains(t, extractTarGz(badGz, dir, 0), "reading gzip stream")
	require.ErrorContains(t, extractGzipFile(badGz, filepath.Join(dir, "out"), 0o755), "reading gzip file")

	// Corrupt tar inside valid gzip.
	badTar := filepath.Join(dir, "bad.tar.gz")
	require.NoError(t, os.WriteFile(badTar, buildGzipBytes(t, "not-a-valid-tar-header"), 0o644))
	require.ErrorContains(t, extractTarGz(badTar, dir, 0), "reading tar header")

	// Tar with absolute symlink target rejected.
	absSymTar := filepath.Join(dir, "abssym.tar.gz")
	require.NoError(t, os.WriteFile(absSymTar, buildTarGzBytes(t, []archiveEntry{
		{name: "bin/evil", linkname: "/etc/passwd"},
	}), 0o644))
	require.ErrorContains(t, extractTarGz(absSymTar, filepath.Join(dir, "out-abs"), 0), "absolute target")

	// Tar with unsupported entry type (e.g. TypeXGlobalHeader / TypeLink) safely skipped.
	var rawBuf bytes.Buffer
	gzw := gzip.NewWriter(&rawBuf)
	tw := tar.NewWriter(gzw)
	require.NoError(t, tw.WriteHeader(&tar.Header{
		Name:     "pax_global_header",
		Typeflag: tar.TypeLink,
		Linkname: "other",
	}))
	require.NoError(t, tw.Close())
	require.NoError(t, gzw.Close())
	skipTar := filepath.Join(dir, "skip.tar.gz")
	require.NoError(t, os.WriteFile(skipTar, rawBuf.Bytes(), 0o644))
	require.NoError(t, extractTarGz(skipTar, filepath.Join(dir, "out-skip"), 0))

	// Zip with directory and zero-mode file extracts cleanly.
	goodZip := filepath.Join(dir, "good.zip")
	require.NoError(t, os.WriteFile(goodZip, buildZipBytes(t, []archiveEntry{
		{name: "top/sub/", isDir: true},
		{name: "top/sub/data.txt", body: "hello"},
	}), 0o644))
	outZip := filepath.Join(dir, "out-zip")
	require.NoError(t, extractZip(goodZip, outZip, 1))
	assert.FileExists(t, filepath.Join(outZip, "sub", "data.txt"))

	// Size limit enforcement.
	var total int64
	err := writeExtractedFileWithLimit(filepath.Join(dir, "big.bin"), strings.NewReader("0123456789"), 0, &total, 5)
	require.ErrorContains(t, err, "maximum extraction size")
	total = 10
	err = writeExtractedFileWithLimit(filepath.Join(dir, "big2.bin"), strings.NewReader("x"), 0o644, &total, 5)
	require.ErrorContains(t, err, "maximum extraction size")
}

// TestParseSHA256ChecksumAndManifestDefaults verifies multi-line, star-prefixed,
// single-line, comment, and error cases for checksum parsing and manifest
// defaults (Implements: ENV-02).
func TestParseSHA256ChecksumAndManifestDefaults(t *testing.T) {
	t.Parallel()
	validA := strings.Repeat("a", 64)
	validB := strings.Repeat("b", 64)

	cases := []struct {
		name    string
		content string
		file    string
		want    string
		wantErr string
	}{
		{
			name:    "SHASUMS256 multi-line match",
			content: "# comment\n\n" + validA + "  other.tar.gz\n" + validB + "  *./node-v22.tar.gz\n",
			file:    "node-v22.tar.gz",
			want:    validB,
		},
		{
			name:    "single hash line",
			content: strings.ToUpper(validA) + "\n",
			file:    "pnpm",
			want:    validA,
		},
		{
			name:    "missing entry returns error",
			content: validA + "  different.tar.gz\n",
			file:    "node.tar.gz",
			wantErr: "not found",
		},
		{
			name:    "invalid hex ignored",
			content: "not-a-hash  node.tar.gz\n",
			file:    "node.tar.gz",
			wantErr: "not found",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseSHA256Checksum(tc.content, tc.file)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}

	// writeManifest fills zero SchemaVersion and nil Tools map cleanly.
	toolsDir := t.TempDir()
	require.NoError(t, writeManifest(toolsDir, Manifest{}))
	got := readManifest(toolsDir)
	assert.Equal(t, 1, got.SchemaVersion)
	assert.NotNil(t, got.Tools)

	// assetBaseName edge cases.
	assert.Equal(t, "artifact", assetBaseName("://bad-url"))
	assert.Equal(t, "artifact", assetBaseName("https://example.com"))
	assert.Equal(t, "artifact", assetBaseName("https://example.com/"))
	assert.Equal(t, "starpls-linux-amd64", assetBaseName("https://example.com/dl/starpls-linux-amd64"))
}

// TestDownloadAndFilesystemFailurePaths covers HTTP request/transport errors,
// checksum parse failures, atomic directory rollback, and filesystem error
// handling (Implements: ENV-02, ENV-03).
func TestDownloadAndFilesystemFailurePaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("file"), 0o644))

	// Filesystem conflict errors when a file blocks directory creation.
	var total int64
	require.Error(t, writeExtractedFileWithLimit(filepath.Join(blocker, "child"), strings.NewReader("x"), 0o644, &total, 1024))
	require.Error(t, writeExtractedFileWithLimit(filepath.Join(dir, "err.bin"), iotest.ErrReader(errors.New("read boom")), 0o644, &total, 1024))
	require.Error(t, writeExtractedFileWithLimit(dir, strings.NewReader("x"), 0o644, &total, 1024))
	require.Error(t, atomicSymlink("/tmp/target", filepath.Join(blocker, "link")))
	require.Error(t, extractTarSymlink(filepath.Join(blocker, "sub", "link"), "target", dir))
	require.Error(t, installRawBinary(filepath.Join(dir, "missing"), filepath.Join(dir, "bin", "x")))
	require.Error(t, installRawBinary(blocker, filepath.Join(blocker, "sub", "x")))

	// Zip extraction error when target dir is blocked by a file.
	goodZip := filepath.Join(dir, "good.zip")
	require.NoError(t, os.WriteFile(goodZip, buildZipBytes(t, []archiveEntry{
		{name: "sub/", isDir: true},
		{name: "sub/f.txt", body: "hi"},
	}), 0o644))
	require.Error(t, extractZip(goodZip, blocker, 0))

	// atomicPromoteDir rollback restores backup when stageDir rename fails.
	destDir := filepath.Join(dir, "dest")
	writeWorkspaceFile(t, destDir, "keep.txt", "original")
	require.Error(t, atomicPromoteDir(filepath.Join(dir, "missing-stage"), destDir))
	assert.FileExists(t, filepath.Join(destDir, "keep.txt"))
	require.Error(t, atomicPromoteDir(filepath.Join(dir, "s"), filepath.Join(blocker, "dest")))

	// linkInstalledTool, linkRLibs, removeToolLinks, pointsInside edge cases.
	mgr := &Manager{OS: "linux"}
	require.Error(t, mgr.linkInstalledTool(ToolSpec{ID: ToolStarpls, BinaryName: "starpls"}, dir, dir, dir))
	require.Error(t, linkRLibs(filepath.Join(dir, "missing"), filepath.Join(dir, "r-libs")))
	require.Error(t, linkRLibs(dir, blocker))
	writeWorkspaceFile(t, filepath.Join(dir, "r-ver"), "not-a-dir.txt", "skip")
	require.NoError(t, linkRLibs(filepath.Join(dir, "r-ver"), filepath.Join(dir, "r-libs-ok")))
	mgr.removeToolLinks(ToolSpec{ID: ToolRLanguageServer}, filepath.Join(dir, "no-r-libs"), dir)
	assert.False(t, pointsInside(blocker, dir))
	relLink := filepath.Join(dir, "sub", "rel-link")
	require.NoError(t, atomicSymlink("../target", relLink))
	assert.True(t, pointsInside(relLink, dir))

	// HTTP download & checksum request/transport/body failures.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	badChecksumSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("payload"))
		case "/empty-sums":
			_, _ = w.Write([]byte("not valid checksum\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(badChecksumSrv.Close)

	dlMgr := &Manager{HTTPClient: badChecksumSrv.Client(), OS: "linux"}
	_, err := dlMgr.downloadFile(context.Background(), "://bad-url", filepath.Join(dir, "out"), ToolStarpls, "1.0", func(InstallEvent) {})
	require.ErrorContains(t, err, "building download request")
	_, err = dlMgr.downloadFile(context.Background(), closedURL+"/x", filepath.Join(dir, "out"), ToolStarpls, "1.0", func(InstallEvent) {})
	require.ErrorContains(t, err, "downloading")
	_, err = dlMgr.downloadFile(context.Background(), badChecksumSrv.URL+"/ok", dir, ToolStarpls, "1.0", func(InstallEvent) {})
	require.Error(t, err)

	require.ErrorContains(t, dlMgr.verifyChecksum(context.Background(), "://bad-url", "a", "abc"), "building checksum request")
	require.ErrorContains(t, dlMgr.verifyChecksum(context.Background(), closedURL+"/s", "a", "abc"), "fetching checksum")
	require.ErrorContains(t, dlMgr.verifyChecksum(context.Background(), badChecksumSrv.URL+"/empty-sums", "a", "abc"), "not found")

	// Install failure when DownloadURLFunc fails or staging root/binDir is blocked.
	cfgBlocked := &config.Config{Toolchain: config.ToolchainConfig{ToolsDir: blocker, BinDir: dir}}
	_, err = dlMgr.Install(context.Background(), cfgBlocked, "pnpm", "", nil)
	require.ErrorContains(t, err, "creating staging root")

	cfgOK, _, _ := testSandboxConfig(t, boolPtr(true), nil)
	dlMgr.DownloadURLFunc = func(ToolSpec, string, string, string) (string, string, error) {
		return "", "", errors.New("url boom")
	}
	_, err = dlMgr.Install(context.Background(), cfgOK, "pnpm", "", nil)
	require.ErrorContains(t, err, "url boom")

	_, err = dlMgr.installIntoStage(context.Background(), cfgOK, ToolSpec{ID: "bogus"}, "1.0", dir, dir, dir, func(InstallEvent) {})
	require.ErrorContains(t, err, "unsupported install strategy")
}
