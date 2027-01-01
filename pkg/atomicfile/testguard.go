// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// AllowRealConfigWriteEnv is the opt-in escape hatch allowing a test to write
// inside the process's real startup user configuration directories when set to "1".
const AllowRealConfigWriteEnv = "BLITZ_ALLOW_REAL_CONFIG_WRITE_IN_TESTS"

const defaultHomeGuardHint = "isolate HOME and USERPROFILE (or pass an explicit temp config dir)"

var (
	realHomeBlitzDir  string
	realHomeBlitzDirs []string
	evalSymlinks      = filepath.EvalSymlinks
	readlink          = os.Readlink
)

func init() {
	var primaryHome string
	if home, err := os.UserHomeDir(); err == nil {
		primaryHome = home
	}
	realHomeBlitzDir, realHomeBlitzDirs = collectHomeBlitzDirs(primaryHome, os.Getenv)
}

func collectHomeBlitzDirs(primaryHome string, getenv func(string) string) (string, []string) {
	var primary string
	var candidates []string
	if strings.TrimSpace(primaryHome) != "" {
		primary = ResolveGuardPath(filepath.Join(primaryHome, ".blitz"))
		if primary != "" {
			candidates = append(candidates, primary)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE"} {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			candidates = append(candidates, filepath.Join(v, ".blitz"))
		}
	}
	return primary, uniqueResolvedGuardDirs(candidates, runtime.GOOS == "windows")
}

// UniqueResolvedGuardDirs resolves each non-empty candidate directory with
// ResolveGuardPath and returns the distinct resolved paths in first-seen order
// (comparing case-insensitively on Windows).
func UniqueResolvedGuardDirs(candidates []string) []string {
	return uniqueResolvedGuardDirs(candidates, runtime.GOOS == "windows")
}

func uniqueResolvedGuardDirs(candidates []string, caseInsensitive bool) []string {
	var out []string
	for _, c := range candidates {
		resolved := ResolveGuardPath(c)
		if resolved == "" {
			continue
		}
		dup := false
		for _, existing := range out {
			if sameGuardPath(existing, resolved, caseInsensitive) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, resolved)
		}
	}
	return out
}

func sameGuardPath(a, b string, caseInsensitive bool) bool {
	if caseInsensitive {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// RealHomeBlitzDir returns the canonical ~/.blitz directory captured at process
// startup before any test mutates HOME or USERPROFILE.
func RealHomeBlitzDir() string {
	return realHomeBlitzDir
}

// GuardTestWrite refuses writes to any startup real ~/.blitz directory
// (captured from os.UserHomeDir(), HOME, and USERPROFILE) during go test unless
// BLITZ_ALLOW_REAL_CONFIG_WRITE_IN_TESTS=1 is set.
func GuardTestWrite(path string) error {
	return GuardTestWriteDirs(path, realHomeBlitzDirs, defaultHomeGuardHint)
}

// GuardTestWriteDir refuses writes to path during go test when path resolves
// equal to or inside resolvedProtectedDir, unless
// BLITZ_ALLOW_REAL_CONFIG_WRITE_IN_TESTS=1 is set.
func GuardTestWriteDir(path, resolvedProtectedDir, hint string) error {
	if resolvedProtectedDir == "" {
		return nil
	}
	return GuardTestWriteDirs(path, []string{resolvedProtectedDir}, hint)
}

// GuardTestWriteDirs refuses writes to path during go test when path resolves
// equal to or inside any directory in resolvedProtectedDirs, unless
// BLITZ_ALLOW_REAL_CONFIG_WRITE_IN_TESTS=1 is set.
func GuardTestWriteDirs(path string, resolvedProtectedDirs []string, hint string) error {
	if !testing.Testing() || os.Getenv(AllowRealConfigWriteEnv) == "1" {
		return nil
	}
	return checkProtectedPaths(path, resolvedProtectedDirs, runtime.GOOS == "windows", hint)
}

func checkProtectedPath(path, resolvedProtectedDir string, caseInsensitive bool, hint string) error {
	if resolvedProtectedDir == "" {
		return nil
	}
	return checkProtectedPaths(path, []string{resolvedProtectedDir}, caseInsensitive, hint)
}

func checkProtectedPaths(path string, resolvedProtectedDirs []string, caseInsensitive bool, hint string) error {
	if strings.TrimSpace(path) == "" || len(resolvedProtectedDirs) == 0 {
		return nil
	}
	resolved := ResolveGuardPath(path)
	for _, dir := range resolvedProtectedDirs {
		if dir != "" && IsSameOrWithinDir(resolved, dir, caseInsensitive) {
			return fmt.Errorf("refusing to write real user config %s during test; %s", path, hint)
		}
	}
	return nil
}

// ResolveGuardPath returns an absolute, cleaned path with symlinks resolved on
// the deepest existing ancestor (following dangling symlinks up to a bounded
// hop limit) and Windows extended-length prefixes stripped.
func ResolveGuardPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	cur := filepath.Clean(path)
	if abs, err := filepath.Abs(cur); err == nil {
		cur = abs
	}
	var tail []string
	hops := 0
	for {
		if resolved, err := evalSymlinks(cur); err == nil {
			return stripWindowsExtendedPrefix(joinTail(resolved, tail))
		}
		if hops < 16 {
			if target, err := readlink(cur); err == nil {
				if !filepath.IsAbs(target) {
					target = filepath.Join(filepath.Dir(cur), target)
				}
				cur = filepath.Clean(target)
				hops++
				continue
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return stripWindowsExtendedPrefix(joinTail(cur, tail))
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func joinTail(base string, tail []string) string {
	out := base
	for i := len(tail) - 1; i >= 0; i-- {
		out = filepath.Join(out, tail[i])
	}
	return filepath.Clean(out)
}

func stripWindowsExtendedPrefix(p string) string {
	if len(p) >= 8 && strings.EqualFold(p[:8], `\\?\UNC\`) {
		return `\\` + p[8:]
	}
	if len(p) >= 6 && strings.HasPrefix(p, `\\?\`) && p[5] == ':' {
		return p[4:]
	}
	return p
}

// IsSameOrWithinDir reports whether resolvedPath is equal to or nested inside
// resolvedProtectedDir.
func IsSameOrWithinDir(resolvedPath, resolvedProtectedDir string, caseInsensitive bool) bool {
	target := stripWindowsExtendedPrefix(filepath.Clean(resolvedPath))
	protected := stripWindowsExtendedPrefix(filepath.Clean(resolvedProtectedDir))
	if target == "" || target == "." || protected == "" || protected == "." {
		return false
	}
	if caseInsensitive {
		target = strings.ToLower(target)
		protected = strings.ToLower(protected)
	}
	if target == protected {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(protected, sep) {
		protected += sep
	}
	return strings.HasPrefix(target, protected)
}
