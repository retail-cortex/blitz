// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package ostrash

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	envSystemTrash     = "BLITZ_TEST_SYSTEM_TRASH"
	envXDGDataHome     = "XDG_DATA_HOME"
	envHome            = "HOME"
	envUserProfile     = "USERPROFILE"
	osaScriptName      = "osascript"
	sampleNotesFile    = "notes.md"
	sampleItemFile     = "item.txt"
	sampleMacPath      = "/w/notes.md"
	fakeOSAScript      = "#!/bin/sh\necho \"$HOME/.Trash/$(basename \"$5\")\"\n"
	noopShellScript    = "#!/bin/sh\nexit 0\n"
	skipFreedesktopWin = "no freedesktop trash on Windows"
	osDarwin           = "darwin"
	osLinux            = "linux"
	osWindows          = "windows"
	trashInfoExt       = ".trashinfo"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(text), 0o644))
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	write(t, path, body)
	require.NoError(t, os.Chmod(path, 0o755))
}

func setGOOS(t *testing.T, goos string) {
	t.Helper()
	old := currentGOOS
	t.Cleanup(func() { currentGOOS = old })
	currentGOOS = goos
}

func setOSAScript(t *testing.T, path string) {
	t.Helper()
	old := osascript
	t.Cleanup(func() { osascript = old })
	osascript = path
}

func setFakeOSAScript(t *testing.T, body string) {
	t.Helper()
	script := filepath.Join(t.TempDir(), osaScriptName)
	writeScript(t, script, body)
	setOSAScript(t, script)
}

func clearHomeEnv(t *testing.T) {
	t.Helper()
	t.Setenv(envXDGDataHome, "")
	t.Setenv(envHome, "")
	t.Setenv(envUserProfile, "")
}

// The freedesktop.org trash: the file under files/, its record under
// info/ with where it was and when, a second of the same name numbered,
// and Restore putting each back and its record away (FIL-37a).
func TestFreedesktopTrash(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip(skipFreedesktopWin)
	}
	base := t.TempDir()
	trash := filepath.Join(base, "Trash")
	ws := filepath.Join(base, "my work")
	at := time.Date(2026, 11, 12, 9, 30, 5, 0, time.Local)

	notesPath := filepath.Join(ws, sampleNotesFile)
	write(t, notesPath, "one")
	first, err := freedesktopTrash(notesPath, trash, at)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(trash, "files", sampleNotesFile), first)
	rec, err := os.ReadFile(filepath.Join(trash, "info", sampleNotesFile+trashInfoExt))
	require.NoError(t, err)
	assert.Equal(t, "[Trash Info]\nPath="+escapePath(notesPath)+"\nDeletionDate=2026-11-12T09:30:05\n", string(rec))
	assert.Contains(t, string(rec), "my%20work/notes.md", "escaped")
	assert.NoFileExists(t, notesPath)

	write(t, notesPath, "two")
	second, err := freedesktopTrash(notesPath, trash, at)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(trash, "files", "notes.2.md"), second, "numbered, the extension kept")

	write(t, filepath.Join(ws, "src", "a.go"), "package a")
	folder, err := freedesktopTrash(filepath.Join(ws, "src"), trash, at)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(folder, "a.go"), "a folder goes whole")

	require.NoError(t, Restore(second, notesPath))
	data, err := os.ReadFile(notesPath)
	require.NoError(t, err)
	assert.Equal(t, "two", string(data))
	assert.NoFileExists(t, filepath.Join(trash, "info", "notes.2.md"+trashInfoExt), "its record goes")
	assert.Error(t, Restore(first, notesPath), "never over a file that's there")
	assert.FileExists(t, first)
}

func TestFreedesktopTrashSkipsExistingFileWithoutRecord(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip(skipFreedesktopWin)
	}
	base := t.TempDir()
	trash := filepath.Join(base, "Trash")
	src := filepath.Join(base, "dup.txt")
	write(t, filepath.Join(trash, "files", "dup.txt"), "stale")
	write(t, src, "fresh")

	at := time.Date(2026, 11, 12, 9, 30, 5, 0, time.Local)
	where, err := freedesktopTrash(src, trash, at)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(trash, "files", "dup.2.txt"), where)
	assert.NoFileExists(t, filepath.Join(trash, "info", "dup.txt"+trashInfoExt))
	assert.FileExists(t, filepath.Join(trash, "info", "dup.2.txt"+trashInfoExt))
}

