// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package i18n

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// Localizer renders messages for one locale.
type Localizer struct {
	tag    language.Tag
	chain  []*Catalog // most specific first, ending with the default
	pseudo bool
}

// Localizer builds a localizer for tag, falling back through its parents
// and finally the default locale.
func (b *Bundle) Localizer(tag language.Tag) *Localizer {
	b.mu.RLock()
	defer b.mu.RUnlock()
	l := &Localizer{tag: tag, pseudo: tag == language.MustParse(PseudoLocale)}
	seen := map[language.Tag]bool{}
	for t := tag; ; t = t.Parent() {
		l.chain = b.appendCatalog(l.chain, seen, t)
		// "es-ES" has no exact catalog but "es" may; Parent handles that.
		// Also try the bare base language for tags whose parent skips it.
		if base, conf := t.Base(); conf != language.No {
			if bt, err := language.Compose(base); err == nil {
				l.chain = b.appendCatalog(l.chain, seen, bt)
			}
		}
		if t.IsRoot() {
			break
		}
	}
	// No catalog for the language itself: borrow a regional one ("fr" →
	// "fr-CA"), choosing the lowest tag so the result is stable.
	if len(l.chain) == 0 {
		if best := b.regionalFallback(tag); best != nil {
			l.chain = b.appendCatalog(l.chain, seen, best.tag)
		}
	}
	l.chain = b.appendCatalog(l.chain, seen, language.MustParse(DefaultLocale))
	return l
}

func (b *Bundle) appendCatalog(chain []*Catalog, seen map[language.Tag]bool, t language.Tag) []*Catalog {
	c := b.catalogs[t]
	if c == nil || seen[t] {
		return chain
	}
	seen[t] = true
	return append(chain, c)
}

func (b *Bundle) regionalFallback(tag language.Tag) *Catalog {
	want, _ := tag.Base()
	var best *Catalog
	for t, c := range b.catalogs {
		if base, _ := t.Base(); base == want && (best == nil || t.String() < best.tag.String()) {
			best = c
		}
	}
	return best
}

// Tag returns the requested locale.
func (l *Localizer) Tag() language.Tag { return l.tag }

// HasCatalog reports whether any non-default catalog serves this locale.
func (l *Localizer) HasCatalog() bool {
	return l.pseudo || l.IsEnglish() || len(l.chain) > 1 || l.chain[0].tag == l.tag
}

// LanguageName is the locale's English display name ("Spanish").
func (l *Localizer) LanguageName() string {
	return display.English.Tags().Name(l.tag)
}

// NativeName is the locale's name in its own language ("español").
func (l *Localizer) NativeName() string {
	for _, c := range l.chain {
		if c.tag == l.tag && c.Meta.Name != "" {
			return c.Meta.Name
		}
	}
	if n := display.Self.Name(l.tag); n != "" {
		return n
	}
	return l.LanguageName()
}

// IsEnglish reports whether the locale's language is English.
func (l *Localizer) IsEnglish() bool {
	base, _ := l.tag.Base()
	return base.String() == "en"
}

// Lookup returns the raw message for key and whether it was found.
func (l *Localizer) Lookup(key string) (string, bool) {
	for _, c := range l.chain {
		if m, ok := c.Messages[key]; ok {
			return m, true
		}
	}
	return "", false
}

// T renders key with name/value argument pairs. Missing keys render as the
// key itself so the problem is visible rather than silent.
func (l *Localizer) T(key string, args ...any) string {
	msg, ok := l.Lookup(key)
	if !ok {
		return key
	}
	msg = rename(key, msg)
	if l.pseudo {
		msg = pseudoize(msg)
	}
	return fill(msg, args)
}

// N renders the plural form of key for count; count is also available as
// {count}.
func (l *Localizer) N(key string, count int, args ...any) string {
	form := key + "." + pluralCategory(l.tag, count)
	if _, ok := l.Lookup(form); !ok {
		form = key + ".other"
	}
	return l.T(form, append([]any{"count", count}, args...)...)
}

func fill(msg string, args []any) string {
	if len(args) == 0 || !strings.Contains(msg, "{") {
		return msg
	}
	vals := make(map[string]string, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		vals[fmt.Sprint(args[i])] = fmt.Sprint(args[i+1])
	}
	return placeholderRE.ReplaceAllStringFunc(msg, func(m string) string {
		if v, ok := vals[m[1:len(m)-1]]; ok {
			return v
		}
		return m
	})
}

