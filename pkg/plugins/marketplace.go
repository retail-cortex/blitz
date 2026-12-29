// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// IndexFile is a marketplace's index.
const IndexFile = "marketplace.toml"

// Marketplace is a list of plugins to install by name
// (spec_027_parity PAR-PLG-03).
type Marketplace struct {
	Name    string  `toml:"name"`
	Plugins []Entry `toml:"plugins"`
	// base is where relative sources are, once fetched.
	base string
	// remote is true when the marketplace was fetched via https:// or git
	// (Implements: PLG-31).
	remote bool
}

// Entry is a plugin a marketplace offers: where to get it, and the hash
// its content must have.
type Entry struct {
	Name        string `toml:"name"`
	Version     string `toml:"version"`
	Description string `toml:"description"`
	// Source is a git repository, an https .zip, or a path relative to
	// the marketplace.
	Source string `toml:"source"`
	Hash   string `toml:"hash"`
}

// Known is a marketplace the user added.
type Known struct {
	Name string `toml:"name"`
	URL  string `toml:"url"`
}

const marketsFile = "marketplaces.toml"

// Marketplaces are those the user added.
func (s *Store) Marketplaces() ([]Known, error) {
	var f struct {
		Marketplaces []Known `toml:"marketplaces"`
	}
	if _, err := toml.DecodeFile(filepath.Join(s.Dir, marketsFile), &f); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", marketsFile, err)
	}
	return f.Marketplaces, nil
}

func (s *Store) saveMarkets(list []Known) error {
	return s.writeFile(marketsFile, func(w io.Writer) error {
		return toml.NewEncoder(w).Encode(struct {
			Marketplaces []Known `toml:"marketplaces"`
		}{list})
	})
}

// AddMarketplace fetches the index at url (a marketplace.toml over https,
// a git repository holding one, or a local file or directory), and
// remembers it under its name.
func (s *Store) AddMarketplace(ctx context.Context, url string) (*Marketplace, error) {
	m, cleanup, err := FetchMarketplace(ctx, url)
	if err != nil {
		return nil, err
	}
	cleanup()
	list, err := s.Marketplaces()
	if err != nil {
		return nil, err
	}
	list = slices.DeleteFunc(list, func(k Known) bool { return k.Name == m.Name })
	return m, s.saveMarkets(append(list, Known{Name: m.Name, URL: url}))
}

// RemoveMarketplace forgets one.
func (s *Store) RemoveMarketplace(name string) error {
	list, err := s.Marketplaces()
	if err != nil {
		return err
	}
	n := len(list)
	list = slices.DeleteFunc(list, func(k Known) bool { return k.Name == name })
	if len(list) == n {
		return fmt.Errorf("no marketplace %q", name)
	}
	return s.saveMarkets(list)
}

// FetchMarketplace reads the index at url; cleanup removes what was
// downloaded (after the plugins it lists are fetched).
func FetchMarketplace(ctx context.Context, url string) (*Marketplace, func(), error) {
	if err := checkURL(url); err != nil {
		return nil, func() {}, err
	}
	path, cleanup, err := fetchMarketplaceIndex(ctx, url)
	if err != nil {
		return nil, func() {}, err
	}
	var m Marketplace
	if _, err := toml.DecodeFile(path, &m); err != nil {
		cleanup()
		return nil, func() {}, fmt.Errorf("%s: %w", IndexFile, err)
	}
	if !validName.MatchString(m.Name) {
		cleanup()
		return nil, func() {}, fmt.Errorf("%s: name %q", IndexFile, m.Name)
	}
	m.base = marketplaceBase(url, path)
	m.remote = isRemoteMarketplaceURL(url)
	return &m, cleanup, nil
}

func isExplicitRemoteSource(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "ssh://") ||
		strings.HasPrefix(lower, "git@")
}

func isRemoteMarketplaceURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return isExplicitRemoteSource(lower) || strings.HasPrefix(lower, "git://")
}

func fetchMarketplaceIndex(ctx context.Context, url string) (string, func(), error) {
	switch {
	case gitSource.MatchString(url):
		return cloneMarketplace(ctx, url)
	case isHTTPURL(url):
		return downloadMarketplace(ctx, url)
	default:
		path := url
		if isDir(path) {
			path = filepath.Join(path, IndexFile)
		}
		return path, func() {}, nil
	}
}

func cloneMarketplace(ctx context.Context, url string) (string, func(), error) {
	tmp, err := os.MkdirTemp("", "blitz-market-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { os.RemoveAll(tmp) }
	cmd := exec.CommandContext(ctx, "git", "clone", "--quiet", "--depth", "1", "--", url, filepath.Join(tmp, "m"))
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("git clone %s: %v: %s", url, err, strings.TrimSpace(string(out)))
	}
	return filepath.Join(tmp, "m", IndexFile), cleanup, nil
}

