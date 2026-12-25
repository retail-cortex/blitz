// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package i18n translates user-interface text.
//
// Each language is one JSON catalog:
//
//	{
//	  "meta": {"locale": "es", "name": "Español", "english_name": "Spanish"},
//	  "messages": {
//	    "session.resumed": "Sesión {id} reanudada",
//	    "files.count.one": "{count} archivo",
//	    "files.count.other": "{count} archivos"
//	  }
//	}
//
// Catalogs are embedded for the shipped languages and also loaded from extra
// directories (e.g. ~/.blitz/locales), so a language can be added, or a
// shipped translation corrected, without rebuilding. Lookups fall back along
// the locale chain (fr-CA → fr → en-US), so a partial catalog still works.
//
// Placeholders are {name}; values are passed as name/value pairs:
//
//	i18n.T("session.resumed", "id", id)
//
// Plurals use ".one"/".other" suffixed keys selected by N.
package i18n

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// Setup loads the catalogs (the built-in ones, and the files in dir) and
// makes locale ("" for DefaultLocale) the current language, telling warn
// about catalogs that don't load and a locale that isn't a language code.
func Setup(dir, locale string, warn func(string)) *Bundle {
	b, errs := NewBundle(dir)
	for _, err := range errs {
		warn(err.Error())
	}
	want := locale
	if want == "" {
		want = DefaultLocale
	}
	tag, err := b.Resolve(want)
	if err != nil {
		warn(fmt.Sprintf("ui.locale %q is not a language code; using %s", locale, DefaultLocale))
		tag, _ = b.Resolve(DefaultLocale)
	}
	SetCurrent(b.Localizer(tag))
	return b
}

// DefaultLocale is the source language; every key must exist in it.
const DefaultLocale = "en-US"

// PseudoLocale renders English text with accents and brackets, to spot text
// that was never moved into a catalog.
const PseudoLocale = "en-XA"

//go:embed locales/*.json
var embedded embed.FS

// Meta describes a catalog.
type Meta struct {
	Locale      string `json:"locale"`
	Name        string `json:"name"`         // in the language itself
	EnglishName string `json:"english_name"` // for users who can't read it
}

// Catalog is one language's messages.
type Catalog struct {
	Meta     Meta              `json:"meta"`
	Messages map[string]string `json:"messages"`
	tag      language.Tag
	sources  []string
}

// Bundle holds every loaded catalog.
type Bundle struct {
	mu       sync.RWMutex
	catalogs map[language.Tag]*Catalog
}

var placeholderRE = regexp.MustCompile(`\{([a-zA-Z_][a-zA-Z0-9_]*)\}`)

// NewBundle loads the embedded catalogs, then catalogs in dirs (later files
// add keys and override earlier translations). Problems with external files
// are returned but don't stop loading.
func NewBundle(dirs ...string) (*Bundle, []error) {
	b := &Bundle{catalogs: map[language.Tag]*Catalog{}}
	var errs []error
	entries, _ := fs.ReadDir(embedded, "locales")
	for _, e := range entries {
		data, _ := fs.ReadFile(embedded, "locales/"+e.Name())
		if err := b.add(data, "builtin:"+e.Name()); err != nil {
			panic(fmt.Sprintf("embedded catalog %s: %v", e.Name(), err)) // caught by tests
		}
	}
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			path := filepath.Join(dir, f.Name())
			data, err := os.ReadFile(path)
			if err == nil {
				err = b.add(data, path)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("locale catalog %s: %w", path, err))
			}
		}
	}
	if b.catalogs[language.MustParse(DefaultLocale)] == nil {
		panic("i18n: default catalog missing")
	}
	return b, errs
}

// CheckCatalog reports why data isn't a catalog a Bundle would load.
func CheckCatalog(data []byte) error {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return err
	}
	if _, err := language.Parse(c.Meta.Locale); err != nil {
		return fmt.Errorf("invalid meta.locale %q: %w", c.Meta.Locale, err)
	}
	if len(c.Messages) == 0 {
		return errors.New("catalog has no messages")
	}
	return nil
}