// pluralCategory returns "one" or "other" using CLDR's rules for the common
// cases; languages without a singular form always get "other".
func pluralCategory(tag language.Tag, n int) string {
	base, _ := tag.Base()
	switch base.String() {
	case "ja", "zh", "ko", "th", "vi", "id":
		return "other"
	case "fr":
		if n == 0 || n == 1 {
			return "one"
		}
	case "pt":
		if region, _ := tag.Region(); region.String() == "BR" && (n == 0 || n == 1) {
			return "one"
		}
		if n == 1 {
			return "one"
		}
	default:
		if n == 1 {
			return "one"
		}
	}
	return "other"
}

var pseudoMap = strings.NewReplacer("a", "á", "e", "é", "i", "í", "o", "ö", "u", "ü", "A", "Å", "E", "É", "O", "Ø", "c", "ç", "n", "ñ")

func pseudoize(msg string) string {
	// Accent letters outside {placeholders}.
	var sb strings.Builder
	last := 0
	for _, loc := range placeholderRE.FindAllStringIndex(msg, -1) {
		sb.WriteString(pseudoMap.Replace(msg[last:loc[0]]))
		sb.WriteString(msg[loc[0]:loc[1]])
		last = loc[1]
	}
	sb.WriteString(pseudoMap.Replace(msg[last:]))
	return "⟦" + sb.String() + "⟧"
}

// Package-level localizer used by the UI.

var (
	defaultBundle     *Bundle
	defaultBundleOnce sync.Once
	current           atomic.Pointer[Localizer]
)

// Default returns the bundle of embedded catalogs.
func Default() *Bundle {
	defaultBundleOnce.Do(func() { defaultBundle, _ = NewBundle() })
	return defaultBundle
}

// SetCurrent sets the localizer used by T and N.
func SetCurrent(l *Localizer) { current.Store(l) }

// Current returns the active localizer (English until SetCurrent).
func Current() *Localizer {
	if l := current.Load(); l != nil {
		return l
	}
	l := Default().Localizer(language.MustParse(DefaultLocale))
	current.CompareAndSwap(nil, l)
	return current.Load()
}

// T renders key with the active localizer.
func T(key string, args ...any) string { return Current().T(key, args...) }

// N renders a plural with the active localizer.
func N(key string, count int, args ...any) string { return Current().N(key, count, args...) }

// ReplyInstruction tells the model to answer in the user's language; empty
// for English.
func ReplyInstruction(l *Localizer) string {
	if l == nil || l.IsEnglish() || l.pseudo {
		return ""
	}
	name := l.LanguageName()
	return fmt.Sprintf("\n\n## Response Language\nThe user's interface language is %s (%s). Write your replies to the user in %s unless they ask for another language. Keep code, identifiers, file paths, commands, and tool output exactly as they are.",
		name, l.tag, name)
}

// Product is the program's own name, said where no organization's is.
const Product = "Blitz"

// appName is the organization's name, said in place of Blitz's (spec_053
// EN-51); empty for Blitz's own.
var appName atomic.Pointer[string]

// fixedKeys name the program itself, never the organization's app (EN-51):
// "Built on Blitz", Blitz's releases, license, themes and its reinstall
// hints. A key ending in "." covers every key under it. The list is
// fixed_keys.json, which the desktop window's i18n.ts imports too, so the
// two can't drift.
var fixedKeys = func() []string {
	var keys []string
	if err := json.Unmarshal(fixedKeysJSON, &keys); err != nil {
		panic(fmt.Sprintf("fixed_keys.json: %v", err)) // caught by tests
	}
	return keys
}()

//go:embed fixed_keys.json
var fixedKeysJSON []byte

// FixedName reports whether key names the program itself, so keeps
// "Blitz" under an organization's name.
func FixedName(key string) bool {
	for _, k := range fixedKeys {
		if key == k || (strings.HasSuffix(k, ".") && strings.HasPrefix(key, k)) {
			return true
		}
	}
	return false
}

// SetAppName says name in place of "Blitz" in the words T and N return,
// but where they name the program itself ("" for Blitz's own).
func SetAppName(name string) { appName.Store(&name) }

// AppName is the name the program goes by: the organization's, else Blitz.
func AppName() string {
	if p := appName.Load(); p != nil && *p != "" {
		return *p
	}
	return Product
}

var blitzRE = regexp.MustCompile(`\bBlitz\b`)

func rename(key, msg string) string {
	name := AppName()
	if name == Product || FixedName(key) || !strings.Contains(msg, Product) {
		return msg
	}
	return blitzRE.ReplaceAllLiteralString(msg, name)
}
