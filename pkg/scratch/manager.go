// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package scratch

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/retail-cortex/blitz/pkg/config"
)

const (
	scratchDirPerm  = 0o700
	scratchFilePerm = 0o600
	maxExtLen       = 16
	maxBuffers      = 5

	errMsgScratchWorkspace = "%w: scratch-workspace cannot host workspace scratches"
	errMsgResolveWorkspace = "%w: could not resolve workspace scratch directory"
)

var extPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_+-]*$`)

// Manager manages persistent scratch files across workspace and global scopes.
type Manager struct {
	prefixDir      string
	globalOverride string
}

// NewManager creates a scratch Manager rooted at prefixDir (typically "~/.blitz"
// or a test directory), with an optional globalOverride replacing the default
// global scratches directory.
func NewManager(prefixDir, globalOverride string) *Manager {
	return &Manager{
		prefixDir:      prefixDir,
		globalOverride: globalOverride,
	}
}

// ValidateName verifies that name is a safe, plain basename with no path
// separators, traversal segments, or NUL bytes.
func ValidateName(name string) error {
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, "/\\\x00") ||
		strings.Contains(name, "..") ||
		filepath.Base(name) != name {
		return fmt.Errorf("%w: %q", ErrInvalidName, name)
	}
	return nil
}

// NormalizeExtension trims any leading dot, lowercases ext, and validates that
// it matches [a-z0-9][a-z0-9_+-]* with length at most 16.
func NormalizeExtension(ext string) (string, error) {
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if len(norm) == 0 || len(norm) > maxExtLen || !extPattern.MatchString(norm) {
		return "", fmt.Errorf("%w: %q", ErrInvalidExtension, ext)
	}
	return norm, nil
}

// ResolveDir resolves the on-disk scratches directory for scope and workspaceID.
// For ScopeWorkspace, workspaceID must be a non-empty absolute path to an
// existing directory that is not the internal scratch-workspace.
// Implements: SCR-01, SCR-02.
func (m *Manager) ResolveDir(scope Scope, workspaceID string) (string, error) {
	switch scope {
	case ScopeGlobal:
		dir := config.GlobalScratchDir(m.prefixDir, m.globalOverride)
		if dir == "" {
			return "", fmt.Errorf("%w: could not resolve global scratch directory", ErrInvalidScope)
		}
		return dir, nil
	case ScopeWorkspace:
		return m.resolveWorkspaceDir(workspaceID)
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidScope, scope)
	}
}

func (m *Manager) resolveWorkspaceDir(workspaceID string) (string, error) {
	if workspaceID == "" || !filepath.IsAbs(workspaceID) {
		return "", fmt.Errorf("%w: must be an absolute path", ErrInvalidWorkspace)
	}
	if config.IsScratchWorkspace(m.prefixDir, workspaceID) {
		return "", fmt.Errorf(errMsgScratchWorkspace, ErrInvalidWorkspace)
	}
	info, err := os.Stat(workspaceID)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%w: %s is not an existing directory", ErrInvalidWorkspace, workspaceID)
	}
	resolved := canonicalizePath(workspaceID)
	dir := config.WorkspaceScratchDir(m.prefixDir, resolved)
	if dir == "" {
		return "", fmt.Errorf(errMsgResolveWorkspace, ErrInvalidWorkspace)
	}
	return dir, nil
}

// List returns a flat list of regular scratch files in the target scope,
// ignoring subdirectories, symlinks, and transient temp files, sorted by
// UpdatedAt descending and then Name ascending. If the scratches directory does
// not exist yet, List returns an empty slice and nil error.
// Implements: SCR-01, SCR-02, SCR-09.
func (m *Manager) List(scope Scope, workspaceID string) ([]Entry, error) {
	dir, err := m.ResolveDir(scope, workspaceID)
	if err != nil {
		return nil, err
	}
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Entry{}, nil
		}
		return nil, fmt.Errorf("reading scratch directory: %w", err)
	}

	wsID := normalizeWorkspaceID(scope, workspaceID)
	entries := make([]Entry, 0, len(dirEntries))
	for _, de := range dirEntries {
		if !isRegularScratchEntry(de) {
			continue
		}
		info, err := de.Info()
		if err != nil {
			continue
		}
		ref := Ref{Scope: scope, WorkspaceID: wsID, Name: de.Name()}
		entries = append(entries, entryFromInfo(ref, filepath.Join(dir, de.Name()), info))
	}

	slices.SortFunc(entries, func(a, b Entry) int {
		if c := b.UpdatedAt.Compare(a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Ref.Name, b.Ref.Name)
	})
	return entries, nil
}

// Create ensures the target scratches directory exists and atomically allocates
// the lowest unused scratch.<ext>, scratch_1.<ext>, scratch_2.<ext>, ... using
// O_CREATE|O_EXCL so concurrent callers never clobber each other.
// Implements: SCR-03, SCR-04, SCR-05.
func (m *Manager) Create(scope Scope, workspaceID, ext string, initialContent []byte) (Entry, error) {
	normExt, err := NormalizeExtension(ext)
	if err != nil {
		return Entry{}, err
	}
	dir, err := m.ensureScopeDir(scope, workspaceID)
	if err != nil {
		return Entry{}, err
	}

	wsID := normalizeWorkspaceID(scope, workspaceID)
	for n := 0; ; n++ {
		name := scratchFilename(normExt, n)
		path := filepath.Join(dir, name)
		created, err := writeExclusiveFile(path, initialContent)
		if err != nil {
			return Entry{}, fmt.Errorf("creating scratch file %s: %w", name, err)
		}
		if !created {
			continue
		}
		return statEntry(Ref{Scope: scope, WorkspaceID: wsID, Name: name}, path)
	}
}

// CreateBuffer allocates the lowest unused buffer_1.txt..buffer_5.txt in the
// target scope. When all 5 buffers already exist, it rotates back to
// buffer_1.txt, returning ErrBufferNonEmpty if buffer_1.txt has non-zero size
// and overwrite is false; otherwise it atomically replaces buffer_1.txt.
// Implements: SCR-10.
func (m *Manager) CreateBuffer(scope Scope, workspaceID string, initialContent []byte, overwrite bool) (Entry, error) {
	dir, err := m.ensureScopeDir(scope, workspaceID)
	if err != nil {
		return Entry{}, err
	}

	wsID := normalizeWorkspaceID(scope, workspaceID)
	for i := 1; i <= maxBuffers; i++ {
		name := fmt.Sprintf("buffer_%d.txt", i)
		path := filepath.Join(dir, name)
		created, err := writeExclusiveFile(path, initialContent)
		if err != nil {
			return Entry{}, fmt.Errorf("creating scratch buffer %s: %w", name, err)
		}
		if created {
			return statEntry(Ref{Scope: scope, WorkspaceID: wsID, Name: name}, path)
		}
	}
	return rotateFirstBuffer(scope, wsID, dir, initialContent, overwrite)
}

func rotateFirstBuffer(scope Scope, wsID, dir string, initialContent []byte, overwrite bool) (Entry, error) {
	const rotateName = "buffer_1.txt"
	rotatePath := filepath.Join(dir, rotateName)
	info, err := os.Lstat(rotatePath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Entry{}, fmt.Errorf("inspecting %s: %w", rotateName, err)
	}
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return Entry{}, fmt.Errorf("%w: %s is not a regular file", ErrInvalidName, rotateName)
		}
		if info.Size() > 0 && !overwrite {
			return Entry{}, fmt.Errorf("%w: %s", ErrBufferNonEmpty, rotateName)
		}
	}
	if err := atomicfile.Write(rotatePath, initialContent, scratchFilePerm); err != nil {
		return Entry{}, fmt.Errorf("rotating %s: %w", rotateName, err)
	}
	return statEntry(Ref{Scope: scope, WorkspaceID: wsID, Name: rotateName}, rotatePath)
}

// Read validates ref, rejects symlinks and non-regular files, and returns the
// entry metadata along with the file's raw bytes.
func (m *Manager) Read(ref Ref) (Entry, []byte, error) {
	path, normRef, err := m.resolveRefPath(ref)
	if err != nil {
		return Entry{}, nil, err
	}
	info, err := requireRegularFile(path, normRef.Name)
	if err != nil {
		return Entry{}, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Entry{}, nil, fmt.Errorf("reading scratch file %s: %w", normRef.Name, err)
	}
	return entryFromInfo(normRef, path, info), data, nil
}

// Write validates ref, ensures the scratches directory exists with mode 0700,
// rejects symlinks or directories at the target path, and atomically writes
// content with mode 0600.
// Implements: SCR-05.
func (m *Manager) Write(ref Ref, content []byte) (Entry, error) {
	path, normRef, err := m.resolveRefPath(ref)
	if err != nil {
		return Entry{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), scratchDirPerm); err != nil {
		return Entry{}, fmt.Errorf("creating scratch directory: %w", err)
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return Entry{}, fmt.Errorf("%w: %s is not a regular file", ErrInvalidName, normRef.Name)
		}
	}
	if err := atomicfile.Write(path, content, scratchFilePerm); err != nil {
		return Entry{}, fmt.Errorf("writing scratch file %s: %w", normRef.Name, err)
	}
	return statEntry(normRef, path)
}

// Rename validates both names, refuses to overwrite an existing target file,
// renames the file on disk, and returns the updated Entry with refreshed
// Extension and LanguageID.
// Implements: SCR-06.
func (m *Manager) Rename(ref Ref, newName string) (Entry, error) {
	if err := ValidateName(newName); err != nil {
		return Entry{}, err
	}
	oldPath, normRef, err := m.resolveRefPath(ref)
	if err != nil {
		return Entry{}, err
	}
	oldInfo, err := requireRegularFile(oldPath, normRef.Name)
	if err != nil {
		return Entry{}, err
	}
	if normRef.Name == newName {
		return entryFromInfo(normRef, oldPath, oldInfo), nil
	}

	newPath := filepath.Join(filepath.Dir(oldPath), newName)
	if newInfo, err := os.Lstat(newPath); err == nil {
		if !strings.EqualFold(normRef.Name, newName) || !os.SameFile(oldInfo, newInfo) {
			return Entry{}, fmt.Errorf("%w: %s", ErrAlreadyExists, newName)
		}
	}
	if err := os.Rename(oldPath, newPath); err != nil {
		return Entry{}, fmt.Errorf("renaming %s to %s: %w", normRef.Name, newName, err)
	}
	renamedRef := Ref{Scope: normRef.Scope, WorkspaceID: normRef.WorkspaceID, Name: newName}
	return statEntry(renamedRef, newPath)
}

// Delete validates ref and removes the scratch file from disk, returning
// ErrNotFound if it does not exist.
// Implements: SCR-08.
func (m *Manager) Delete(ref Ref) error {
	path, normRef, err := m.resolveRefPath(ref)
	if err != nil {
		return err
	}
	if _, err := requireRegularFile(path, normRef.Name); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("deleting scratch file %s: %w", normRef.Name, err)
	}
	return nil
}

// Transfer copies or moves a scratch file between Workspace and Global scopes.
// It returns ErrAlreadyExists if a file with the same name already exists in
// the destination scope, and uses write-then-remove so cross-filesystem moves
// succeed safely without data loss.
// Implements: SCR-07.
func (m *Manager) Transfer(src Ref, dstScope Scope, dstWorkspaceID string, copyOnly bool) (Entry, error) {
	srcEntry, data, err := m.Read(src)
	if err != nil {
		return Entry{}, err
	}
	dstDir, err := m.ensureScopeDir(dstScope, dstWorkspaceID)
	if err != nil {
		return Entry{}, err
	}

	dstRef := Ref{
		Scope:       dstScope,
		WorkspaceID: normalizeWorkspaceID(dstScope, dstWorkspaceID),
		Name:        srcEntry.Ref.Name,
	}
	dstPath := filepath.Join(dstDir, dstRef.Name)
	created, err := writeExclusiveFile(dstPath, data)
	if err != nil {
		return Entry{}, fmt.Errorf("writing transferred scratch file %s: %w", dstRef.Name, err)
	}
	if !created {
		return Entry{}, fmt.Errorf("%w: %s", ErrAlreadyExists, dstRef.Name)
	}
	if !copyOnly {
		if err := os.Remove(srcEntry.Path); err != nil {
			_ = os.Remove(dstPath)
			return Entry{}, fmt.Errorf("removing source scratch file %s: %w", srcEntry.Ref.Name, err)
		}
	}
	return statEntry(dstRef, dstPath)
}

// PruneWorkspace removes the workspace-scoped scratches directory
// (~/.blitz/workspaces/<id>/scratches/) when a workspace is pruned, even if the
// workspace directory itself has already been deleted from disk.
func (m *Manager) PruneWorkspace(workspaceID string) error {
	if workspaceID == "" || !filepath.IsAbs(workspaceID) {
		return fmt.Errorf("%w: must be an absolute path", ErrInvalidWorkspace)
	}
	canon := canonicalizePath(workspaceID)
	if config.IsScratchWorkspace(m.prefixDir, workspaceID) || config.IsScratchWorkspace(m.prefixDir, canon) {
		return fmt.Errorf(errMsgScratchWorkspace, ErrInvalidWorkspace)
	}
	dir := config.WorkspaceScratchDir(m.prefixDir, canon)
	if dir == "" {
		return fmt.Errorf(errMsgResolveWorkspace, ErrInvalidWorkspace)
	}
	return os.RemoveAll(dir)
}

func (m *Manager) ensureScopeDir(scope Scope, workspaceID string) (string, error) {
	dir, err := m.ResolveDir(scope, workspaceID)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, scratchDirPerm); err != nil {
		return "", fmt.Errorf("creating scratch directory: %w", err)
	}
	return dir, nil
}

func (m *Manager) resolveRefPath(ref Ref) (string, Ref, error) {
	if err := ValidateName(ref.Name); err != nil {
		return "", Ref{}, err
	}
	dir, err := m.ResolveDir(ref.Scope, ref.WorkspaceID)
	if err != nil {
		return "", Ref{}, err
	}
	norm := Ref{
		Scope:       ref.Scope,
		WorkspaceID: normalizeWorkspaceID(ref.Scope, ref.WorkspaceID),
		Name:        ref.Name,
	}
	return filepath.Join(dir, norm.Name), norm, nil
}

func scratchFilename(normExt string, n int) string {
	if n == 0 {
		return "scratch." + normExt
	}
	return fmt.Sprintf("scratch_%d.%s", n, normExt)
}

func isRegularScratchEntry(de os.DirEntry) bool {
	return !isIgnoredName(de.Name()) && !de.IsDir() && de.Type()&os.ModeSymlink == 0 && de.Type().IsRegular()
}

func requireRegularFile(path, name string) (fs.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
		}
		return nil, fmt.Errorf("inspecting scratch file %s: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrInvalidName, name)
	}
	return info, nil
}

func writeExclusiveFile(path string, content []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, scratchFilePerm)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	if err := finishExclusiveWrite(f, content); err != nil {
		_ = os.Remove(path)
		return false, err
	}
	return true, nil
}

func finishExclusiveWrite(f *os.File, content []byte) error {
	var err error
	if len(content) > 0 {
		_, err = f.Write(content)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

func statEntry(ref Ref, path string) (Entry, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Entry{}, fmt.Errorf("stat scratch file %s: %w", ref.Name, err)
	}
	return entryFromInfo(ref, path, info), nil
}

func canonicalizePath(p string) string {
	clean := filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	if parent, err := filepath.EvalSymlinks(filepath.Dir(clean)); err == nil {
		return filepath.Join(parent, filepath.Base(clean))
	}
	return clean
}
