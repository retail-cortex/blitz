// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package scratch

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestFixture(t *testing.T) (*Manager, string, string) {
	t.Helper()
	prefix := t.TempDir()
	ws := filepath.Join(t.TempDir(), "project")
	require.NoError(t, os.MkdirAll(ws, 0o755))
	return NewManager(prefix, ""), prefix, ws
}

// Implements: SCR-01, SCR-06.
func TestLanguageForExtension(t *testing.T) {
	cases := []struct {
		ext  string
		want string
	}{
		{ext: "go", want: "go"},
		{ext: ".GO", want: "go"},
		{ext: "json", want: "json"},
		{ext: "yaml", want: "yaml"},
		{ext: "yml", want: "yaml"},
		{ext: "toml", want: "toml"},
		{ext: "md", want: "markdown"},
		{ext: "markdown", want: "markdown"},
		{ext: "sql", want: "sql"},
		{ext: "sh", want: "shell"},
		{ext: "bash", want: "shell"},
		{ext: "zsh", want: "shell"},
		{ext: "ts", want: "typescript"},
		{ext: "tsx", want: "tsx"},
		{ext: "js", want: "javascript"},
		{ext: "jsx", want: "jsx"},
		{ext: "py", want: "python"},
		{ext: "rs", want: "rust"},
		{ext: "txt", want: "plaintext"},
		{ext: "html", want: "html"},
		{ext: "css", want: "css"},
		{ext: "xml", want: "xml"},
		{ext: "http", want: "http"},
		{ext: "rb", want: "ruby"},
		{ext: "java", want: "java"},
		{ext: "kt", want: "kotlin"},
		{ext: "c", want: "c"},
		{ext: "cpp", want: "cpp"},
		{ext: "h", want: "c"},
		{ext: "proto", want: "protobuf"},
		{ext: "csv", want: "csv"},
		{ext: "  .SQL  ", want: "sql"},
		{ext: "unknownext", want: "plaintext"},
		{ext: "", want: "plaintext"},
	}

	for _, tc := range cases {
		t.Run(tc.ext, func(t *testing.T) {
			assert.Equal(t, tc.want, LanguageForExtension(tc.ext))
		})
	}

	assert.Equal(t, "", extensionOf("README"))
	assert.Equal(t, "", extensionOf(".env"))
	assert.Equal(t, "json", extensionOf("data.TEST.JSON"))
}

func TestValidateName(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr error
	}{
		{name: "standard", input: "scratch.go"},
		{name: "numbered", input: "scratch_12.json"},
		{name: "buffer", input: "buffer_1.txt"},
		{name: "spaces", input: "my notes.md"},
		{name: "dotfile", input: ".env"},
		{name: "empty", input: "", wantErr: ErrInvalidName},
		{name: "dot", input: ".", wantErr: ErrInvalidName},
		{name: "dotdot", input: "..", wantErr: ErrInvalidName},
		{name: "slash", input: "sub/scratch.go", wantErr: ErrInvalidName},
		{name: "backslash", input: `sub\scratch.go`, wantErr: ErrInvalidName},
		{name: "traversal", input: "../escape.txt", wantErr: ErrInvalidName},
		{name: "embedded dotdot", input: "foo..bar.txt", wantErr: ErrInvalidName},
		{name: "nul byte", input: "bad\x00name.txt", wantErr: ErrInvalidName},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateName(tc.input)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}

func TestNormalizeExtension(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr error
	}{
		{name: "plain", input: "go", want: "go"},
		{name: "leading dot uppercase", input: ".JSON", want: "json"},
		{name: "whitespace", input: " .md ", want: "md"},
		{name: "plus and dash", input: "c++", want: "c++"},
		{name: "underscore and digits", input: "x86_64-asm", want: "x86_64-asm"},
		{name: "max length 16", input: "abcdefghijklmnop", want: "abcdefghijklmnop"},
		{name: "empty", input: "", wantErr: ErrInvalidExtension},
		{name: "only dot", input: ".", wantErr: ErrInvalidExtension},
		{name: "double dot", input: "..go", wantErr: ErrInvalidExtension},
		{name: "starts with dash", input: "-go", wantErr: ErrInvalidExtension},
		{name: "too long", input: "abcdefghijklmnopq", wantErr: ErrInvalidExtension},
		{name: "path separator", input: "go/rs", wantErr: ErrInvalidExtension},
		{name: "internal dot", input: "tar.gz", wantErr: ErrInvalidExtension},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeExtension(tc.input)
			assert.ErrorIs(t, err, tc.wantErr)
			assert.Equal(t, tc.want, got)
		})
	}
}