func TestFreedesktopTrashErrors(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip(skipFreedesktopWin)
	}
	at := time.Date(2026, 11, 12, 9, 30, 5, 0, time.Local)

	cases := []struct {
		name  string
		setup func(t *testing.T) (src, trash string)
		check func(t *testing.T, trash string, err error)
	}{
		{
			name: "MkdirAll fails when file blocks trash dir",
			setup: func(t *testing.T) (string, string) {
				base := t.TempDir()
				src, blocker := filepath.Join(base, "a.txt"), filepath.Join(base, "blocked-trash")
				write(t, src, "data")
				write(t, blocker, "not a dir")
				return src, blocker
			},
			check: func(t *testing.T, _ string, err error) { assert.Error(t, err) },
		},
		{
			name: "sameDevice fails for missing source",
			setup: func(t *testing.T) (string, string) {
				base := t.TempDir()
				return filepath.Join(base, "missing.txt"), filepath.Join(base, "Trash")
			},
			check: func(t *testing.T, _ string, err error) { assert.ErrorIs(t, err, ErrUnavailable) },
		},
		{
			name: "OpenFile fails when trashinfo name exceeds filesystem limit",
			setup: func(t *testing.T) (string, string) {
				base := t.TempDir()
				src := filepath.Join(base, strings.Repeat("a", 250))
				write(t, src, "long")
				return src, filepath.Join(base, "Trash")
			},
			check: func(t *testing.T, _ string, err error) { assert.Error(t, err) },
		},
		{
			name: "rename fails when moving directory into its own trash",
			setup: func(t *testing.T) (string, string) {
				src := filepath.Join(t.TempDir(), "folder")
				require.NoError(t, os.MkdirAll(src, 0o755))
				return src, filepath.Join(src, "Trash")
			},
			check: func(t *testing.T, trash string, err error) {
				assert.Error(t, err)
				assert.NoFileExists(t, filepath.Join(trash, "info", "folder"+trashInfoExt))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, trash := tc.setup(t)
			_, err := freedesktopTrash(src, trash, at)
			tc.check(t, trash, err)
		})
	}
}

func TestAvailable(t *testing.T) {
	cases := []struct {
		name  string
		goos  string
		setup func(t *testing.T)
		want  bool
	}{
		{
			name:  "darwin with osascript present",
			goos:  osDarwin,
			setup: func(t *testing.T) { setFakeOSAScript(t, noopShellScript) },
			want:  true,
		},
		{
			name:  "darwin with osascript missing",
			goos:  osDarwin,
			setup: func(t *testing.T) { setOSAScript(t, filepath.Join(t.TempDir(), "missing-osascript")) },
			want:  false,
		},
		{
			name:  "linux with XDG_DATA_HOME set",
			goos:  osLinux,
			setup: func(t *testing.T) { t.Setenv(envXDGDataHome, t.TempDir()) },
			want:  true,
		},
		{
			name:  "linux with empty XDG_DATA_HOME and HOME",
			goos:  osLinux,
			setup: clearHomeEnv,
			want:  false,
		},
		{
			name:  "windows unsupported",
			goos:  osWindows,
			setup: func(*testing.T) {},
			want:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envSystemTrash, "1")
			setGOOS(t, tc.goos)
			tc.setup(t)
			assert.Equal(t, tc.want, Available())
		})
	}
}

func TestHomeTrash(t *testing.T) {
	xdgDir := t.TempDir()
	homeDir := t.TempDir()
	defaultHomeTrash := filepath.Join(homeDir, ".local", "share", "Trash")

	cases := []struct {
		name string
		xdg  string
		home string
		want string
	}{
		{name: "absolute XDG_DATA_HOME", xdg: xdgDir, home: homeDir, want: filepath.Join(xdgDir, "Trash")},
		{name: "relative XDG_DATA_HOME falls back to HOME", xdg: "relative/data", home: homeDir, want: defaultHomeTrash},
		{name: "unset XDG_DATA_HOME uses HOME", xdg: "", home: homeDir, want: defaultHomeTrash},
		{name: "empty XDG_DATA_HOME and HOME returns empty", xdg: "", home: "", want: ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envXDGDataHome, tc.xdg)
			t.Setenv(envHome, tc.home)
			t.Setenv(envUserProfile, tc.home)
			assert.Equal(t, tc.want, homeTrash())
		})
	}
}

