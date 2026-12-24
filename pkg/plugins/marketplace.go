// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"context"
	"errors"
	"fmt"
	"io"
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
	return &m, cleanup, nil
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

func resolveMarketplaceSource(base, src string) string {
	if gitSource.MatchString(src) || strings.HasPrefix(src, "http") || filepath.IsAbs(src) {
		return src
	}
	if strings.HasPrefix(base, "http") {
		return base + "/" + src
	}
	return filepath.Join(base, filepath.FromSlash(src))
}

func stageMarketplaceMatch(ctx context.Context, match marketplaceMatch, name string) (*Staged, error) {
	e, m := match.entry, match.market
	st, err := Fetch(ctx, resolveMarketplaceSource(m.base, e.Source))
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
