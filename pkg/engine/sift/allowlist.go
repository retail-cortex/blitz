// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package sift

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
)

// immutableDenyGlobs are never writable by any SIFT candidate regardless of
// mode or allow_paths (Implements: SIFT-11).
var immutableDenyGlobs = []string{
	".git/**",
	".blitz/**",
	".agents/specs/**",
	".agents/.ledger/**",
}

// harnessDenyGlobs block tampering with eval suites in Harness/Prompt Mode.
var harnessDenyGlobs = []string{
	".agents/evals/**",
}

// ValidatePatchPaths verifies that every changed path is relative, inside the
// workspace, allowed by allowGlobs, not matched by any immutable/mode deny
// glob, and does not collide with built-in agent names (Implements: SIFT-11).
func ValidatePatchPaths(mode string, changed, allowGlobs, denyGlobs []string, isBuiltinAgent func(string) bool) error {
	if len(changed) == 0 {
		return fmt.Errorf("sift: candidate produced no file changes")
	}
	for _, raw := range changed {
		clean, err := cleanRelPath(raw)
		if err != nil {
			return err
		}
		if matchesAnyGlob(clean, immutableDenyGlobs) || matchesAnyGlob(clean, denyGlobs) {
			return fmt.Errorf("sift: path %q is in immutable deny-list", clean)
		}
		if mode != ModeCode && matchesAnyGlob(clean, harnessDenyGlobs) {
			return fmt.Errorf("sift: path %q cannot be modified in harness mode", clean)
		}
		if mode != ModeCode && isBuiltinAgent != nil && strings.HasPrefix(clean, ".agents/agents/") && strings.HasSuffix(clean, ".md") {
			name := strings.TrimSuffix(path.Base(clean), ".md")
			if isBuiltinAgent(name) {
				return fmt.Errorf("sift: %q collides with built-in agent %q; steer it via .agents/rules/ or .agents/AGENTS.md instead", clean, name)
			}
		}
		if len(allowGlobs) > 0 && !matchesAnyGlob(clean, allowGlobs) {
			return fmt.Errorf("sift: path %q is outside allow_paths", clean)
		}
	}
	return nil
}

func cleanRelPath(raw string) (string, error) {
	s := filepath.ToSlash(strings.TrimSpace(raw))
	if s == "" {
		return "", fmt.Errorf("sift: empty patch path")
	}
	if strings.HasPrefix(s, "/") || filepath.IsAbs(raw) {
		return "", fmt.Errorf("sift: absolute path %q is forbidden", raw)
	}
	clean := path.Clean(s)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("sift: path traversal %q is forbidden", raw)
	}
	return clean, nil
}

func matchesAnyGlob(rel string, globs []string) bool {
	for _, g := range globs {
		g = path.Clean(filepath.ToSlash(strings.TrimSpace(g)))
		if g == "" || g == "." {
			continue
		}
		if matchGlob(g, rel) {
			return true
		}
	}
	return false
}

// matchGlob matches slash-separated paths supporting "**" across segments.
func matchGlob(pattern, name string) bool {
	return matchSegments(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegments(pat, seg []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			// Collapse consecutive **
			for len(pat) > 1 && pat[1] == "**" {
				pat = pat[1:]
			}
			if len(pat) == 1 {
				return true
			}
			for i := 0; i <= len(seg); i++ {
				if matchSegments(pat[1:], seg[i:]) {
					return true
				}
			}
			return false
		}
		if len(seg) == 0 {
			return false
		}
		ok, err := path.Match(pat[0], seg[0])
		if err != nil || !ok {
			return false
		}
		pat = pat[1:]
		seg = seg[1:]
	}
	return len(seg) == 0
}
