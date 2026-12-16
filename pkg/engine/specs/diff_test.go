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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Proves STWD-01: unified diff parsing tracks changed files and exact 1-based
// right-side hunk line numbers for diff-anchored PR review findings.
func TestParseUnifiedDiff(t *testing.T) {
	sample := strings.Join([]string{
		`diff --git a/pkg/foo.go b/pkg/foo.go`,
		`index 1111111..2222222 100644`,
		`--- a/pkg/foo.go`,
		`+++ b/pkg/foo.go`,
		`@@ -10,4 +10,5 @@ func Foo() {`,
		` 	x := 1`,
		`-	old := x`,
		`+	// STWD-01`,
		`+	next := x + 1`,
		` 	return next`,
		`diff --git a/added.txt b/added.txt`,
		`new file mode 100644`,
		`--- /dev/null`,
		`+++ b/added.txt`,
		`@@ -0,0 +1,2 @@`,
		`+line one`,
		`+line two`,
		`\ No newline at end of file`,
		`diff --git a/deleted.txt b/deleted.txt`,
		`deleted file mode 100644`,
		`--- a/deleted.txt`,
		`+++ /dev/null`,
		`@@ -1,2 +0,0 @@`,
		`-bye`,
		`-world`,
		`diff --git "a/dir/my file.md" "b/dir/my file.md"`,
		`--- "a/dir/my file.md"`,
		`+++ "b/dir/my file.md"`,
		`@@ -1 +1 @@`,
		`-old`,
		`+new`,
	}, "\n")

	idx := ParseUnifiedDiff(sample)

	assert.Equal(t, []string{"added.txt", "deleted.txt", "dir/my file.md", "pkg/foo.go"}, idx.Files())

	cases := []struct {
		name string
		path string
		line int
		want bool
	}{
		{name: "context line before change", path: "pkg/foo.go", line: 10, want: true},
		{name: "first added line", path: "pkg/foo.go", line: 11, want: true},
		{name: "second added line", path: "pkg/foo.go", line: 12, want: true},
		{name: "context line after change", path: "pkg/foo.go", line: 13, want: true},
		{name: "outside hunk before", path: "pkg/foo.go", line: 9, want: false},
		{name: "outside hunk after", path: "pkg/foo.go", line: 14, want: false},
		{name: "zero line", path: "pkg/foo.go", line: 0, want: false},
		{name: "normalized leading dot-slash", path: "./pkg/foo.go", line: 11, want: true},
		{name: "new file line 2", path: "added.txt", line: 2, want: true},
		{name: "deleted file has no right lines", path: "deleted.txt", line: 1, want: false},
		{name: "quoted path with space", path: "dir/my file.md", line: 1, want: true},
		{name: "unknown file", path: "other.go", line: 1, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, idx.HasLine(tc.path, tc.line))
		})
	}

	assert.True(t, idx.HasFile("deleted.txt"))
	assert.False(t, idx.HasFile("missing.txt"))
	assert.Equal(t, 11, idx.FirstAddedLine("pkg/foo.go"))
	assert.Equal(t, 1, idx.FirstAddedLine("added.txt"))
	assert.Equal(t, 0, idx.FirstAddedLine("deleted.txt"))
	assert.Empty(t, ParseUnifiedDiff("   \n").Files())
}

// Proves STWD-01: FormatNumberedDiff annotates right-side line numbers and
// enforces the maxBytes cap for Frontier diff critique prompts.
func TestFormatNumberedDiff(t *testing.T) {
	diff := strings.Join([]string{
		`diff --git a/a.go b/a.go`,
		`--- a/a.go`,
		`+++ b/a.go`,
		`@@ -5,3 +5,4 @@`,
		` ctx`,
		`-removed`,
		`+added1`,
		`+added2`,
		` after`,
	}, "\n")

	numbered := FormatNumberedDiff(diff, 4096)
	assert.Contains(t, numbered, "L5:  ctx\n")
	assert.Contains(t, numbered, "-removed\n")
	assert.Contains(t, numbered, "L6: +added1\n")
	assert.Contains(t, numbered, "L7: +added2\n")
	assert.Contains(t, numbered, "L8:  after\n")

	truncated := FormatNumberedDiff(diff, 70)
	assert.LessOrEqual(t, len(truncated), 80)
	assert.Contains(t, truncated, "diff truncated")
	assert.Empty(t, FormatNumberedDiff("", 100))

	// Edge cases: tab timestamps, binary/rename headers, malformed hunks, tiny caps.
	edgeDiff := strings.Join([]string{
		`diff --git a/bin.png b/bin.png`,
		`Binary files a/bin.png and b/bin.png differ`,
		`diff --git a/old.go b/new.go`,
		`rename from old.go`,
		`rename to new.go`,
		`--- a/old.go	2026-01-01`,
		`+++ b/new.go	2026-01-01`,
		`@@ invalid @@`,
		`@@ -0,0 +0,0 @@`,
		`@@ -1,1 +1,1 @@`,
		`-a`,
		`+b`,
	}, "\n")
	edgeIdx := ParseUnifiedDiff(edgeDiff)
	assert.True(t, edgeIdx.HasLine("new.go", 1))
	assert.Empty(t, parseDiffGitPath("diff --git weird"))
	assert.Empty(t, normalizeDiffPath("."))
	edgeNumbered := FormatNumberedDiff(edgeDiff, 4096)
	assert.Contains(t, edgeNumbered, "Binary files ")
	assert.Contains(t, edgeNumbered, "rename to new.go")
	assert.Contains(t, edgeNumbered, "L1: +b")
	for _, capBytes := range []int{15, 35, 50, 95, 115} {
		assert.Contains(t, FormatNumberedDiff(diff, capBytes), "diff truncated")
	}
}
