// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeWorkspaceFile(t *testing.T, root, rel, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, []byte(content), 0o644))
}

// TestCatalogAndLookup verifies all 9 supported tools are registered in the
// catalog, returned defensively, and retrievable via LookupTool (Implements: ENV-01, ENV-03).
func TestCatalogAndLookup(t *testing.T) {
	t.Parallel()
	cat := Catalog()
	require.Len(t, cat, 9)

	wantIDs := []ToolID{
		ToolGopls,
		ToolNode,
		ToolPnpm,
		ToolTypeScriptLS,
		ToolTypeScript,
		ToolPyright,
		ToolRustAnalyzer,
		ToolRLanguageServer,
		ToolStarpls,
	}
	gotIDs := make([]ToolID, 0, len(cat))
	for _, spec := range cat {
		gotIDs = append(gotIDs, spec.ID)
		assert.NotEmpty(t, spec.DisplayName)
		assert.NotEmpty(t, spec.Language)
		assert.NotEmpty(t, spec.BinaryName)
		assert.NotEmpty(t, spec.DefaultInstallHint)
		assert.True(t, spec.SandboxInstallable)

		found, ok := LookupTool(string(spec.ID))
		require.True(t, ok)
		assert.Equal(t, spec, found)
	}
	assert.Equal(t, wantIDs, gotIDs)

	// Mutating returned slice must not affect subsequent Catalog() calls.
	cat[0].DisplayName = "mutated"
	fresh := Catalog()
	assert.NotEqual(t, "mutated", fresh[0].DisplayName)

	_, ok := LookupTool("does-not-exist")
	assert.False(t, ok)
}

// TestToolSpecInstallHint verifies platform-specific install hints on Windows
// (double-quoted Rscript, blitz env install, winget) and Unix defaults
// (Implements: ENV-01, ENV-03).
func TestToolSpecInstallHint(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		id       ToolID
		goos     string
		wantSub  string
		wantNot  string
		wantSame bool
	}{
		{
			name:    "windows r-languageserver uses double quotes",
			id:      ToolRLanguageServer,
			goos:    "windows",
			wantSub: `Rscript -e "install.packages(\"languageserver\", repos=\"https://cloud.r-project.org\")"`,
			wantNot: "'",
		},
		{
			name:    "windows node suggests sandbox or winget",
			id:      ToolNode,
			goos:    "windows",
			wantSub: "winget install OpenJS.NodeJS",
		},
		{
			name:    "windows pyright suggests sandbox npm or winget",
			id:      ToolPyright,
			goos:    "windows",
			wantSub: "winget install Microsoft.Pyright",
		},
		{
			name:    "windows typescript-language-server suggests sandbox or npm",
			id:      ToolTypeScriptLS,
			goos:    "windows",
			wantSub: "blitz env install typescript-language-server",
		},
		{
			name:    "windows typescript suggests sandbox or npm",
			id:      ToolTypeScript,
			goos:    "windows",
			wantSub: "blitz env install typescript (or npm install -g typescript)",
		},
		{
			name:     "linux typescript keeps default hint",
			id:       ToolTypeScript,
			goos:     "linux",
			wantSame: true,
		},
		{
			name:    "windows pnpm suggests sandbox npm or winget",
			id:      ToolPnpm,
			goos:    "windows",
			wantSub: "winget install pnpm.pnpm",
		},
		{
			name:    "windows starpls suggests blitz env install",
			id:      ToolStarpls,
			goos:    "windows",
			wantSub: "blitz env install starpls",
		},
		{
			name:     "windows gopls keeps default go install",
			id:       ToolGopls,
			goos:     "windows",
			wantSame: true,
		},
		{
			name:     "linux r-languageserver keeps default hint",
			id:       ToolRLanguageServer,
			goos:     "linux",
			wantSame: true,
		},
		{
			name:     "darwin node keeps default hint",
			id:       ToolNode,
			goos:     "darwin",
			wantSame: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec, ok := LookupTool(string(tc.id))
			require.True(t, ok)
			got := spec.InstallHint(tc.goos)
			assert.NotEmpty(t, got)
			if tc.wantSame {
				assert.Equal(t, spec.DefaultInstallHint, got)
				return
			}
			assert.Contains(t, got, tc.wantSub)
			if tc.wantNot != "" {
				assert.NotContains(t, got, tc.wantNot)
			}
		})
	}

	rSpec, ok := LookupTool(string(ToolRLanguageServer))
	require.True(t, ok)
	assert.Equal(t, rSpec.InstallHint(runtime.GOOS), rSpec.InstallHint(""))
}

