// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestScratchListAndNew covers `blitz scratch list` and `blitz scratch new`
// across workspace (-d and $PWD) and --global scopes, including auto-numbering
// (Implements: SCR-01, SCR-02, SCR-03, §5.2).
func TestScratchListAndNew(t *testing.T) {
	isolate(t)
	ws := t.TempDir()

	// Empty workspace and global lists print (none).
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"workspace_empty", []string{"scratch", "list", "-d", ws}},
		{"global_empty", []string{"scratch", "list", "--global"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runCLI(t, tc.args...)
			require.NoError(t, err)
			assert.Equal(t, "(none)", strings.TrimSpace(out))
		})
	}

	// Auto-numbering creates scratch.go then scratch_1.go in workspace, and
	// scratch.sql in global scope (SCR-01, SCR-02, SCR-03).
	for _, tc := range []struct {
		name     string
		args     []string
		wantBase string
	}{
		{"workspace_first_go", []string{"scratch", "new", "go", "-d", ws}, "scratch.go"},
		{"workspace_second_go", []string{"scratch", "new", "go", "-d", ws}, "scratch_1.go"},
		{"global_first_sql", []string{"scratch", "new", "sql", "--global"}, "scratch.sql"},
		{"global_second_sql", []string{"scratch", "new", "sql", "--global"}, "scratch_1.sql"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runCLI(t, tc.args...)
			require.NoError(t, err)
			p := strings.TrimSpace(out)
			assert.Equal(t, tc.wantBase, filepath.Base(p))
			assert.FileExists(t, p)
		})
	}

	// Defaulting to $PWD when -d is omitted.
	t.Run("pwd_default_list_and_new", func(t *testing.T) {
		t.Chdir(ws)
		out, err := runCLI(t, "scratch", "new", "json")
		require.NoError(t, err)
		assert.Equal(t, "scratch.json", filepath.Base(strings.TrimSpace(out)))

		listed, err := runCLI(t, "scratch", "list")
		require.NoError(t, err)
		assert.Contains(t, listed, "scratch.go")
		assert.Contains(t, listed, "scratch_1.go")
		assert.Contains(t, listed, "scratch.json")
		assert.Contains(t, listed, "json")
		assert.Contains(t, listed, "0 B")
		assert.NotContains(t, listed, "scratch.sql")
	})

	// Global list shows only global scratches.
	t.Run("global_list", func(t *testing.T) {
		listed, err := runCLI(t, "scratch", "list", "--global")
		require.NoError(t, err)
		assert.Contains(t, listed, "scratch.sql")
		assert.Contains(t, listed, "scratch_1.sql")
		assert.Contains(t, listed, "sql")
		assert.NotContains(t, listed, "scratch.go")
	})
}

// TestScratchNewEdit covers `blitz scratch new <ext> --edit` with mock EDITOR
// and VISUAL commands, ensuring edits persist on disk (Implements: SCR-01, SCR-03, §5.2).
func TestScratchNewEdit(t *testing.T) {
	isolate(t)
	ws := t.TempDir()

	for _, tc := range []struct {
		name        string
		visual      string
		editor      string
		args        []string
		wantContent string
	}{
		{
			name:        "workspace_with_editor",
			editor:      "printf 'package main\\n// edited\\n' >",
			args:        []string{"scratch", "new", "go", "--edit", "-d", ws},
			wantContent: "package main\n// edited\n",
		},
		{
			name:        "global_with_visual_precedence",
			visual:      "printf 'SELECT 1;\\n' >",
			editor:      "printf 'ignored' >",
			args:        []string{"scratch", "new", "sql", "--global", "--edit"},
			wantContent: "SELECT 1;\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("VISUAL", tc.visual)
			t.Setenv("EDITOR", tc.editor)

			out, err := runCLI(t, tc.args...)
			require.NoError(t, err)
			p := strings.TrimSpace(out)
			require.FileExists(t, p)

			got, err := os.ReadFile(p)
			require.NoError(t, err)
			assert.Equal(t, tc.wantContent, string(got))
		})
	}

	t.Run("editor_failure_returns_error", func(t *testing.T) {
		t.Setenv("VISUAL", "")
		t.Setenv("EDITOR", "false")
		_, err := runCLI(t, "scratch", "new", "txt", "--edit", "-d", ws)
		require.Error(t, err)
	})
}

