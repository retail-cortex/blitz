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
// mode or allow_paths (Implements: SIFT-11, SIFTA-03, SIFTA-06).
var immutableDenyGlobs = []string{
	".git/**",
	".blitz/**",
	".agents/specs/**",
	".agents/.ledger/**",
	".env",
	".env.*",
	"**/.env",
	"**/.env.*",
	"**/.env.toml",
	"**/*.pem",
	"**/*.key",
	"**/*.p12",
	"**/*.pfx",
	"**/*.jks",
	"**/*.keystore",
	"**/*.keychain",
	"**/*.keychain-db",
	"**/*credentials*.json",
	"**/*secret*.json",
	"**/*secrets*.toml",
	"**/*secrets*.yaml",
	"**/*secrets*.yml",
	"**/id_rsa",
	"**/id_ed25519",
	"**/id_ecdsa",
}

// harnessDenyGlobs block tampering with eval suites and skill scenarios in
// standard Harness/Prompt Mode (anti-reward-hacking invariant; Implements: SIFT-11, SIFTA-02).
var harnessDenyGlobs = []string{
	".agents/evals/**",
	".agents/skills/**/scenarios/**",
}

// metaEvalOnlyGlobs define the ONLY paths editable in opt-in ModeMetaEval,
// enforcing the anti-reward-hacking invariant that meta-eval runs can never
// modify the agent, skill, or code under test (Implements: SIFTA-02).
var metaEvalOnlyGlobs = []string{
	".agents/evals/*.md",
	".agents/skills/*/scenarios/*.md",
}

const gitModeSymlink = "120000"

// ValidatePatchPaths verifies that every changed path is relative, inside the
// workspace, allowed by allowGlobs, not matched by any immutable/mode deny
// glob, respects the ModeMetaEval anti-reward-hacking boundary, and does not
// collide with built-in agent names (Implements: SIFT-11, SIFTA-01, SIFTA-02, SIFTA-03, SIFTA-06).
func ValidatePatchPaths(mode string, changed, allowGlobs, denyGlobs []string, isBuiltinAgent func(string) bool) error {
	if len(changed) == 0 {
		return fmt.Errorf("sift: candidate produced no file changes")
	}
	for _, raw := range changed {
		if err := validateSinglePatchPath(mode, raw, allowGlobs, denyGlobs, isBuiltinAgent); err != nil {
			return err
		}
	}
	return nil
}

func validateSinglePatchPath(mode, raw string, allowGlobs, denyGlobs []string, isBuiltinAgent func(string) bool) error {
	clean, err := cleanRelPath(raw)
	if err != nil {
		return err
	}
	if matchesAnyGlob(clean, immutableDenyGlobs) || matchesAnyGlob(clean, denyGlobs) {
		return fmt.Errorf("sift: path %q is in immutable deny-list", clean)
	}
	switch mode {
	case ModeMetaEval:
		// Anti-reward-hacking invariant (SIFTA-02): ModeMetaEval may ONLY modify
		// .agents/evals/*.md or .agents/skills/*/scenarios/*.md, never the
		// agent, skill, rule, or code under test.
		if !matchesAnyGlob(clean, metaEvalOnlyGlobs) {
			return fmt.Errorf("sift: path %q cannot be modified in meta_eval mode", clean)
		}
	case ModeCode:
		// Code mode relies on immutableDenyGlobs + explicit allowGlobs.
	default:
		// Standard harness mode denies .agents/evals/** and scenarios/** (SIFTA-02).
		if matchesAnyGlob(clean, harnessDenyGlobs) {
			return fmt.Errorf("sift: path %q cannot be modified in harness mode", clean)
		}
	}
	if err := checkBuiltinAgentCollision(mode, clean, isBuiltinAgent); err != nil {
		return err
	}
	if len(allowGlobs) > 0 && !matchesAnyGlob(clean, allowGlobs) {
		return fmt.Errorf("sift: path %q is outside allow_paths", clean)
	}
	return nil
}

func checkBuiltinAgentCollision(mode, clean string, isBuiltinAgent func(string) bool) error {
	if mode == ModeCode || isBuiltinAgent == nil {
		return nil
	}
	if !strings.HasPrefix(clean, ".agents/agents/") || !strings.HasSuffix(clean, ".md") {
		return nil
	}
	name := strings.TrimSuffix(path.Base(clean), ".md")
	if isBuiltinAgent(name) {
		return fmt.Errorf("sift: %q collides with built-in agent %q; steer it via .agents/rules/ or .agents/AGENTS.md instead", clean, name)
	}
	return nil
}

// ValidateGitDiffRaw rejects any symlink entry (mode 120000) in the output of
// `git diff --raw` (Implements: SIFT-11).
func ValidateGitDiffRaw(raw string) error {
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, ":") {
			continue
		}
		meta, p, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(meta, ":"))
		if len(fields) >= 2 && (fields[0] == gitModeSymlink || fields[1] == gitModeSymlink) {
			return fmt.Errorf("sift: symlink %q (mode %s) is forbidden", strings.Trim(p, `"`), gitModeSymlink)
		}
	}
	return nil
}

// ValidateGitIndexEntries rejects any symlink entry (mode 120000) in the output
// of `git ls-files -s` (Implements: SIFT-11).
func ValidateGitIndexEntries(lsFilesOut string) error {
	for line := range strings.SplitSeq(lsFilesOut, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		meta, p, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) >= 1 && fields[0] == gitModeSymlink {
			return fmt.Errorf("sift: symlink %q (mode %s) is forbidden", strings.Trim(p, `"`), gitModeSymlink)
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