func TestTrashDispatch(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip("shell script stand-in requires unix")
	}

	cases := []struct {
		name  string
		goos  string
		setup func(t *testing.T, target string)
		check func(t *testing.T, where string, err error)
	}{
		{
			name: "darwin uses osascript",
			goos: osDarwin,
			setup: func(t *testing.T, _ string) {
				t.Setenv(envSystemTrash, "1")
				t.Setenv(envHome, t.TempDir())
				setFakeOSAScript(t, fakeOSAScript)
			},
			check: func(t *testing.T, where string, err error) {
				require.NoError(t, err)
				assert.Equal(t, filepath.Join(os.Getenv(envHome), ".Trash", sampleItemFile), where)
			},
		},
		{
			name: "linux uses XDG_DATA_HOME freedesktop trash",
			goos: osLinux,
			setup: func(t *testing.T, target string) {
				t.Setenv(envSystemTrash, "1")
				t.Setenv(envXDGDataHome, filepath.Dir(target))
			},
			check: func(t *testing.T, where string, err error) {
				require.NoError(t, err)
				assert.Equal(t, sampleItemFile, filepath.Base(where))
				assert.FileExists(t, where)
			},
		},
		{
			name: "linux without home trash returns ErrUnavailable",
			goos: osLinux,
			setup: func(t *testing.T, _ string) {
				t.Setenv(envSystemTrash, "1")
				clearHomeEnv(t)
			},
			check: func(t *testing.T, _ string, err error) { assert.ErrorIs(t, err, ErrUnavailable) },
		},
		{
			name:  "windows returns ErrUnavailable",
			goos:  osWindows,
			setup: func(t *testing.T, _ string) { t.Setenv(envSystemTrash, "1") },
			check: func(t *testing.T, _ string, err error) { assert.ErrorIs(t, err, ErrUnavailable) },
		},
		{
			name:  "inTest returns ErrUnavailable",
			goos:  osDarwin,
			setup: func(t *testing.T, _ string) { t.Setenv(envSystemTrash, "") },
			check: func(t *testing.T, _ string, err error) { assert.ErrorIs(t, err, ErrUnavailable) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setGOOS(t, tc.goos)
			target := filepath.Join(t.TempDir(), sampleItemFile)
			write(t, target, "data")
			tc.setup(t, target)
			where, err := Trash(context.Background(), target)
			tc.check(t, where, err)
		})
	}
}

func TestTrashFakeMkdirError(t *testing.T) {
	base := t.TempDir()
	blocker := filepath.Join(base, "blocked")
	write(t, blocker, "file")
	target := filepath.Join(base, sampleItemFile)
	write(t, target, "data")

	t.Cleanup(Fake(blocker))
	_, err := Trash(context.Background(), target)
	assert.Error(t, err)
	assert.FileExists(t, target)
}

func TestRestoreErrors(t *testing.T) {
	cases := []struct {
		name  string
		setup func(t *testing.T) (where, to string)
		check func(t *testing.T, err error)
	}{
		{
			name: "destination already exists",
			setup: func(t *testing.T) (string, string) {
				dir := t.TempDir()
				where, to := filepath.Join(dir, "trashed.txt"), filepath.Join(dir, "existing.txt")
				write(t, where, "from")
				write(t, to, "there")
				return where, to
			},
			check: func(t *testing.T, err error) { assert.ErrorContains(t, err, "is there already") },
		},
		{
			name: "missing source fails rename",
			setup: func(t *testing.T) (string, string) {
				dir := t.TempDir()
				return filepath.Join(dir, "no-such-source.txt"), filepath.Join(dir, "dest.txt")
			},
			check: func(t *testing.T, err error) { assert.ErrorIs(t, err, os.ErrNotExist) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			where, to := tc.setup(t)
			tc.check(t, Restore(where, to))
		})
	}
}

