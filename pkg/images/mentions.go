// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package images

import (
	"regexp"
	"strings"
)

// mentionRE matches @path or @"path with spaces" at the start of the text or
// after whitespace (so e-mail addresses don't count).
var mentionRE = regexp.MustCompile(`(?:^|\s)@(?:"([^"]+)"|(\S+))`)

// Mentions returns the files an @path in a prompt attaches (pictures and
// PDFs), in order and without duplicates. Other @paths are left for the
// model.
func Mentions(prompt string) []string {
	var out []string
	for _, p := range MentionedPaths(prompt) {
		if IsAttachablePath(p) {
			out = append(out, p)
		}
	}
	return out
}

// MentionedPaths returns every @path in a prompt (images or not), in order
// and without duplicates; trailing punctuation isn't part of a bare path.
func MentionedPaths(prompt string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range mentionRE.FindAllStringSubmatch(prompt, -1) {
		p := m[1]
		if p == "" {
			p = strings.TrimRight(m[2], ".,;:!?)")
		}
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}