// Implements: SCR-01, SCR-02.
func TestResolveDir(t *testing.T) {
	mgr, prefix, ws := newTestFixture(t)

	scratchWS, err := config.EnsureScratchWorkspace(prefix)
	require.NoError(t, err)

	wsLink := filepath.Join(t.TempDir(), "ws-link")
	require.NoError(t, os.Symlink(ws, wsLink))

	scratchWSLink := filepath.Join(t.TempDir(), "scratch-ws-link")
	require.NoError(t, os.Symlink(scratchWS, scratchWSLink))

	regularFile := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(regularFile, []byte("x"), 0o600))

	t.Run("global default", func(t *testing.T) {
		dir, err := mgr.ResolveDir(ScopeGlobal, "")
		require.NoError(t, err)
		assert.Equal(t, config.GlobalScratchDir(prefix, ""), dir)
	})

	t.Run("global override", func(t *testing.T) {
		override := filepath.Join(t.TempDir(), "custom-global")
		customMgr := NewManager(prefix, override)
		dir, err := customMgr.ResolveDir(ScopeGlobal, "")
		require.NoError(t, err)
		assert.Equal(t, override, dir)
	})

	t.Run("workspace valid and symlink canonicalized", func(t *testing.T) {
		dir, err := mgr.ResolveDir(ScopeWorkspace, ws)
		require.NoError(t, err)
		linkDir, err := mgr.ResolveDir(ScopeWorkspace, wsLink)
		require.NoError(t, err)
		assert.Equal(t, dir, linkDir)
	})

	errCases := []struct {
		name    string
		scope   Scope
		ws      string
		wantErr error
	}{
		{name: "invalid scope", scope: Scope("bogus"), ws: ws, wantErr: ErrInvalidScope},
		{name: "empty workspace", scope: ScopeWorkspace, ws: "", wantErr: ErrInvalidWorkspace},
		{name: "relative workspace", scope: ScopeWorkspace, ws: "relative/path", wantErr: ErrInvalidWorkspace},
		{name: "missing workspace", scope: ScopeWorkspace, ws: filepath.Join(t.TempDir(), "missing"), wantErr: ErrInvalidWorkspace},
		{name: "file not dir", scope: ScopeWorkspace, ws: regularFile, wantErr: ErrInvalidWorkspace},
		{name: "scratch workspace rejected", scope: ScopeWorkspace, ws: scratchWS, wantErr: ErrInvalidWorkspace},
		{name: "symlink to scratch workspace rejected", scope: ScopeWorkspace, ws: scratchWSLink, wantErr: ErrInvalidWorkspace},
	}

	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := mgr.ResolveDir(tc.scope, tc.ws)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}
}

