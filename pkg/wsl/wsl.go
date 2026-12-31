// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package wsl provides dependency-free helpers for Windows Subsystem for Linux
// (WSL): spec parsing, distro discovery, bidirectional path translation, and
// WSLENV environment variable management.
package wsl

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf16"
)

// Testability seams for OS, filesystem, and subprocess boundaries.
var (
	currentGOOS = func() string { return runtime.GOOS }
	fileExists  = isRegularFile
	listRunner  = runListCommand
)

// ValidDistro reports whether name is a safe WSL distribution name matching
// ^[A-Za-z0-9._-]+$ without leading flag dashes or dot-only path segments.
func ValidDistro(name string) bool {
	if name == "" || name == "." || name == ".." || name[0] == '-' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !isASCIILetter(c) && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// ParseSpec parses a WSL shell specification ("wsl", "wsl.exe", or
// "wsl:<distro>", case-insensitively after trimming surrounding whitespace).
// It returns the requested distro (empty for the default distro) and true when
// raw is a valid WSL spec, or ("", false) when raw is not a WSL spec or has an
// invalid distro name.
func ParseSpec(raw string) (distro string, ok bool) {
	s := strings.TrimSpace(raw)
	if strings.EqualFold(s, "wsl") || strings.EqualFold(s, "wsl.exe") {
		return "", true
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "wsl:") {
		d := s[4:]
		if !ValidDistro(d) {
			return "", false
		}
		return d, true
	}
	return "", false
}

// ToWSLPath translates an absolute Windows drive path (e.g. C:\Users\ryan\repo
// or C:/Users/ryan/repo) or a WSL UNC path (\\wsl.localhost\<distro>\... or
// \\wsl$\<distro>\..., with either slash style) into a POSIX Linux path.
// For UNC WSL paths it also extracts the distro name; for drive paths distro
// is empty. It returns ("", "", false) for relative paths or non-WSL UNC paths.
func ToWSLPath(winPath string) (wslPath string, distro string, ok bool) {
	if winPath == "" {
		return "", "", false
	}
	if p, matched := toWSLDrivePath(winPath); matched {
		return p, "", true
	}
	return toWSLUNCPath(winPath)
}

func toWSLDrivePath(winPath string) (string, bool) {
	if len(winPath) < 3 || !isASCIILetter(winPath[0]) || winPath[1] != ':' {
		return "", false
	}
	if winPath[2] != '\\' && winPath[2] != '/' {
		return "", false
	}
	drive := strings.ToLower(winPath[:1])
	rest := path.Clean(strings.ReplaceAll(winPath[2:], "\\", "/"))
	if rest == "/" {
		return "/mnt/" + drive, true
	}
	return "/mnt/" + drive + rest, true
}

func toWSLUNCPath(winPath string) (string, string, bool) {
	norm := strings.ReplaceAll(winPath, "\\", "/")
	if !strings.HasPrefix(norm, "//") {
		return "", "", false
	}
	host, rest, hasRest := strings.Cut(norm[2:], "/")
	if !hasRest || rest == "" || (!strings.EqualFold(host, "wsl.localhost") && !strings.EqualFold(host, "wsl$")) {
		return "", "", false
	}
	d, sub, hasSub := strings.Cut(rest, "/")
	if !ValidDistro(d) {
		return "", "", false
	}
	if !hasSub || sub == "" {
		return "/", d, true
	}
	return path.Clean("/" + sub), d, true
}

// FromWSLPath translates a POSIX Linux path inside WSL into a Windows host
// path using Windows backslash separators regardless of the current host OS.
// Drive mounts (/mnt/<drive> or /mnt/<drive>/...) become <DRIVE>:\...; native
// Linux paths (/ or /home/...) become \\wsl.localhost\<distro>\... when distro
// is non-empty, or are returned unchanged when distro is empty or wslPath is
// not absolute.
func FromWSLPath(wslPath, distro string) string {
	if wslPath == "" || wslPath[0] != '/' {
		return wslPath
	}
	cleaned := path.Clean(wslPath)
	if strings.HasPrefix(cleaned, "/mnt/") && len(cleaned) >= 6 && isASCIILetter(cleaned[5]) && (len(cleaned) == 6 || cleaned[6] == '/') {
		drive := strings.ToUpper(cleaned[5:6])
		if len(cleaned) == 6 {
			return drive + `:\`
		}
		return drive + `:\` + strings.ReplaceAll(cleaned[7:], "/", `\`)
	}
	if distro == "" {
		return wslPath
	}
	if cleaned == "/" {
		return `\\wsl.localhost\` + distro
	}
	return `\\wsl.localhost\` + distro + strings.ReplaceAll(cleaned, "/", `\`)
}

// ParseListOutput decodes the output of "wsl.exe --list --quiet", supporting
// both UTF-8 (WSL_UTF8=1) and Windows' default UTF-16LE output (with or
// without a BOM), stripping BOMs, carriage returns, NULs, surrounding
// whitespace, and blank lines.
func ParseListOutput(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	text := strings.TrimPrefix(decodeListBytes(raw), "\uFEFF")

	var distros []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.Trim(line, "\r\x00 \t")
		if line != "" {
			distros = append(distros, line)
		}
	}
	return distros
}

func decodeListBytes(raw []byte) string {
	switch {
	case len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE:
		return decodeUTF16LE(raw[2:])
	case len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF:
		return string(raw[3:])
	case bytes.IndexByte(raw, 0) >= 0:
		return decodeUTF16LE(raw)
	default:
		return string(raw)
	}
}

// FindExe locates the wsl.exe executable. On Windows it first checks
// %SystemRoot%\System32\wsl.exe before falling back to lookPath("wsl.exe") and
// lookPath("wsl"). When lookPath is nil, exec.LookPath is used.
func FindExe(lookPath func(string) (string, error)) (string, error) {
	if currentGOOS() == "windows" {
		sysRoot := os.Getenv("SystemRoot")
		if sysRoot == "" {
			sysRoot = os.Getenv("WINDIR")
		}
		if sysRoot != "" {
			candidate := filepath.Join(sysRoot, "System32", "wsl.exe")
			if fileExists(candidate) {
				return candidate, nil
			}
		}
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	for _, name := range []string{"wsl.exe", "wsl"} {
		if p, err := lookPath(name); err == nil && p != "" {
			return p, nil
		}
	}
	return "", fmt.Errorf("wsl.exe not found: %w", exec.ErrNotFound)
}

// ListDistros discovers installed WSL distributions by running
// "wsl.exe --list --quiet" with WSL_UTF8=1 and parsing the output.
func ListDistros(ctx context.Context) ([]string, error) {
	exe, err := FindExe(nil)
	if err != nil {
		return nil, err
	}
	env := setEnvVar(os.Environ(), "WSL_UTF8", "1")
	out, err := listRunner(ctx, exe, []string{"--list", "--quiet"}, env)
	if err != nil {
		return nil, fmt.Errorf("wsl --list --quiet: %w", err)
	}
	return ParseListOutput(out), nil
}

// MergeWSLENV returns a copy of env with entries appended to WSLENV (looked up
// case-insensitively) without duplicating variable names (compared
// case-insensitively before any "/flags" suffix).
func MergeWSLENV(env []string, entries ...string) []string {
	out := make([]string, 0, len(env)+1)
	seen := make(map[string]bool)
	var tokens []string
	wslIdx := -1

	for _, item := range env {
		k, v, ok := strings.Cut(item, "=")
		if !ok || !strings.EqualFold(k, "WSLENV") {
			out = append(out, item)
			continue
		}
		if wslIdx == -1 {
			wslIdx = len(out)
			out = append(out, "")
		}
		tokens = appendWSLENVTokens(tokens, seen, strings.Split(v, ":")...)
	}

	tokens = appendWSLENVTokens(tokens, seen, entries...)
	if len(tokens) == 0 {
		if wslIdx >= 0 {
			return slices.Delete(out, wslIdx, wslIdx+1)
		}
		return out
	}

	joined := "WSLENV=" + strings.Join(tokens, ":")
	if wslIdx >= 0 {
		out[wslIdx] = joined
		return out
	}
	return append(out, joined)
}

func appendWSLENVTokens(tokens []string, seen map[string]bool, raw ...string) []string {
	for _, entry := range raw {
		entry = strings.TrimSpace(entry)
		name := wslenvVarName(entry)
		if name == "" {
			continue
		}
		upper := strings.ToUpper(name)
		if !seen[upper] {
			seen[upper] = true
			tokens = append(tokens, entry)
		}
	}
	return tokens
}

// ScrubWSLENV returns a copy of env with any WSLENV entry whose variable name
// (before any "/flags" suffix) matches any glob in patterns (case-insensitively
// via path.Match) removed. If WSLENV becomes empty, the WSLENV= entry is
// dropped entirely.
func ScrubWSLENV(env, patterns []string) []string {
	if len(patterns) == 0 {
		return slices.Clone(env)
	}
	upperPatterns := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if p != "" {
			upperPatterns = append(upperPatterns, strings.ToUpper(p))
		}
	}
	if len(upperPatterns) == 0 {
		return slices.Clone(env)
	}

	out := make([]string, 0, len(env))
	for _, item := range env {
		k, v, ok := strings.Cut(item, "=")
		if !ok || !strings.EqualFold(k, "WSLENV") {
			out = append(out, item)
			continue
		}
		var kept []string
		for _, tok := range strings.Split(v, ":") {
			tok = strings.TrimSpace(tok)
			name := wslenvVarName(tok)
			if name == "" {
				continue
			}
			if matchesAnyPattern(strings.ToUpper(name), upperPatterns) {
				continue
			}
			kept = append(kept, tok)
		}
		if len(kept) > 0 {
			out = append(out, k+"="+strings.Join(kept, ":"))
		}
	}
	return out
}

func isASCIILetter(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

func decodeUTF16LE(raw []byte) string {
	n := len(raw) / 2
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.LittleEndian.Uint16(raw[2*i : 2*i+2])
	}
	return string(utf16.Decode(u16))
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func runListCommand(ctx context.Context, exe string, args, env []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = env
	return cmd.Output()
}

func setEnvVar(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, item := range env {
		if k, _, ok := strings.Cut(item, "="); ok && strings.EqualFold(k, key) {
			if !replaced {
				out = append(out, key+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, item)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}

func wslenvVarName(entry string) string {
	if entry == "" {
		return ""
	}
	name, _, _ := strings.Cut(entry, "/")
	return strings.TrimSpace(name)
}

func matchesAnyPattern(upperName string, upperPatterns []string) bool {
	for _, pat := range upperPatterns {
		if matched, err := path.Match(pat, upperName); err == nil && matched {
			return true
		}
	}
	return false
}