// Trash finds the home trash from XDG_DATA_HOME on Linux and the BSDs.
func TestTrashUsesTheHomeTrash(t *testing.T) {
	if runtime.GOOS == osDarwin || runtime.GOOS == osWindows {
		t.Skip("the freedesktop trash is Linux's and the BSDs'")
	}
	data := t.TempDir()
	t.Setenv(envXDGDataHome, data)
	t.Setenv(envSystemTrash, "1")
	assert.True(t, Available())
	f := filepath.Join(data, "w", "x.txt")
	write(t, f, "x")
	where, err := Trash(context.Background(), f)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(data, "Trash", "files", "x.txt"), where)
}

// On macOS the system moves it and says where (here a stand-in for
// osascript): its answer is the place, its error the reason.
func TestMacTrash(t *testing.T) {
	if runtime.GOOS == osWindows {
		t.Skip("a shell script stands in for osascript")
	}

	cases := []struct {
		name   string
		script string
		check  func(t *testing.T, where string, err error)
	}{
		{
			name:   "returns reported destination",
			script: fakeOSAScript,
			check: func(t *testing.T, where string, err error) {
				require.NoError(t, err)
				assert.Equal(t, filepath.Join(os.Getenv(envHome), ".Trash", sampleNotesFile), where)
			},
		},
		{
			name:   "extracts osascript error message",
			script: "#!/bin/sh\necho 'execution error: Error: Error: “notes.md” couldn’t be moved to the trash. (-2700)' >&2\nexit 1\n",
			check: func(t *testing.T, _ string, err error) {
				assert.EqualError(t, err, "moving notes.md to the Trash: “notes.md” couldn’t be moved to the trash.")
			},
		},
		{
			name:   "empty stderr falls back to exit error",
			script: "#!/bin/sh\nexit 1\n",
			check: func(t *testing.T, _ string, err error) {
				assert.ErrorContains(t, err, "moving notes.md to the Trash: exit status 1")
			},
		},
		{
			name:   "empty stdout reports missing destination",
			script: noopShellScript,
			check: func(t *testing.T, _ string, err error) {
				assert.ErrorContains(t, err, "didn't say where it went")
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setFakeOSAScript(t, tc.script)
			where, err := macTrash(context.Background(), sampleMacPath)
			tc.check(t, where, err)
		})
	}
}

// The real macOS Trash, round trip: only when asked
// (BLITZ_TEST_SYSTEM_TRASH=1), since it uses the person's Trash; what it
// puts there it takes back.
func TestMacTrashForReal(t *testing.T) {
	if runtime.GOOS != osDarwin || os.Getenv(envSystemTrash) != "1" {
		t.Skip("set BLITZ_TEST_SYSTEM_TRASH=1 on a Mac")
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "blitz-ostrash-test.txt")
	write(t, f, "hello")
	where, err := Trash(context.Background(), f)
	require.NoError(t, err)
	t.Logf("trashed to %s", where)
	assert.NoFileExists(t, f)
	assert.FileExists(t, where)
	require.NoError(t, Restore(where, f))
	data, err := os.ReadFile(f)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(data))
}

func TestTrashMissing(t *testing.T) {
	_, err := Trash(context.Background(), filepath.Join(t.TempDir(), "nothing"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// A test gets no system trash unless it asks (BLITZ_TEST_SYSTEM_TRASH=1),
// so none fills the person's; Fake stands one in.
func TestTrashInTests(t *testing.T) {
	t.Setenv(envSystemTrash, "")
	assert.False(t, Available())
	f := filepath.Join(t.TempDir(), "a.txt")
	write(t, f, "a")
	_, err := Trash(context.Background(), f)
	assert.ErrorIs(t, err, ErrUnavailable)
	assert.FileExists(t, f, "left alone")

	dir := t.TempDir()
	undo := Fake(dir)
	assert.True(t, Available())
	where, err := Trash(context.Background(), f)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "1", "a.txt"), where)
	require.NoError(t, Restore(where, f))
	assert.FileExists(t, f)
	undo()
	assert.False(t, Available())
}