// TestDetectWorkspaceManifestsAndExtensions verifies manifest-based and shallow
// walk language detection across all 9 tools (Implements: ENV-01, ENV-03).
func TestDetectWorkspaceManifestsAndExtensions(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  map[string]bool
	}{
		{
			name: "empty workspace",
			want: map[string]bool{},
		},
		{
			name:  "go.mod detects gopls",
			files: map[string]string{"go.mod": "module example.com/app\n\ngo 1.23\n"},
			want:  map[string]bool{"gopls": true},
		},
		{
			name:  "go.work detects gopls",
			files: map[string]string{"go.work": "go 1.23\n"},
			want:  map[string]bool{"gopls": true},
		},
		{
			name:  "package.json alone detects node",
			files: map[string]string{"package.json": `{"name":"app"}`},
			want:  map[string]bool{"node": true},
		},
		{
			name: "package.json with typescript devDependency detects node, typescript, and typescript-language-server",
			files: map[string]string{
				"package.json": `{"name":"app","devDependencies":{"typescript":"^5.8.3"}}`,
			},
			want: map[string]bool{
				"node":                       true,
				"typescript":                 true,
				"typescript-language-server": true,
			},
		},
		{
			name: "nested package.json with typescript peerDependency detects typescript and typescript-language-server",
			files: map[string]string{
				"apps/desktop/web/package.json": `{"name":"web","peerDependencies":{"typescript":">=5.8.0"}}`,
			},
			want: map[string]bool{
				"typescript":                 true,
				"typescript-language-server": true,
			},
		},
		{
			name: "package.json with pnpm packageManager and tsconfig detects node, pnpm, typescript, typescript-language-server",
			files: map[string]string{
				"package.json":  `{"name":"app","packageManager":"pnpm@9.15.0"}`,
				"tsconfig.json": `{}`,
			},
			want: map[string]bool{
				"node":                       true,
				"pnpm":                       true,
				"typescript":                 true,
				"typescript-language-server": true,
			},
		},
		{
			name: "pnpm-lock.yaml and nested tsx file",
			files: map[string]string{
				"package.json":    `{"name":"app"}`,
				"pnpm-lock.yaml":  "lockfileVersion: '9.0'\n",
				"src/ui/Page.tsx": "export const Page = () => null;\n",
			},
			want: map[string]bool{
				"node":                       true,
				"pnpm":                       true,
				"typescript":                 true,
				"typescript-language-server": true,
			},
		},
		{
			name:  "malformed package.json still detects node without panicking",
			files: map[string]string{"package.json": "{not-json"},
			want:  map[string]bool{"node": true},
		},
		{
			name:  "pyproject.toml detects pyright",
			files: map[string]string{"pyproject.toml": "[project]\nname='demo'\n"},
			want:  map[string]bool{"pyright": true},
		},
		{
			name:  "requirements.txt detects pyright",
			files: map[string]string{"requirements.txt": "pytest\n"},
			want:  map[string]bool{"pyright": true},
		},
		{
			name:  "Cargo.toml detects rust-analyzer",
			files: map[string]string{"Cargo.toml": "[package]\nname='demo'\n"},
			want:  map[string]bool{"rust-analyzer": true},
		},
		{
			name:  "DESCRIPTION detects r-languageserver",
			files: map[string]string{"DESCRIPTION": "Package: demo\n"},
			want:  map[string]bool{"r-languageserver": true},
		},
		{
			name:  "renv.lock detects r-languageserver",
			files: map[string]string{"renv.lock": "{}"},
			want:  map[string]bool{"r-languageserver": true},
		},
		{
			name:  "Rproj detects r-languageserver",
			files: map[string]string{"analysis.Rproj": "Version: 1.0\n"},
			want:  map[string]bool{"r-languageserver": true},
		},
		{
			name:  "MODULE.bazel detects starpls",
			files: map[string]string{"MODULE.bazel": `module(name = "demo")`},
			want:  map[string]bool{"starpls": true},
		},
		{
			name:  "BUILD.bazel detects starpls",
			files: map[string]string{"BUILD.bazel": "# empty\n"},
			want:  map[string]bool{"starpls": true},
		},
		{
			name: "extensions detected up to depth 3",
			files: map[string]string{
				"a/b/c/main.go":  "package c\n",
				"a/b/c/app.ts":   "export {}\n",
				"a/b/c/mod.py":   "x = 1\n",
				"a/b/c/lib.rs":   "fn main() {}\n",
				"a/b/c/report.R": "x <- 1\n",
				"a/b/c/doc.Rmd":  "# doc\n",
				"a/b/c/defs.bzl": "x = 1\n",
				"a/b/c/lib.star": "x = 1\n",
			},
			want: map[string]bool{
				"gopls":                      true,
				"typescript":                 true,
				"typescript-language-server": true,
				"pyright":                    true,
				"rust-analyzer":              true,
				"r-languageserver":           true,
				"starpls":                    true,
			},
		},
		{
			name: "files deeper than max depth 3 are ignored",
			files: map[string]string{
				"d1/d2/d3/d4/deep.rs": "fn main() {}\n",
			},
			want: map[string]bool{},
		},
		{
			name: "skipped directories are ignored",
			files: map[string]string{
				".git/hook.py":           "print(1)\n",
				"node_modules/pkg/a.ts":  "export {}\n",
				"bazel-out/gen/foo.go":   "package gen\n",
				"bazel-bin/gen/bar.bzl":  "x = 1\n",
				"vendor/dep/dep.go":      "package dep\n",
				".blitz/scratch/note.rs": "fn main() {}\n",
			},
			want: map[string]bool{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for rel, content := range tc.files {
				writeWorkspaceFile(t, dir, rel, content)
			}
			got := DetectWorkspace(dir)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestDetectWorkspaceEdgeCases verifies empty/missing paths and the 500-entry
// shallow walk cap (Implements: ENV-01).
func TestDetectWorkspaceEdgeCases(t *testing.T) {
	t.Parallel()
	assert.Empty(t, DetectWorkspace(""))
	assert.Empty(t, DetectWorkspace(filepath.Join(t.TempDir(), "missing")))

	notDir := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(notDir, []byte("hi"), 0o644))
	assert.Empty(t, DetectWorkspace(notDir))

	// Create >500 unrelated files before zzz/late.rs to verify walk cap stops early.
	largeDir := t.TempDir()
	for i := range 520 {
		writeWorkspaceFile(t, largeDir, fmt.Sprintf("aaa/f%04d.txt", i), "x")
	}
	writeWorkspaceFile(t, largeDir, "zzz/late.rs", "fn main() {}\n")
	got := DetectWorkspace(largeDir)
	assert.False(t, got["rust-analyzer"], "walk should stop at 500 entries before zzz/late.rs")
}
