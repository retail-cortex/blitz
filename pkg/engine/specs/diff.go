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

package specs

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// hunkHeaderRE parses unified diff hunk headers: @@ -oldStart[,oldCount] +newStart[,newCount] @@
var hunkHeaderRE = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// DiffIndex maps workspace-relative slash-separated file paths from a unified
// git diff to their valid 1-based right-side (new-file) hunk line numbers, so
// PR steward findings can be accurately diff-anchored (Implements: STWD-01).
type DiffIndex struct {
	files      map[string]bool
	rightLines map[string]map[int]bool
	addedLines map[string]map[int]bool
}

// ParseUnifiedDiff parses standard unified git diff output into a DiffIndex
// (Implements: STWD-01).
func ParseUnifiedDiff(diff string) DiffIndex {
	idx := DiffIndex{
		files:      map[string]bool{},
		rightLines: map[string]map[int]bool{},
		addedLines: map[string]map[int]bool{},
	}
	if strings.TrimSpace(diff) == "" {
		return idx
	}

	curFile := ""
	inHunk := false
	rightLine := 0

	for raw := range strings.SplitSeq(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(raw, "diff --git "):
			inHunk = false
			curFile = parseDiffGitPath(raw)
			if curFile != "" {
				idx.files[curFile] = true
			}
		case strings.HasPrefix(raw, "+++ "):
			inHunk = false
			p := parseDiffHeaderPath(strings.TrimPrefix(raw, "+++ "), "b/")
			if p == "" {
				// Deleted file (+++ /dev/null): keep it in files if seen via diff --git,
				// but do not record right-side lines for it.
				curFile = ""
			} else {
				curFile = p
				idx.files[curFile] = true
			}
		case strings.HasPrefix(raw, "--- "):
			inHunk = false
		case strings.HasPrefix(raw, "@@ "):
			if curFile == "" {
				inHunk = false
				continue
			}
			m := hunkHeaderRE.FindStringSubmatch(raw)
			if m == nil {
				inHunk = false
				continue
			}
			start, err := strconv.Atoi(m[1])
			if err != nil || start <= 0 {
				inHunk = false
				continue
			}
			rightLine = start
			inHunk = true
		case !inHunk || curFile == "":
			continue
		case strings.HasPrefix(raw, "+"):
			idx.recordLine(curFile, rightLine, true)
			rightLine++
		case strings.HasPrefix(raw, " "):
			idx.recordLine(curFile, rightLine, false)
			rightLine++
		case strings.HasPrefix(raw, "-"), strings.HasPrefix(raw, `\`):
			// Removed line or "\ No newline at end of file": right-side line does not advance.
		default:
			inHunk = false
		}
	}
	return idx
}

func (d *DiffIndex) recordLine(file string, line int, added bool) {
	if d.rightLines[file] == nil {
		d.rightLines[file] = map[int]bool{}
	}
	d.rightLines[file][line] = true
	if added {
		if d.addedLines[file] == nil {
			d.addedLines[file] = map[int]bool{}
		}
		d.addedLines[file][line] = true
	}
}

// Files returns the sorted workspace-relative paths touched by the diff.
func (d DiffIndex) Files() []string {
	if len(d.files) == 0 {
		return nil
	}
	out := make([]string, 0, len(d.files))
	for f := range d.files {
		out = append(out, f)
	}
	slices.Sort(out)
	return out
}

// HasFile reports whether path p appears anywhere in the diff.
func (d DiffIndex) HasFile(p string) bool {
	return d.files[normalizeDiffPath(p)]
}

// HasLine reports whether path p and 1-based right-side line appear inside a
// hunk of the diff (valid target for a GitHub PR inline review comment).
func (d DiffIndex) HasLine(p string, line int) bool {
	if line <= 0 {
		return false
	}
	return d.rightLines[normalizeDiffPath(p)][line]
}

// FirstAddedLine returns the smallest 1-based added line number for p, falling
// back to the smallest right-side hunk line number if p has no added lines, or
// 0 when p has no right-side hunk lines.
func (d DiffIndex) FirstAddedLine(p string) int {
	key := normalizeDiffPath(p)
	if n := minMapKey(d.addedLines[key]); n > 0 {
		return n
	}
	return minMapKey(d.rightLines[key])
}

// FormatNumberedDiff annotates unified diff hunks with explicit 1-based
// right-side line numbers ("L42: +...") so a review model can cite accurate
// diff-anchored lines, bounded to maxBytes (Implements: STWD-01).
func FormatNumberedDiff(diff string, maxBytes int) string {
	if strings.TrimSpace(diff) == "" {
		return ""
	}
	var b strings.Builder
	curFile := ""
	inHunk := false
	rightLine := 0

	const truncNotice = "\n… (diff truncated)\n"
	limit := maxBytes
	if limit > 0 && limit > len(truncNotice) {
		limit -= len(truncNotice)
	}

	writeLine := func(s string) bool {
		if maxBytes > 0 && b.Len()+len(s)+1 > limit {
			b.WriteString(truncNotice)
			return false
		}
		b.WriteString(s)
		b.WriteByte('\n')
		return true
	}

	for raw := range strings.SplitSeq(strings.ReplaceAll(diff, "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(raw, "diff --git "):
			inHunk = false
			curFile = parseDiffGitPath(raw)
			if !writeLine(raw) {
				return b.String()
			}
		case strings.HasPrefix(raw, "+++ "):
			inHunk = false
			curFile = parseDiffHeaderPath(strings.TrimPrefix(raw, "+++ "), "b/")
			if !writeLine(raw) {
				return b.String()
			}
		case strings.HasPrefix(raw, "--- "):
			inHunk = false
			if !writeLine(raw) {
				return b.String()
			}
		case strings.HasPrefix(raw, "@@ "):
			if curFile != "" {
				if m := hunkHeaderRE.FindStringSubmatch(raw); m != nil {
					if start, err := strconv.Atoi(m[1]); err == nil && start > 0 {
						rightLine = start
						inHunk = true
					}
				}
			}
			if !writeLine(raw) {
				return b.String()
			}
		case inHunk && (strings.HasPrefix(raw, "+") || strings.HasPrefix(raw, " ")):
			line := fmt.Sprintf("L%d: %s", rightLine, raw)
			rightLine++
			if !writeLine(line) {
				return b.String()
			}
		case inHunk && (strings.HasPrefix(raw, "-") || strings.HasPrefix(raw, `\`)):
			if !writeLine(raw) {
				return b.String()
			}
		default:
			if strings.HasPrefix(raw, "Binary files ") || strings.HasPrefix(raw, "rename ") {
				if !writeLine(raw) {
					return b.String()
				}
			}
		}
	}
	return b.String()
}

func parseDiffGitPath(line string) string {
	rest := strings.TrimPrefix(line, "diff --git ")
	// Typical form: "a/path b/path" or quoted "\"a/p 1\" \"b/p 1\"".
	idx := strings.LastIndex(rest, " b/")
	if idx >= 0 {
		return parseDiffHeaderPath(rest[idx+1:], "b/")
	}
	idx = strings.LastIndex(rest, ` "b/`)
	if idx >= 0 {
		return parseDiffHeaderPath(rest[idx+1:], "b/")
	}
	return ""
}

func parseDiffHeaderPath(raw, prefix string) string {
	// Strip optional tab timestamp suffix.
	if p, _, ok := strings.Cut(raw, "\t"); ok {
		raw = p
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "/dev/null" {
		return ""
	}
	if strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) {
		if u, err := strconv.Unquote(raw); err == nil {
			raw = u
		}
	}
	raw = strings.TrimPrefix(raw, prefix)
	return normalizeDiffPath(raw)
}

func normalizeDiffPath(p string) string {
	p = strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
	p = strings.TrimPrefix(p, "./")
	if p == "" || p == "." {
		return ""
	}
	return path.Clean(p)
}

func minMapKey(m map[int]bool) int {
	best := 0
	for k := range m {
		if k > 0 && (best == 0 || k < best) {
			best = k
		}
	}
	return best
}