// TestScratchPath covers `blitz scratch path <name>` for existing workspace and
// global scratches and verifies missing scratches return an error
// (Implements: SCR-01, SCR-02, §5.2).
func TestScratchPath(t *testing.T) {
	isolate(t)
	ws := t.TempDir()

	wsOut, err := runCLI(t, "scratch", "new", "md", "-d", ws)
	require.NoError(t, err)
	wsPath := strings.TrimSpace(wsOut)

	globalOut, err := runCLI(t, "scratch", "new", "yaml", "--global")
	require.NoError(t, err)
	globalPath := strings.TrimSpace(globalOut)

	for _, tc := range []struct {
		name     string
		args     []string
		wantPath string
	}{
		{"workspace_existing", []string{"scratch", "path", "scratch.md", "-d", ws}, wsPath},
		{"global_existing", []string{"scratch", "path", "scratch.yaml", "--global"}, globalPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runCLI(t, tc.args...)
			require.NoError(t, err)
			assert.Equal(t, tc.wantPath, strings.TrimSpace(out))
		})
	}

	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"workspace_missing", []string{"scratch", "path", "does-not-exist.md", "-d", ws}, "not found"},
		{"global_missing", []string{"scratch", "path", "does-not-exist.yaml", "--global"}, "not found"},
		{"cross_scope_not_found", []string{"scratch", "path", "scratch.yaml", "-d", ws}, "not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCLI(t, tc.args...)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestScratchInvalidArgs covers invalid arguments, invalid extensions, and
// invalid workspace paths (Implements: SCR-01, SCR-02, §5.2).
func TestScratchInvalidArgs(t *testing.T) {
	isolate(t)
	ws := t.TempDir()
	notDir := filepath.Join(ws, "plain-file.txt")
	require.NoError(t, os.WriteFile(notDir, []byte("hi"), 0o600))
	missingDir := filepath.Join(ws, "missing-dir")
	internalScratchWS, err := config.EnsureScratchWorkspace("")
	require.NoError(t, err)

	for _, tc := range []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"list_extra_arg", []string{"scratch", "list", "extra", "-d", ws}, "unknown command"},
		{"new_missing_ext", []string{"scratch", "new", "-d", ws}, "accepts 1 arg"},
		{"new_extra_args", []string{"scratch", "new", "go", "extra", "-d", ws}, "accepts 1 arg"},
		{"new_invalid_ext", []string{"scratch", "new", "../bad", "-d", ws}, "invalid scratch extension"},
		{"path_missing_name", []string{"scratch", "path", "-d", ws}, "accepts 1 arg"},
		{"path_extra_args", []string{"scratch", "path", "a.go", "b.go", "-d", ws}, "accepts 1 arg"},
		{"nonexistent_dir", []string{"scratch", "list", "-d", missingDir}, "not a valid directory"},
		{"file_as_dir", []string{"scratch", "new", "go", "-d", notDir}, "not a valid directory"},
		{"internal_scratch_workspace", []string{"scratch", "list", "-d", internalScratchWS}, "scratch-workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runCLI(t, tc.args...)
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestScratchConfigFlagAndCompletion covers custom -c config isolation,
// shell completion, editor fallback, and size formatting (Implements: SCR-01..SCR-03, §5.2).
func TestScratchConfigFlagAndCompletion(t *testing.T) {
	isolate(t)
	cfgDir := t.TempDir()
	ws := t.TempDir()

	out, err := runCLI(t, "-c", cfgDir, "scratch", "new", "py", "-d", ws)
	require.NoError(t, err)
	p := strings.TrimSpace(out)
	assert.True(t, strings.HasPrefix(p, cfgDir), "expected scratch under custom -c dir %q, got %q", cfgDir, p)
	assert.FileExists(t, p)

	assert.Contains(t, shellComplete(t, "scratch", "new", ""), "go")
	assert.Empty(t, shellComplete(t, "scratch", "new", "go", ""))
	assert.Contains(t, shellComplete(t, "-c", cfgDir, "-d", ws, "scratch", "path", ""), "scratch.py")
	assert.Empty(t, shellComplete(t, "-c", cfgDir, "-d", ws, "scratch", "path", "scratch.py", ""))

	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	assert.Equal(t, "vi", resolveScratchEditor())

	for _, tc := range []struct {
		bytes int64
		want  string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1536, "1.5 KB"},
		{2 * 1024 * 1024, "2.0 MB"},
	} {
		assert.Equal(t, tc.want, formatScratchSize(tc.bytes))
	}
}