// Implements: SCR-01, SCR-02, SCR-03, SCR-04, SCR-05, SCR-09.
func TestCreateAndList(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	// Listing before directory exists returns empty slice.
	initial, err := mgr.List(ScopeWorkspace, ws)
	require.NoError(t, err)
	assert.Empty(t, initial)

	e0, err := mgr.Create(ScopeWorkspace, ws, ".GO", []byte("package main\n"))
	require.NoError(t, err)
	assert.Equal(t, Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: "scratch.go"}, e0.Ref)
	assert.Equal(t, "go", e0.Extension)
	assert.Equal(t, "go", e0.LanguageID)
	assert.Equal(t, int64(len("package main\n")), e0.SizeBytes)

	// Verify directory 0700 and file 0600 permissions.
	dirInfo, err := os.Stat(filepath.Dir(e0.Path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
	fileInfo, err := os.Lstat(e0.Path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm())

	e1, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("one"))
	require.NoError(t, err)
	assert.Equal(t, "scratch_1.go", e1.Ref.Name)

	e2, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("two"))
	require.NoError(t, err)
	assert.Equal(t, "scratch_2.go", e2.Ref.Name)

	// Deleting scratch_1.go causes the next Create to allocate lowest unused scratch_1.go.
	require.NoError(t, mgr.Delete(e1.Ref))
	e1Again, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("reused"))
	require.NoError(t, err)
	assert.Equal(t, "scratch_1.go", e1Again.Ref.Name)

	// Add ignored artifacts (subdir, symlink, .DS_Store, atomicfile temp file).
	dir := filepath.Dir(e0.Path)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "nested"), 0o700))
	require.NoError(t, os.Symlink(e0.Path, filepath.Join(dir, "link.go")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("x"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".scratch.go-999123"), []byte("tmp"), 0o600))

	// Set deterministic mtimes to test UpdatedAt desc then Name asc tie-break.
	tOld := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	tNew := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	require.NoError(t, os.Chtimes(e0.Path, tOld, tOld))
	require.NoError(t, os.Chtimes(e1Again.Path, tNew, tNew))
	require.NoError(t, os.Chtimes(e2.Path, tNew, tNew))

	list, err := mgr.List(ScopeWorkspace, ws)
	require.NoError(t, err)
	require.Len(t, list, 3)
	assert.Equal(t, []string{"scratch_1.go", "scratch_2.go", "scratch.go"}, []string{
		list[0].Ref.Name,
		list[1].Ref.Name,
		list[2].Ref.Name,
	})

	// Error paths for Create.
	_, err = mgr.Create(ScopeWorkspace, ws, "..bad", nil)
	assert.ErrorIs(t, err, ErrInvalidExtension)
	_, err = mgr.Create(ScopeWorkspace, "relative", "go", nil)
	assert.ErrorIs(t, err, ErrInvalidWorkspace)
}

// Implements: SCR-03.
func TestCreateConcurrent(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	const workers = 16
	var wg sync.WaitGroup
	entries := make([]Entry, workers)
	errs := make([]error, workers)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload := fmt.Appendf(nil, "worker-%d", idx)
			entries[idx], errs[idx] = mgr.Create(ScopeWorkspace, ws, "go", payload)
		}(i)
	}
	wg.Wait()

	seen := make(map[string]bool, workers)
	for i := range workers {
		require.NoError(t, errs[i])
		assert.False(t, seen[entries[i].Ref.Name], "duplicate allocated name %s", entries[i].Ref.Name)
		seen[entries[i].Ref.Name] = true

		_, data, err := mgr.Read(entries[i].Ref)
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("worker-%d", i), string(data))
	}
}

