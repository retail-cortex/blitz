// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/retail-cortex/blitz/pkg/atomicfile"
)

var tableRE = regexp.MustCompile(`^\s*\[\[?\s*([^\]]+?)\s*\]\]?\s*(#.*)?$`)

// SaveUILocale records locale as [ui] locale in dir/.env.toml, editing only
// that line so comments, ordering and encrypted values are kept. The file is
// created (mode 600) if missing. It returns the file written.
func SaveUILocale(dir, locale string) (string, error) {
	return editConfigFile(dir,
		func(doc string) string { return setTOMLKey(doc, "ui", "locale", strconv.Quote(locale)) },
		func(check map[string]any) error {
			if ui, _ := check["ui"].(map[string]any); ui == nil || ui["locale"] != locale {
				return errors.New("could not set [ui] locale")
			}
			return nil
		})
}

// editConfigFile applies edit to dir/.env.toml (created mode 600 if
// missing), refuses results that aren't valid TOML or fail verify, and
// replaces the file atomically with its permissions kept.
func editConfigFile(dir string, edit func(doc string) string, verify func(map[string]any) error) (string, error) {
	if dir == "" {
		return "", errors.New("no configuration directory")
	}
	path := filepath.Join(dir, ".env.toml")
	if err := editTOMLFile(path, edit, verify); err != nil {
		return "", err
	}
	return path, nil
}

// editTOMLFile applies edit to path (created mode 600 if missing), refuses
// results that aren't valid TOML or fail verify, and replaces the file
// atomically with its permissions kept.
func editTOMLFile(path string, edit func(doc string) string, verify func(map[string]any) error) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("no configuration file path")
	}
	if err := guardTestWrite(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	// One edit at a time across processes (the service, the CLI, the
	// tray): each reads what the last wrote, so none is lost (N26
	// api-client-config#20).
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockFile(lock); err != nil {
		return err
	}
	defer unlockFile(lock)
	orig, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	perm := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}

	updated := edit(string(orig))
	var check map[string]any
	if _, err := toml.Decode(updated, &check); err != nil {
		return fmt.Errorf("%s would not be valid TOML after the change: %w", path, err)
	}
	if err := verify(check); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return atomicfile.MkdirWrite(path, []byte(updated), 0o700, perm)
}

// setTOMLKey sets key = value in [table], replacing an existing assignment,
// inserting one at the end of the table, or appending the table.
func setTOMLKey(doc, table, key, value string) string {
	lines := strings.Split(doc, "\n")
	line := key + " = " + value
	start, end := findTOMLTable(lines, table)
	if start < 0 {
		doc = strings.TrimRight(doc, "\n")
		if doc != "" {
			doc += "\n\n"
		}
		return doc + "[" + table + "]\n" + line + "\n"
	}
	if updated, ok := replaceTOMLKeyLine(lines, start, end, key, line); ok {
		return updated
	}
	// Insert after the table's last non-blank line.
	at := end
	for at > start+1 && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	lines = append(lines[:at], append([]string{line}, lines[at:]...)...)
	return strings.Join(lines, "\n")
}

func tableHeaderMatches(header, table string) bool {
	return header == table || slices.Equal(splitKey(header), splitKey(table))
}

func findTOMLTable(lines []string, table string) (start, end int) {
	start, end = -1, len(lines)
	for i, l := range lines {
		m := tableRE.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		if start >= 0 {
			return start, i
		}
		if tableHeaderMatches(m[1], table) && !strings.HasPrefix(strings.TrimSpace(l), "[[") {
			start = i
		}
	}
	return start, end
}

func replaceTOMLKeyLine(lines []string, start, end int, key, line string) (string, bool) {
	keyRE := regexp.MustCompile(`^(\s*)` + regexp.QuoteMeta(key) + `\s*=`)
	for i := start + 1; i < end; i++ {
		m := keyRE.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		endLine := tomlValueEndLine(lines, i)
		comment := ""
		if endLine == i {
			if j := commentStart(lines[i]); j >= 0 {
				comment = "   " + lines[i][j:]
			}
		}
		lines = slices.Replace(lines, i, endLine+1, m[1]+line+comment)
		return strings.Join(lines, "\n"), true
	}
	return "", false
}

// tomlValueEndLine returns the 0-based index of the closing line for the TOML
// assignment starting at lines[start]. It scans from after '=' tracking bracket
// and brace depth across lines while ignoring # comments and TOML string
// literals (basic, literal, and multi-line).
func tomlValueEndLine(lines []string, start int) int {
	if start < 0 || start >= len(lines) {
		return start
	}
	eq := tomlAssignIndex(lines[start])
	if eq < 0 {
		return start
	}
	depth := 0
	quote := ""
	for li := start; li < len(lines); li++ {
		i := 0
		if li == start {
			i = eq + 1
		}
		quote, depth = scanTOMLLine(lines[li], i, quote, depth)
		if quote == "" && depth == 0 {
			return li
		}
	}
	return start
}

func scanTOMLLine(line string, i int, quote string, depth int) (string, int) {
	for i < len(line) {
		if quote != "" {
			i, quote = consumeQuotedTOML(line, i, quote)
			continue
		}
		if line[i] == '#' {
			return "", depth
		}
		if q := openingTOMLQuote(line[i:]); q != "" {
			quote = q
			i += len(q)
			continue
		}
		depth = adjustTOMLDepth(line[i], depth)
		i++
	}
	return quote, depth
}

func openingTOMLQuote(rest string) string {
	switch {
	case strings.HasPrefix(rest, `"""`):
		return `"""`
	case strings.HasPrefix(rest, `'''`):
		return `'''`
	case rest[0] == '"' || rest[0] == '\'':
		return rest[:1]
	default:
		return ""
	}
}

func adjustTOMLDepth(b byte, depth int) int {
	switch b {
	case '[', '{':
		return depth + 1
	case ']', '}':
		if depth > 0 {
			return depth - 1
		}
	}
	return depth
}

func consumeQuotedTOML(line string, i int, quote string) (int, string) {
	delim := quote[0]
	escaped := delim == '"'
	for i < len(line) {
		if escaped && line[i] == '\\' {
			i += 2
			continue
		}
		if strings.HasPrefix(line[i:], quote) {
			if len(quote) == 3 {
				for extra := 0; extra < 2 && i+3 < len(line) && line[i+3] == delim; extra++ {
					i++
				}
			}
			return i + len(quote), ""
		}
		i++
	}
	if len(quote) == 1 {
		return i, ""
	}
	return i, quote
}

func tomlAssignIndex(line string) int {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0 && c == '\\' && quote == '"':
			i++
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case quote == 0 && c == '=':
			return i
		}
	}
	return -1
}

// commentStart returns the index of a trailing # comment outside strings, or -1.
func commentStart(line string) int {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0 && c == '\\' && quote == '"':
			i++
		case quote != 0 && c == quote:
			quote = 0
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case quote == 0 && c == '#':
			return i
		}
	}
	return -1
}