func downloadMarketplace(ctx context.Context, url string) (string, func(), error) {
	tmp, err := os.MkdirTemp("", "blitz-market-")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { os.RemoveAll(tmp) }
	path := filepath.Join(tmp, IndexFile)
	if err := download(ctx, url, path); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return path, cleanup, nil
}

func marketplaceBase(url, path string) string {
	if strings.HasPrefix(url, "http") && !gitSource.MatchString(url) {
		return strings.TrimSuffix(url, "/"+IndexFile) // relative sources are URLs next to it
	}
	return filepath.Dir(path)
}

var qualified = regexp.MustCompile(`^([a-z0-9][a-z0-9._-]*)@([a-z0-9][a-z0-9._-]*)$`)

type marketplaceMatch struct {
	entry  Entry
	market *Marketplace
}

// FromMarketplace fetches the plugin name (or name@marketplace) from the
// user's marketplaces and checks its hash. ok is false when ref isn't a
// marketplace name at all (a path or URL).
func (s *Store) FromMarketplace(ctx context.Context, ref string) (st *Staged, ok bool, err error) {
	name, market, ok := parseMarketplaceRef(ref)
	if !ok {
		return nil, false, nil
	}
	known, err := s.Marketplaces()
	if err != nil {
		return nil, true, err
	}
	found, unread, cleanups := searchMarketplaces(ctx, known, name, market)
	defer func() {
		for _, c := range cleanups {
			c()
		}
	}()
	match, isMarketRef, err := resolveMarketplaceMatch(ref, name, market, known, found, unread)
	if err != nil || !isMarketRef {
		return nil, isMarketRef, err
	}
	st, err = stageMarketplaceMatch(ctx, match, name)
	return st, true, err
}

func parseMarketplaceRef(ref string) (name, market string, ok bool) {
	if m := qualified.FindStringSubmatch(ref); m != nil {
		return m[1], m[2], true
	}
	if !validName.MatchString(ref) || isDir(ref) || strings.HasSuffix(ref, ".zip") {
		return "", "", false
	}
	return ref, "", true
}

func searchMarketplaces(ctx context.Context, known []Known, name, market string) ([]marketplaceMatch, []error, []func()) {
	var found []marketplaceMatch
	var unread []error // marketplaces that couldn't be fetched: the others are still looked in
	var cleanups []func()
	for _, k := range known {
		if market != "" && k.Name != market {
			continue
		}
		m, cleanup, err := FetchMarketplace(ctx, k.URL)
		if err != nil {
			unread = append(unread, fmt.Errorf("marketplace %s: %w", k.Name, err))
			continue
		}
		cleanups = append(cleanups, cleanup)
		for _, e := range m.Plugins {
			if e.Name == name {
				found = append(found, marketplaceMatch{entry: e, market: m})
			}
		}
	}
	return found, unread, cleanups
}

func resolveMarketplaceMatch(ref, name, market string, known []Known, found []marketplaceMatch, unread []error) (marketplaceMatch, bool, error) {
	if len(found) == 1 {
		return found[0], true, nil
	}
	if len(found) > 1 {
		return marketplaceMatch{}, true, fmt.Errorf("several marketplaces offer %s: say which, %s@<marketplace>", name, name)
	}
	if market == "" && len(known) == 0 {
		return marketplaceMatch{}, false, nil
	}
	if market != "" && !slices.ContainsFunc(known, func(k Known) bool { return k.Name == market }) {
		return marketplaceMatch{}, true, fmt.Errorf("no marketplace %q has been added (blitz plugin marketplace add <url>)", market)
	}
	if len(unread) > 0 {
		return marketplaceMatch{}, true, fmt.Errorf("no marketplace that could be read offers %s: %w", ref, errors.Join(unread...))
	}
	return marketplaceMatch{}, true, fmt.Errorf("no marketplace offers %s", ref)
}