// Implements: SCR-10.
func TestCreateBuffer(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	// Allocate buffer_1.txt..buffer_5.txt.
	for i := 1; i <= 5; i++ {
		e, err := mgr.CreateBuffer(ScopeWorkspace, ws, fmt.Appendf(nil, "buf-%d", i), false)
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprintf("buffer_%d.txt", i), e.Ref.Name)
		assert.Equal(t, "txt", e.Extension)
		assert.Equal(t, "plaintext", e.LanguageID)
	}

	// Rotation blocked when buffer_1.txt is non-empty and overwrite=false.
	_, err := mgr.CreateBuffer(ScopeWorkspace, ws, []byte("new-1"), false)
	assert.ErrorIs(t, err, ErrBufferNonEmpty)
	_, data, err := mgr.Read(Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: "buffer_1.txt"})
	require.NoError(t, err)
	assert.Equal(t, "buf-1", string(data))

	// Rotation succeeds with overwrite=true.
	rotated, err := mgr.CreateBuffer(ScopeWorkspace, ws, []byte("overwritten"), true)
	require.NoError(t, err)
	assert.Equal(t, "buffer_1.txt", rotated.Ref.Name)
	_, data, err = mgr.Read(rotated.Ref)
	require.NoError(t, err)
	assert.Equal(t, "overwritten", string(data))

	// Rotation succeeds without overwrite when buffer_1.txt is empty.
	_, err = mgr.Write(rotated.Ref, nil)
	require.NoError(t, err)
	reused, err := mgr.CreateBuffer(ScopeWorkspace, ws, []byte("after-empty"), false)
	require.NoError(t, err)
	assert.Equal(t, "buffer_1.txt", reused.Ref.Name)
	_, data, err = mgr.Read(reused.Ref)
	require.NoError(t, err)
	assert.Equal(t, "after-empty", string(data))

	// Deleting buffer_3.txt causes next CreateBuffer to fill the gap.
	require.NoError(t, mgr.Delete(Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: "buffer_3.txt"}))
	gap, err := mgr.CreateBuffer(ScopeWorkspace, ws, []byte("gap-3"), false)
	require.NoError(t, err)
	assert.Equal(t, "buffer_3.txt", gap.Ref.Name)

	// Symlink at buffer_1.txt is rejected on rotation.
	dir, err := mgr.ResolveDir(ScopeWorkspace, ws)
	require.NoError(t, err)
	b1Path := filepath.Join(dir, "buffer_1.txt")
	require.NoError(t, os.Remove(b1Path))
	require.NoError(t, os.Symlink(filepath.Join(dir, "buffer_2.txt"), b1Path))
	_, err = mgr.CreateBuffer(ScopeWorkspace, ws, []byte("x"), true)
	assert.ErrorIs(t, err, ErrInvalidName)
}

// Implements: SCR-05.
func TestReadAndWrite(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	ref := Ref{Scope: ScopeGlobal, WorkspaceID: ws, Name: "notes.md"}
	entry, err := mgr.Write(ref, []byte("# Hello"))
	require.NoError(t, err)
	assert.Empty(t, entry.Ref.WorkspaceID, "global scope normalizes WorkspaceID to empty")
	assert.Equal(t, "md", entry.Extension)
	assert.Equal(t, "markdown", entry.LanguageID)
	assert.Equal(t, int64(7), entry.SizeBytes)

	readEntry, data, err := mgr.Read(Ref{Scope: ScopeGlobal, Name: "notes.md"})
	require.NoError(t, err)
	assert.Equal(t, "# Hello", string(data))
	assert.Equal(t, entry.Path, readEntry.Path)

	// Update existing file atomically.
	updated, err := mgr.Write(Ref{Scope: ScopeGlobal, Name: "notes.md"}, []byte("# Updated content"))
	require.NoError(t, err)
	assert.Equal(t, int64(len("# Updated content")), updated.SizeBytes)

	// Missing file returns ErrNotFound.
	_, _, err = mgr.Read(Ref{Scope: ScopeGlobal, Name: "missing.md"})
	assert.ErrorIs(t, err, ErrNotFound)

	// Symlink and directory are rejected by Read and Write.
	dir, err := mgr.ResolveDir(ScopeGlobal, "")
	require.NoError(t, err)
	require.NoError(t, os.Symlink(entry.Path, filepath.Join(dir, "sym.md")))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "subdir.md"), 0o700))

	_, _, err = mgr.Read(Ref{Scope: ScopeGlobal, Name: "sym.md"})
	assert.ErrorIs(t, err, ErrInvalidName)
	_, err = mgr.Write(Ref{Scope: ScopeGlobal, Name: "sym.md"}, []byte("bad"))
	assert.ErrorIs(t, err, ErrInvalidName)
	_, _, err = mgr.Read(Ref{Scope: ScopeGlobal, Name: "subdir.md"})
	assert.ErrorIs(t, err, ErrInvalidName)
	_, err = mgr.Write(Ref{Scope: ScopeGlobal, Name: "subdir.md"}, []byte("bad"))
	assert.ErrorIs(t, err, ErrInvalidName)
	_, _, err = mgr.Read(Ref{Scope: ScopeGlobal, Name: "../escape.md"})
	assert.ErrorIs(t, err, ErrInvalidName)
}

