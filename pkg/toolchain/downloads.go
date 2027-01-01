// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
)

func (m *Manager) installDirectArtifact(
	ctx context.Context,
	spec ToolSpec,
	ver, stageDir string,
	emit func(InstallEvent),
) (string, error) {
	archiveURL, checksumURL, err := m.resolveDownloadURLs(spec, ver)
	if err != nil {
		return "", err
	}

	assetName := assetBaseName(archiveURL)
	downloadPath := filepath.Join(stageDir, ".download-"+assetName)

	emit(InstallEvent{
		ToolID:  spec.ID,
		Version: ver,
		Phase:   PhaseDownloading,
		Message: fmt.Sprintf("Downloading %s %s", spec.DisplayName, ver),
	})

	actualSHA, err := m.downloadFile(ctx, archiveURL, downloadPath, spec.ID, ver, emit)
	if err != nil {
		return "", err
	}
	defer os.Remove(downloadPath)

	if checksumURL != "" {
		emit(InstallEvent{
			ToolID:  spec.ID,
			Version: ver,
			Phase:   PhaseVerifying,
			Message: fmt.Sprintf("Verifying SHA-256 checksum for %s", assetName),
		})
		if err := m.verifyChecksum(ctx, checksumURL, assetName, actualSHA); err != nil {
			return "", err
		}
	}

	emit(InstallEvent{
		ToolID:  spec.ID,
		Version: ver,
		Phase:   PhaseInstalling,
		Message: fmt.Sprintf("Installing %s %s into sandbox", spec.DisplayName, ver),
	})

	if err := m.unpackArtifact(spec, assetName, downloadPath, stageDir); err != nil {
		return "", err
	}
	binPath := filepath.Join(stageDir, "bin", m.binaryName(spec.BinaryName))
	if !isExecutableFile(binPath, m.goos()) {
		return "", fmt.Errorf("expected binary %q was not produced by %s %s archive", spec.BinaryName, spec.ID, ver)
	}
	return actualSHA, nil
}

func (m *Manager) unpackArtifact(spec ToolSpec, assetName, downloadPath, stageDir string) error {
	lower := strings.ToLower(assetName)
	binTarget := filepath.Join(stageDir, "bin", m.binaryName(spec.BinaryName))
	strip := 0
	if spec.ID == ToolNode {
		strip = 1
	}

	var err error
	switch {
	case strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz"):
		err = extractTarGz(downloadPath, stageDir, strip)
	case strings.HasSuffix(lower, ".zip"):
		err = extractZip(downloadPath, stageDir, strip)
	case strings.HasSuffix(lower, ".gz"):
		err = extractGzipFile(downloadPath, binTarget, 0o755)
	default:
		err = installRawBinary(downloadPath, binTarget)
	}
	if err != nil {
		return fmt.Errorf("unpacking %s: %w", assetName, err)
	}
	return m.normalizeExtractedBinary(spec, stageDir, binTarget)
}

func installRawBinary(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return os.Chmod(dst, 0o755)
}

func (m *Manager) normalizeExtractedBinary(spec ToolSpec, stageDir, binTarget string) error {
	if isExecutableFile(binTarget, m.goos()) {
		return nil
	}
	rootCandidate := filepath.Join(stageDir, m.binaryName(spec.BinaryName))
	if !isExecutableFile(rootCandidate, m.goos()) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(binTarget), 0o755); err != nil {
		return err
	}
	if err := os.Rename(rootCandidate, binTarget); err != nil {
		return err
	}
	if spec.ID == ToolNode && m.goos() == "windows" {
		return normalizeWindowsNodeLayout(stageDir, filepath.Dir(binTarget))
	}
	return nil
}

func normalizeWindowsNodeLayout(stageDir, binDir string) error {
	for _, companion := range []string{"npm.cmd", "npx.cmd", "npm.ps1", "npx.ps1", "npm", "npx"} {
		src := filepath.Join(stageDir, companion)
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			continue
		}
		if err := os.Rename(src, filepath.Join(binDir, companion)); err != nil {
			return err
		}
	}
	srcModules := filepath.Join(stageDir, "node_modules")
	dstModules := filepath.Join(binDir, "node_modules")
	if info, err := os.Stat(srcModules); err == nil && info.IsDir() {
		if _, dstErr := os.Stat(dstModules); os.IsNotExist(dstErr) {
			if err := os.Rename(srcModules, dstModules); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Manager) downloadFile(
	ctx context.Context,
	rawURL, destPath string,
	id ToolID,
	ver string,
	emit func(InstallEvent),
) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", fmt.Errorf("building download request: %w", err)
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", rawURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: unexpected HTTP status %d", rawURL, resp.StatusCode)
	}

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, hasher), io.LimitReader(resp.Body, maxDownloadBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return "", fmt.Errorf("reading %s: %w", rawURL, copyErr)
	}
	if closeErr != nil {
		return "", closeErr
	}
	if n > maxDownloadBytes {
		return "", fmt.Errorf("download %s exceeds maximum allowed size (%d bytes)", rawURL, maxDownloadBytes)
	}

	emit(InstallEvent{
		ToolID:          id,
		Version:         ver,
		Phase:           PhaseDownloading,
		Message:         fmt.Sprintf("Downloaded %d bytes", n),
		BytesDownloaded: n,
		TotalBytes:      resp.ContentLength,
	})
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func (m *Manager) verifyChecksum(ctx context.Context, checksumURL, assetName, actualSHA string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return fmt.Errorf("building checksum request: %w", err)
	}
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("fetching checksum %s: %w", checksumURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching checksum %s: unexpected HTTP status %d", checksumURL, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("reading checksum %s: %w", checksumURL, err)
	}
	expected, err := parseSHA256Checksum(string(body), assetName)
	if err != nil {
		return err
	}
	if !strings.EqualFold(actualSHA, expected) {
		return fmt.Errorf("checksum mismatch for %s: got %s, want %s", assetName, actualSHA, expected)
	}
	return nil
}