func (b *Bundle) add(data []byte, source string) error {
	var c Catalog
	if err := json.Unmarshal(data, &c); err != nil {
		return err
	}
	tag, err := language.Parse(c.Meta.Locale)
	if err != nil {
		return fmt.Errorf("invalid meta.locale %q: %w", c.Meta.Locale, err)
	}
	if len(c.Messages) == 0 {
		return errors.New("catalog has no messages")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if prev := b.catalogs[tag]; prev != nil {
		for k, v := range c.Messages {
			prev.Messages[k] = v
		}
		if c.Meta.Name != "" {
			prev.Meta.Name = c.Meta.Name
		}
		if c.Meta.EnglishName != "" {
			prev.Meta.EnglishName = c.Meta.EnglishName
		}
		prev.sources = append(prev.sources, source)
		return nil
	}
	c.tag, c.sources = tag, []string{source}
	if c.Meta.EnglishName == "" {
		c.Meta.EnglishName = display.English.Tags().Name(tag)
	}
	if c.Meta.Name == "" {
		c.Meta.Name = display.Self.Name(tag)
	}
	b.catalogs[tag] = &c
	return nil
}

// Available lists catalogs sorted by locale.
func (b *Bundle) Available() []Meta {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Meta, 0, len(b.catalogs))
	for _, c := range b.catalogs {
		out = append(out, c.Meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Locale < out[j].Locale })
	return out
}

// Catalog returns the catalog for exactly tag, if loaded.
func (b *Bundle) Catalog(tag string) (*Catalog, bool) {
	t, err := language.Parse(tag)
	if err != nil {
		return nil, false
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	c, ok := b.catalogs[t]
	return c, ok
}

// ErrUnknownLocale is returned when input can't be understood as a locale.
var ErrUnknownLocale = errors.New("unknown locale")

// Resolve turns user input into a locale tag. It accepts BCP 47 tags in any
// case with "-" or "_" ("es", "es-ES", "ES_es"), tolerates an invalid region
// by keeping the language ("ES-sp" → "es"), and matches catalog names in
// English or the language itself ("spanish", "español").
func (b *Bundle) Resolve(input string) (language.Tag, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return language.Und, ErrUnknownLocale
	}
	if t, ok := b.matchCatalogName(s); ok {
		return t, nil
	}
	if t, ok := matchDisplayName(s); ok {
		return t, nil
	}
	if t, ok := parseLocaleTag(s); ok {
		return t, nil
	}
	return language.Und, fmt.Errorf("%w: %q", ErrUnknownLocale, input)
}

func (b *Bundle) matchCatalogName(name string) (language.Tag, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for t, c := range b.catalogs {
		if strings.EqualFold(name, c.Meta.Name) || strings.EqualFold(name, c.Meta.EnglishName) {
			return t, true
		}
	}
	return language.Und, false
}

func matchDisplayName(name string) (language.Tag, bool) {
	for _, t := range display.Supported.Tags() {
		if strings.EqualFold(name, display.English.Tags().Name(t)) || strings.EqualFold(name, display.Self.Name(t)) {
			return t, true
		}
	}
	return language.Und, false
}

func parseLocaleTag(s string) (language.Tag, bool) {
	s = strings.ReplaceAll(s, "_", "-")
	if strings.EqualFold(s, PseudoLocale) {
		return language.MustParse(PseudoLocale), true
	}
	if t, err := language.Parse(s); err == nil && !t.IsRoot() {
		return t, true
	}
	base, _, _ := strings.Cut(s, "-")
	if t, err := language.Parse(base); err == nil && !t.IsRoot() {
		return t, true
	}
	return language.Und, false
}

// Placeholders returns the {names} used in msg.
func Placeholders(msg string) []string {
	var out []string
	for _, m := range placeholderRE.FindAllStringSubmatch(msg, -1) {
		out = append(out, m[1])
	}
	sort.Strings(out)
	return out
}

// Problems reports translation issues in catalog tag relative to the default:
// keys the default doesn't have, and placeholders that don't match.
func (b *Bundle) Problems(tag string) []string {
	c, ok := b.Catalog(tag)
	if !ok {
		return []string{"no catalog for " + tag}
	}
	def, _ := b.Catalog(DefaultLocale)
	var out []string
	for k, v := range c.Messages {
		base, found := def.Messages[k]
		if !found {
			// A language may use plural forms English doesn't: compare
			// against the English ".other" form of the same key.
			for _, suffix := range []string{".one", ".other"} {
				if stem, ok := strings.CutSuffix(k, suffix); ok {
					if other, ok := def.Messages[stem+".other"]; ok {
						base, found = other, true
					}
				}
			}
			if !found {
				out = append(out, "unknown key "+k)
				continue
			}
		}
		if strings.Join(Placeholders(v), ",") != strings.Join(Placeholders(base), ",") {
			out = append(out, fmt.Sprintf("%s: placeholders %v, English has %v", k, Placeholders(v), Placeholders(base)))
		}
	}
	sort.Strings(out)
	return out
}

// Missing lists default-locale keys the catalog doesn't translate.
func (b *Bundle) Missing(tag string) []string {
	c, ok := b.Catalog(tag)
	if !ok {
		return nil
	}
	def, _ := b.Catalog(DefaultLocale)
	var out []string
	for k := range def.Messages {
		if _, ok := c.Messages[k]; !ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