// Implements: SCR-06.
func TestRename(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	e, err := mgr.Create(ScopeWorkspace, ws, "txt", []byte("SELECT 1;"))
	require.NoError(t, err)

	// Same-name rename is a no-op.
	same, err := mgr.Rename(e.Ref, e.Ref.Name)
	require.NoError(t, err)
	assert.Equal(t, e.Ref.Name, same.Ref.Name)

	// Renaming updates extension and LanguageID.
	renamed, err := mgr.Rename(e.Ref, "query.sql")
	require.NoError(t, err)
	assert.Equal(t, "query.sql", renamed.Ref.Name)
	assert.Equal(t, "sql", renamed.Extension)
	assert.Equal(t, "sql", renamed.LanguageID)

	_, data, err := mgr.Read(renamed.Ref)
	require.NoError(t, err)
	assert.Equal(t, "SELECT 1;", string(data))

	// Target collision returns ErrAlreadyExists.
	other, err := mgr.Create(ScopeWorkspace, ws, "json", []byte("{}"))
	require.NoError(t, err)
	_, err = mgr.Rename(renamed.Ref, other.Ref.Name)
	assert.ErrorIs(t, err, ErrAlreadyExists)

	// Missing source returns ErrNotFound.
	_, err = mgr.Rename(Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: "nope.txt"}, "dst.txt")
	assert.ErrorIs(t, err, ErrNotFound)

	// Invalid new name returns ErrInvalidName.
	_, err = mgr.Rename(renamed.Ref, "../bad.sql")
	assert.ErrorIs(t, err, ErrInvalidName)
}

// Implements: SCR-08.
func TestDelete(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	e, err := mgr.Create(ScopeWorkspace, ws, "py", []byte("print(1)"))
	require.NoError(t, err)
	require.NoError(t, mgr.Delete(e.Ref))

	_, _, err = mgr.Read(e.Ref)
	assert.ErrorIs(t, err, ErrNotFound)
	assert.ErrorIs(t, mgr.Delete(e.Ref), ErrNotFound)

	// Symlink cannot be deleted via Delete.
	dir, err := mgr.ResolveDir(ScopeWorkspace, ws)
	require.NoError(t, err)
	target := filepath.Join(t.TempDir(), "outside.txt")
	require.NoError(t, os.WriteFile(target, []byte("keep"), 0o600))
	require.NoError(t, os.Symlink(target, filepath.Join(dir, "sym.txt")))
	assert.ErrorIs(t, mgr.Delete(Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: "sym.txt"}), ErrInvalidName)
}

// Implements: SCR-07.
func TestTransfer(t *testing.T) {
	mgr, _, ws := newTestFixture(t)

	src, err := mgr.Create(ScopeWorkspace, ws, "sql", []byte("SELECT * FROM orders;"))
	require.NoError(t, err)

	// Copy Workspace -> Global.
	copied, err := mgr.Transfer(src.Ref, ScopeGlobal, "", true)
	require.NoError(t, err)
	assert.Equal(t, Ref{Scope: ScopeGlobal, WorkspaceID: "", Name: src.Ref.Name}, copied.Ref)

	_, srcData, err := mgr.Read(src.Ref)
	require.NoError(t, err)
	_, dstData, err := mgr.Read(copied.Ref)
	require.NoError(t, err)
	assert.Equal(t, srcData, dstData)

	// Collision returns ErrAlreadyExists and leaves source intact.
	_, err = mgr.Transfer(src.Ref, ScopeGlobal, "", false)
	assert.ErrorIs(t, err, ErrAlreadyExists)
	_, _, err = mgr.Read(src.Ref)
	require.NoError(t, err)

	// Move Global -> Workspace (after removing workspace copy).
	require.NoError(t, mgr.Delete(src.Ref))
	moved, err := mgr.Transfer(copied.Ref, ScopeWorkspace, ws, false)
	require.NoError(t, err)
	assert.Equal(t, Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: copied.Ref.Name}, moved.Ref)
	_, _, err = mgr.Read(copied.Ref)
	assert.ErrorIs(t, err, ErrNotFound)

	// Move Workspace -> Global.
	movedGlobal, err := mgr.Transfer(moved.Ref, ScopeGlobal, "", false)
	require.NoError(t, err)
	assert.Equal(t, ScopeGlobal, movedGlobal.Ref.Scope)
	_, _, err = mgr.Read(moved.Ref)
	assert.ErrorIs(t, err, ErrNotFound)

	// Missing source returns ErrNotFound; invalid target scope returns ErrInvalidScope.
	_, err = mgr.Transfer(Ref{Scope: ScopeGlobal, Name: "absent.sql"}, ScopeWorkspace, ws, true)
	assert.ErrorIs(t, err, ErrNotFound)
	_, err = mgr.Transfer(movedGlobal.Ref, Scope("nope"), "", true)
	assert.ErrorIs(t, err, ErrInvalidScope)
}