func hasParentTraversal(src string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(src, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func scpGitHost(raw string) (string, bool) {
	rest := strings.TrimSpace(raw)
	if len(rest) < 4 || !strings.EqualFold(rest[:4], "git@") {
		return "", false
	}
	rest = rest[4:]
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end <= 1 || end+1 >= len(rest) || rest[end+1] != ':' {
			return "", false
		}
		return rest[1:end], true
	}
	host, _, ok := strings.Cut(rest, ":")
	if !ok || host == "" || strings.ContainsAny(host, "/\\") {
		return "", false
	}
	return host, true
}

func validateRemoteSourceHost(marketName, src, host string) error {
	if isLocalOrPrivateHost(host) {
		return fmt.Errorf("remote marketplace %q cannot reference local/private host %q in %q", marketName, host, src)
	}
	return nil
}

func validateRemoteURLSource(marketName, trimmed, src string) error {
	u, err := url.Parse(trimmed)
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("remote marketplace %q has invalid URL source %q", marketName, src)
	}
	return validateRemoteSourceHost(marketName, src, u.Hostname())
}

func validateRemoteMarketplaceSource(marketName, src string) error {
	trimmed := strings.TrimSpace(src)
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(lower, "http://"):
		return fmt.Errorf("remote marketplace %q cannot reference plain http source %q", marketName, src)
	case strings.HasPrefix(lower, "git://"):
		return fmt.Errorf("remote marketplace %q cannot reference unencrypted git:// source %q", marketName, src)
	case strings.HasPrefix(lower, "file://"):
		return fmt.Errorf("remote marketplace %q cannot reference file URL %q", marketName, src)
	case strings.HasPrefix(lower, "https://"), strings.HasPrefix(lower, "ssh://"):
		return validateRemoteURLSource(marketName, trimmed, src)
	case strings.HasPrefix(lower, "git@"):
		host, ok := scpGitHost(trimmed)
		if !ok {
			return fmt.Errorf("remote marketplace %q has invalid git source %q", marketName, src)
		}
		return validateRemoteSourceHost(marketName, src, host)
	case filepath.IsAbs(trimmed):
		return fmt.Errorf("remote marketplace %q cannot reference absolute local path %q", marketName, src)
	case hasParentTraversal(trimmed):
		return fmt.Errorf("remote marketplace %q source %q escapes marketplace base", marketName, src)
	default:
		return nil
	}
}

// resolveMarketplaceSource resolves an entry's source relative to m. When
// m.remote is true, absolute local paths, path traversal escaping m.base,
// file:// URLs, plain http:// sources, bare *.git external escapes, and
// local/private hosts on https://, ssh://, or git@ URLs are rejected
// (Implements: PLG-31).
func resolveMarketplaceSource(m *Marketplace, src string) (string, error) {
	if m.remote {
		if err := validateRemoteMarketplaceSource(m.Name, src); err != nil {
			return "", err
		}
		if isExplicitRemoteSource(src) {
			return strings.TrimSpace(src), nil
		}
	} else if gitSource.MatchString(src) || isHTTPURL(src) || filepath.IsAbs(src) {
		return src, nil
	}
	rel := filepath.FromSlash(src)
	if m.remote && !filepath.IsLocal(rel) {
		return "", fmt.Errorf("remote marketplace %q source %q escapes marketplace base", m.Name, src)
	}
	if isHTTPURL(m.base) {
		return m.base + "/" + src, nil
	}
	return filepath.Join(m.base, rel), nil
}

func stageMarketplaceMatch(ctx context.Context, match marketplaceMatch, name string) (*Staged, error) {
	e, m := match.entry, match.market
	src, err := resolveMarketplaceSource(m, e.Source)
	if err != nil {
		return nil, err
	}
	st, err := Fetch(ctx, src)
	if err != nil {
		return nil, err
	}
	if err := verifyMarketplacePlugin(st, e, m.Name); err != nil {
		st.Discard()
		return nil, err
	}
	if st.tmp == "" { // inside the marketplace: copy it out before that's removed
		if err := detachStaged(st); err != nil {
			return nil, err
		}
	}
	st.Source = name + "@" + m.Name
	return st, nil
}

func verifyMarketplacePlugin(st *Staged, e Entry, marketName string) error {
	if st.Name != e.Name {
		return fmt.Errorf("%s's source holds the plugin %q", e.Name, st.Name)
	}
	if e.Hash == "" {
		return fmt.Errorf("marketplace %s gives no hash for %s: it can't be checked", marketName, e.Name)
	}
	if h, err := Hash(st.Dir); err != nil || h != e.Hash {
		return fmt.Errorf("%s's content doesn't match the hash marketplace %s gives (%s)", e.Name, marketName, e.Hash)
	}
	return nil
}

func detachStaged(st *Staged) error {
	tmp, err := os.MkdirTemp("", "blitz-plugin-")
	if err != nil {
		return err
	}
	dst := filepath.Join(tmp, "p")
	if err := copyTree(st.Dir, dst); err != nil {
		os.RemoveAll(tmp)
		return err
	}
	st.tmp, st.Dir = tmp, dst
	return nil
}