func (m *Manager) resolveDownloadURLs(spec ToolSpec, ver string) (string, string, error) {
	if m.DownloadURLFunc != nil {
		return m.DownloadURLFunc(spec, ver, m.goos(), m.goarch())
	}
	return defaultDownloadURL(spec, ver, m.goos(), m.goarch())
}

func defaultDownloadURL(spec ToolSpec, ver, goos, goarch string) (string, string, error) {
	key := goos + "/" + goarch
	switch spec.ID {
	case ToolNode:
		return nodeDownloadURL(ver, key)
	case ToolPnpm:
		return githubReleaseURL("pnpm/pnpm", ver, "v", key, pnpmAssets)
	case ToolRustAnalyzer:
		return githubReleaseURL("rust-lang/rust-analyzer", ver, "", key, rustAnalyzerAssets)
	case ToolStarpls:
		return githubReleaseURL("withered-magic/starpls", ver, "v", key, starplsAssets)
	default:
		return "", "", fmt.Errorf("tool %q has no direct download URL", spec.ID)
	}
}

var nodePlatforms = map[string]struct {
	suffix string
	ext    string
}{
	"darwin/arm64":  {suffix: "darwin-arm64", ext: "tar.gz"},
	"darwin/amd64":  {suffix: "darwin-x64", ext: "tar.gz"},
	"linux/amd64":   {suffix: "linux-x64", ext: "tar.gz"},
	"linux/arm64":   {suffix: "linux-arm64", ext: "tar.gz"},
	"windows/amd64": {suffix: "win-x64", ext: "zip"},
	"windows/arm64": {suffix: "win-arm64", ext: "zip"},
}

var pnpmAssets = map[string]string{
	"darwin/arm64":  "pnpm-macos-arm64",
	"darwin/amd64":  "pnpm-macos-x64",
	"linux/amd64":   "pnpm-linuxstatic-x64",
	"linux/arm64":   "pnpm-linuxstatic-arm64",
	"windows/amd64": "pnpm-win-x64.exe",
	"windows/arm64": "pnpm-win-arm64.exe",
}

var rustAnalyzerAssets = map[string]string{
	"darwin/arm64":  "rust-analyzer-aarch64-apple-darwin.gz",
	"darwin/amd64":  "rust-analyzer-x86_64-apple-darwin.gz",
	"linux/amd64":   "rust-analyzer-x86_64-unknown-linux-gnu.gz",
	"linux/arm64":   "rust-analyzer-aarch64-unknown-linux-gnu.gz",
	"windows/amd64": "rust-analyzer-x86_64-pc-windows-msvc.zip",
	"windows/arm64": "rust-analyzer-aarch64-pc-windows-msvc.zip",
}

var starplsAssets = map[string]string{
	"darwin/arm64":  "starpls-darwin-arm64",
	"darwin/amd64":  "starpls-darwin-amd64",
	"linux/amd64":   "starpls-linux-amd64",
	"linux/arm64":   "starpls-linux-arm64",
	"windows/amd64": "starpls-windows-amd64.exe",
}

func nodeDownloadURL(ver, platformKey string) (string, string, error) {
	p, ok := nodePlatforms[platformKey]
	if !ok {
		return "", "", fmt.Errorf("unsupported node platform %s", platformKey)
	}
	base := fmt.Sprintf("https://nodejs.org/dist/v%s", ver)
	return fmt.Sprintf("%s/node-v%s-%s.%s", base, ver, p.suffix, p.ext), base + "/SHASUMS256.txt", nil
}

func githubReleaseURL(repo, ver, tagPrefix, platformKey string, assets map[string]string) (string, string, error) {
	asset, ok := assets[platformKey]
	if !ok {
		return "", "", fmt.Errorf("unsupported %s platform %s", repo, platformKey)
	}
	if ver == "latest" {
		return fmt.Sprintf("https://github.com/%s/releases/latest/download/%s", repo, asset), "", nil
	}
	return fmt.Sprintf("https://github.com/%s/releases/download/%s%s/%s", repo, tagPrefix, ver, asset), "", nil
}

func assetBaseName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Path == "" {
		return "artifact"
	}
	base := path.Base(u.Path)
	if base == "" || base == "." || base == "/" {
		return "artifact"
	}
	return base
}