func TestPruneWorkspace(t *testing.T) {
	mgr, prefix, ws := newTestFixture(t)

	wsEntry, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("package ws"))
	require.NoError(t, err)
	globalEntry, err := mgr.Create(ScopeGlobal, "", "go", []byte("package global"))
	require.NoError(t, err)

	// Remove the workspace folder first to verify pruning works after workspace deletion.
	require.NoError(t, os.RemoveAll(ws))
	require.NoError(t, mgr.PruneWorkspace(ws))

	_, err = os.Stat(filepath.Dir(wsEntry.Path))
	assert.ErrorIs(t, err, os.ErrNotExist)

	// Global scratches remain untouched.
	_, data, err := mgr.Read(globalEntry.Ref)
	require.NoError(t, err)
	assert.Equal(t, "package global", string(data))

	// Validation errors.
	scratchWS, err := config.EnsureScratchWorkspace(prefix)
	require.NoError(t, err)
	assert.ErrorIs(t, mgr.PruneWorkspace(""), ErrInvalidWorkspace)
	assert.ErrorIs(t, mgr.PruneWorkspace("relative/ws"), ErrInvalidWorkspace)
	assert.ErrorIs(t, mgr.PruneWorkspace(scratchWS), ErrInvalidWorkspace)
}

func TestManagerErrorPaths(t *testing.T) {
	prefix := t.TempDir()
	ws := filepath.Join(t.TempDir(), "ws")
	require.NoError(t, os.MkdirAll(ws, 0o755))

	// Block the global scratches directory path with a regular file so MkdirAll/ReadDir fail.
	blockedGlobal := filepath.Join(t.TempDir(), "not-a-dir")
	require.NoError(t, os.WriteFile(blockedGlobal, []byte("file"), 0o600))
	blockedMgr := NewManager(prefix, blockedGlobal)

	_, err := blockedMgr.List(ScopeGlobal, "")
	assert.Error(t, err)
	_, err = blockedMgr.Create(ScopeGlobal, "", "go", []byte("x"))
	assert.Error(t, err)
	_, err = blockedMgr.CreateBuffer(ScopeGlobal, "", []byte("x"), false)
	assert.Error(t, err)
	_, err = blockedMgr.Write(Ref{Scope: ScopeGlobal, Name: "a.go"}, []byte("x"))
	assert.Error(t, err)

	// Transfer into a blocked destination directory fails cleanly without deleting source.
	src, err := blockedMgr.Create(ScopeWorkspace, ws, "txt", []byte("keep-me"))
	require.NoError(t, err)
	_, err = blockedMgr.Transfer(src.Ref, ScopeGlobal, "", false)
	assert.Error(t, err)
	_, data, err := blockedMgr.Read(src.Ref)
	require.NoError(t, err)
	assert.Equal(t, "keep-me", string(data))

	// Invalid scope / name errors across methods.
	_, err = blockedMgr.List(Scope("invalid"), "")
	assert.ErrorIs(t, err, ErrInvalidScope)
	_, err = blockedMgr.CreateBuffer(Scope("invalid"), "", nil, false)
	assert.ErrorIs(t, err, ErrInvalidScope)
	_, err = blockedMgr.Rename(Ref{Scope: Scope("invalid"), Name: "a.txt"}, "b.txt")
	assert.ErrorIs(t, err, ErrInvalidScope)
	err = blockedMgr.Delete(Ref{Scope: Scope("invalid"), Name: "a.txt"})
	assert.ErrorIs(t, err, ErrInvalidScope)
	_, err = blockedMgr.Write(Ref{Scope: ScopeWorkspace, WorkspaceID: ws, Name: "../bad"}, nil)
	assert.ErrorIs(t, err, ErrInvalidName)

	// canonicalizePath falls back cleanly for deeply non-existent paths.
	deep := filepath.Join(t.TempDir(), "no", "such", "dir")
	assert.Equal(t, deep, canonicalizePath(deep))
}

