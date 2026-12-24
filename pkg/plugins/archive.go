// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
)

// Staged is a plugin fetched for installing, not yet installed: look at
// it (Plugin.Summary), then Install or Discard it.
type Staged struct {
	*Plugin
	Source string
	tmp    string // removed by Discard
}

// Discard removes what Fetch downloaded.
func (st *Staged) Discard() {
	if st != nil && st.tmp != "" {
		os.RemoveAll(st.tmp)
	}
}

var gitSource = regexp.MustCompile(`^(git@|git://|ssh://)|\.git$|^https://(github\.com|gitlab\.com|codeberg\.org)/[^/]+/[^/]+/?$`)

func isHTTPURL(s string) bool {
	return strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")
}

// checkURL refuses a source fetched in the clear from another machine:
// plain http (allowed only to this machine, as for skill registries) and
// git://. A marketplace's index carries the hash its plugins are checked
// against, so over plain http both could be swapped on the way.
func checkURL(raw string) error {
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "git://"):
		return fmt.Errorf("%s: git:// isn't encrypted; use https or ssh", raw)
	case strings.HasPrefix(lower, "http://"):
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		if !loopback(u.Hostname()) {
			return fmt.Errorf("%s: plugins and marketplaces need https (http only for localhost)", raw)
		}
	}
	return nil
}

func loopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// Fetch gets the plugin at src: a directory, a .zip file, an https URL of
// a .zip, or a git repository (cloned, the default branch unless
// src#ref). Plain http is refused except to this machine (checkURL).
func Fetch(ctx context.Context, src string) (*Staged, error) {
	if err := checkURL(src); err != nil {
		return nil, err
	}
	st, dir, err := fetchSource(ctx, src)
	if err != nil {
		return nil, err
	}
	p, err := Read(dir)
	if err != nil {
		st.Discard()
		return nil, err
	}
	st.Plugin = p
	return st, nil
}

func fetchSource(ctx context.Context, src string) (*Staged, string, error) {
	st := &Staged{Source: src}
	var dir string
	var err error
	switch {
	case gitSource.MatchString(strings.SplitN(src, "#", 2)[0]):
		st.tmp, dir, err = fetchGit(ctx, src)
	case isHTTPURL(src):
		st.tmp, dir, err = fetchHTTPZip(ctx, src)
	case strings.HasSuffix(strings.ToLower(src), ".zip"):
		st.tmp, dir, err = fetchLocalZip(src)
	default:
		dir, err = filepath.Abs(config.ExpandHome(src))
		st.Source = dir
	}
	if err != nil {
		return nil, "", err
	}
	return st, dir, nil
}

func fetchGit(ctx context.Context, src string) (tmp, dir string, err error) {
	tmp, err = os.MkdirTemp("", "blitz-plugin-")
	if err != nil {
		return "", "", err
	}
	repo, ref, _ := strings.Cut(src, "#")
	args := []string{"clone", "--quiet", "--depth", "1"}
	if ref != "" {
		args = append(args, "--branch", ref)
	}
	dir = filepath.Join(tmp, "p")
	cmd := exec.CommandContext(ctx, "git", append(args, "--", repo, dir)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		os.RemoveAll(tmp)
		return "", "", fmt.Errorf("git clone %s: %v: %s", repo, err, strings.TrimSpace(string(out)))
	}
	return tmp, dir, nil
}

func fetchHTTPZip(ctx context.Context, src string) (tmp, dir string, err error) {
	tmp, err = os.MkdirTemp("", "blitz-plugin-")
	if err != nil {
		return "", "", err
	}
	zipPath := filepath.Join(tmp, "p.zip")
	if err := download(ctx, src, zipPath); err != nil {
		os.RemoveAll(tmp)
		return "", "", err
	}
	dir, err = unzip(zipPath, filepath.Join(tmp, "p"))
	if err != nil {
		os.RemoveAll(tmp)
		return "", "", err
	}
	return tmp, dir, nil
}

func fetchLocalZip(src string) (tmp, dir string, err error) {
	tmp, err = os.MkdirTemp("", "blitz-plugin-")
	if err != nil {
		return "", "", err
	}
	dir, err = unzip(src, filepath.Join(tmp, "p"))
	if err != nil {
		os.RemoveAll(tmp)
		return "", "", err
	}
	return tmp, dir, nil
}

// maxDownload bounds a downloaded plugin.
const maxDownload = 64 << 20

// downloadClient follows a redirect only where checkURL allows a source.
var downloadClient = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return checkURL(req.URL.String())
}}

func download(ctx context.Context, u, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := downloadClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("downloading %s: HTTP %d", u, resp.StatusCode)
	}
	f, err := os.Create(to)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxDownload+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxDownload {
		err = fmt.Errorf("%s is larger than %d MB", u, maxDownload>>20)
	}
	return err
}

// unzip extracts the archive into dir and returns the plugin's root: dir,
// or the one folder the archive holds.
func unzip(archive, dir string) (string, error) {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer r.Close()
	var total uint64
	for _, f := range r.File {
		if err := extractZipEntry(archive, dir, f, &total); err != nil {
			return "", err
		}
	}
	return zipRoot(dir), nil
}

func extractZipEntry(archive, dir string, f *zip.File, total *uint64) error {
	name := filepath.FromSlash(f.Name)
	if !filepath.IsLocal(name) {
		return fmt.Errorf("%s: %q leaves the archive", archive, f.Name)
	}
	dst := filepath.Join(dir, name)
	if f.FileInfo().IsDir() {
		return os.MkdirAll(dst, 0o755)
	}
	if !f.Mode().IsRegular() {
		return nil // no links
	}
	if *total += f.UncompressedSize64; *total > maxBytes {
		return fmt.Errorf("%s: larger than %d MB unpacked", archive, maxBytes>>20)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return extract(f, dst)
}

func zipRoot(dir string) string {
	if exists(filepath.Join(dir, Manifest)) {
		return dir
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(dir, entries[0].Name())
	}
	return dir
}

func extract(f *zip.File, dst string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode().Perm()|0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(rc, maxBytes))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

// copyTree copies the regular files and directories under src to dst
// (links and .git are left out).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(filepath.Join(dst, rel), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm()|0o600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	})
}
