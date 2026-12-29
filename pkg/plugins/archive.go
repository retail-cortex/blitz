// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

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
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	return addr.Unmap().IsLoopback()
}

// isDisallowedRemoteIP reports whether ip is a loopback, private, link-local,
// or unspecified address that remote downloads must not connect to
// (Implements: PLG-31).
func isDisallowedRemoteIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

// isLocalOrPrivateHost reports whether host is localhost, loopback, private,
// link-local, or unspecified IP address (Implements: PLG-31).
func isLocalOrPrivateHost(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if h == "" {
		return false
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	return isDisallowedRemoteIP(addr)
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

const (
	// maxDownload bounds a downloaded plugin.
	maxDownload = 64 << 20
	// maxZipEntries bounds the number of entries in a plugin zip archive
	// (Implements: PLG-30).
	maxZipEntries = 4096
)

// checkRedirect enforces redirect depth, URL policy, scheme non-downgrade, and
// prevents non-loopback HTTPS requests from redirecting to loopback, private,
// or link-local addresses (Implements: PLG-31).
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if !strings.EqualFold(req.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "http") {
		return fmt.Errorf("%s: unsupported redirect scheme %q", req.URL.String(), req.URL.Scheme)
	}
	if err := checkURL(req.URL.String()); err != nil {
		return err
	}
	if len(via) == 0 {
		return nil
	}
	prev := via[len(via)-1]
	if strings.EqualFold(prev.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
		return fmt.Errorf("%s: refusing redirect scheme downgrade from %s to %s", req.URL.String(), prev.URL.Scheme, req.URL.Scheme)
	}
	if strings.EqualFold(prev.URL.Scheme, "https") && !isLocalOrPrivateHost(prev.URL.Hostname()) && isLocalOrPrivateHost(req.URL.Hostname()) {
		return fmt.Errorf("%s: refusing redirect from remote host %q to local/private host %q", req.URL.String(), prev.URL.Hostname(), req.URL.Hostname())
	}
	return nil
}

type ipLookupFunc func(ctx context.Context, network, host string) ([]netip.Addr, error)
type rawDialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// resolveAndValidateRemoteIPs resolves host (or parses a literal IP) and
// rejects any loopback, private, link-local, or unspecified address so remote
// downloads cannot be redirected via DNS rebinding (Implements: PLG-31).
func resolveAndValidateRemoteIPs(ctx context.Context, lookup ipLookupFunc, host string) ([]netip.Addr, error) {
	if isLocalOrPrivateHost(host) {
		return nil, fmt.Errorf("refusing remote connection to local/private host %q", host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.Unmap()}, nil
	}
	ips, err := lookup(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for %q", host)
	}
	out := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		ip = ip.Unmap()
		if isDisallowedRemoteIP(ip) {
			return nil, fmt.Errorf("refusing remote connection to %q: resolved to disallowed IP %s", host, ip)
		}
		out = append(out, ip)
	}
	return out, nil
}

// newPinnedRemoteDialContext returns a DialContext function that resolves DNS
// once, rejects any disallowed IP, and dials the validated IP directly to
// prevent DNS rebinding (Implements: PLG-31).
func newPinnedRemoteDialContext(lookup ipLookupFunc, dial rawDialFunc) rawDialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		ips, err := resolveAndValidateRemoteIPs(ctx, lookup, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			conn, derr := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if derr == nil {
				return conn, nil
			}
			lastErr = derr
		}
		return nil, lastErr
	}
}

func newRemoteDownloadClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	dialer := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = newPinnedRemoteDialContext(net.DefaultResolver.LookupNetIP, dialer.DialContext)
	return &http.Client{
		Transport:     tr,
		CheckRedirect: checkRedirect,
	}
}

// downloadClient follows a redirect only where checkRedirect allows it and is
// used when the caller explicitly targets a loopback endpoint (Implements: PLG-31).
var downloadClient = &http.Client{CheckRedirect: checkRedirect}

// remoteDownloadClient enforces dial-time IP pinning on non-loopback HTTPS
// downloads to block DNS rebinding and hostname-to-localhost SSRF (Implements: PLG-31).
var remoteDownloadClient = newRemoteDownloadClient()

func downloadClientForURL(u *url.URL) *http.Client {
	if u != nil && strings.EqualFold(u.Scheme, "https") && !loopback(u.Hostname()) {
		return remoteDownloadClient
	}
	return downloadClient
}

func download(ctx context.Context, u, to string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := downloadClientForURL(req.URL).Do(req)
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
// or the one folder the archive holds (Implements: PLG-30).
func unzip(archive, dir string) (string, error) {
	return unzipWithLimits(archive, dir, maxZipEntries, maxBytes)
}

func unzipWithLimits(archive, dir string, maxEntries int, maxUnpacked int64) (string, error) {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return "", err
	}
	defer r.Close()
	if len(r.File) > maxEntries {
		return "", fmt.Errorf("%s: archive has %d entries (max %d)", archive, len(r.File), maxEntries)
	}
	var totalWritten int64
	for _, f := range r.File {
		if err := extractZipEntry(archive, dir, f, maxUnpacked, &totalWritten); err != nil {
			return "", err
		}
	}
	return zipRoot(dir), nil
}

func extractZipEntry(archive, dir string, f *zip.File, maxUnpacked int64, totalWritten *int64) error {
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
	// Fast-reject entries whose declared size alone exceeds the archive limit.
	if f.UncompressedSize64 > uint64(maxUnpacked) {
		return fmt.Errorf("%s: larger than %d MB unpacked", archive, maxUnpacked>>20)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	remaining := maxUnpacked - *totalWritten
	written, err := extract(f, dst, remaining)
	*totalWritten += written
	if err != nil {
		return err
	}
	if *totalWritten > maxUnpacked {
		return fmt.Errorf("%s: larger than %d MB unpacked", archive, maxUnpacked>>20)
	}
	return nil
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

func extract(f *zip.File, dst string, remaining int64) (int64, error) {
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode().Perm()|0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, remaining+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return n, err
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