func TestManagerFilesystemPermissionErrors(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission tests require non-root user")
	}

	mgr, _, ws := newTestFixture(t)
	// Seed 5 buffers and a regular scratch before making the directory read-only.
	for range maxBuffers {
		_, err := mgr.CreateBuffer(ScopeWorkspace, ws, []byte("x"), false)
		require.NoError(t, err)
	}
	e, err := mgr.Create(ScopeWorkspace, ws, "go", []byte("package ro"))
	require.NoError(t, err)

	unreadable, err := mgr.Create(ScopeGlobal, "", "txt", []byte("secret"))
	require.NoError(t, err)
	require.NoError(t, os.Chmod(unreadable.Path, 0o000))
	t.Cleanup(func() { _ = os.Chmod(unreadable.Path, 0o600) })

	wsDir := filepath.Dir(e.Path)
	require.NoError(t, os.Chmod(wsDir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(wsDir, 0o700) })

	_, err = mgr.Create(ScopeWorkspace, ws, "sql", []byte("SELECT 1"))
	assert.Error(t, err)
	_, err = mgr.CreateBuffer(ScopeWorkspace, ws, []byte("rot"), true)
	assert.Error(t, err)
	_, err = mgr.Write(e.Ref, []byte("fail"))
	assert.Error(t, err)
	_, err = mgr.Rename(e.Ref, "other.go")
	assert.Error(t, err)
	assert.Error(t, mgr.Delete(e.Ref))
	_, _, err = mgr.Read(unreadable.Ref)
	assert.Error(t, err)

	// Move out of read-only workspace dir rolls back destination on source remove failure.
	_, err = mgr.Transfer(e.Ref, ScopeGlobal, "", false)
	assert.Error(t, err)
	_, _, err = mgr.Read(Ref{Scope: ScopeGlobal, Name: e.Ref.Name})
	assert.ErrorIs(t, err, ErrNotFound)

	// Transfer into read-only workspace dir fails on exclusive destination write.
	gSrc, err := mgr.Create(ScopeGlobal, "", "md", []byte("# glob"))
	require.NoError(t, err)
	_, err = mgr.Transfer(gSrc.Ref, ScopeWorkspace, ws, true)
	assert.Error(t, err)

	// CreateBuffer in a fresh read-only global dir fails on buffer_1.txt creation.
	roGlobal := filepath.Join(t.TempDir(), "ro-global")
	require.NoError(t, os.MkdirAll(roGlobal, 0o500))
	t.Cleanup(func() { _ = os.Chmod(roGlobal, 0o700) })
	roMgr := NewManager(t.TempDir(), roGlobal)
	_, err = roMgr.CreateBuffer(ScopeGlobal, "", []byte("x"), false)
	assert.Error(t, err)
}

func TestManagerEmptyHomeResolution(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	t.Setenv("MODENV_PREFIX", "")
	t.Setenv("BLITZ_SCRATCH_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")

	ws := t.TempDir()
	mgr := NewManager("", "")

	_, err := mgr.ResolveDir(ScopeGlobal, "")
	assert.ErrorIs(t, err, ErrInvalidScope)
	_, err = mgr.ResolveDir(ScopeWorkspace, ws)
	assert.ErrorIs(t, err, ErrInvalidWorkspace)
	assert.ErrorIs(t, mgr.PruneWorkspace(ws), ErrInvalidWorkspace)
}
