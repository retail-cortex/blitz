// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"strings"

	"github.com/aymanbagabas/go-udiff"
)

// unifiedDiff renders a unified diff of a file change ("" when unchanged).
func unifiedDiff(path, before, after string) string {
	if before == after {
		return ""
	}
	oldName, newName := "a/"+path, "b/"+path
	if before == "" {
		oldName = "/dev/null"
	}
	if after == "" {
		newName = "/dev/null"
	}
	return udiff.Unified(oldName, newName, before, after)
}

// diffStats counts added and removed lines in one file's unified diff.
// The --- and +++ lines before the first hunk are its header; in a hunk
// they are lines (a removed "-- comment", an added "++x").
func diffStats(diff string) (added, removed int) {
	inHunk := false
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case !inHunk:
		case strings.HasPrefix(line, "+"):
			added++
		case strings.HasPrefix(line, "-"):
			removed++
		}
	}
	return added, removed
}
