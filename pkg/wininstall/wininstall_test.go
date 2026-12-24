// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package wininstall

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// zipOf is a zip of files (name → content; a name ending in / a folder).
func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, body := range files {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(body))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return b.Bytes()
}

// The setup program carries the zip at its end; the uninstaller, without
// one, says so.
func TestPayload(t *testing.T) {
	z := zipOf(t, map[string]string{"Blitz/Blitz.exe": "app", "Blitz/resources/app/bin/blitzd.exe": "d"})
	var exe bytes.Buffer
	exe.WriteString("MZ the program")
	require.NoError(t, AppendPayload(&exe, z))
	zr, err := Payload(bytes.NewReader(exe.Bytes()), int64(exe.Len()))
	require.NoError(t, err)
	assert.Len(t, zr.File, 2)

	_, err = Payload(bytes.NewReader([]byte("MZ the program")), 14)
	assert.ErrorIs(t, err, ErrNoPayload)
	_, err = Payload(bytes.NewReader(nil), 0)
	assert.ErrorIs(t, err, ErrNoPayload)
	bad := append([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}, magic...)
	_, err = Payload(bytes.NewReader(bad), int64(len(bad)))
	assert.ErrorContains(t, err, "damaged")
}

// Unpacking drops the zip's folder and refuses a file that would land
// outside the app's.
func TestUnpack(t *testing.T) {
	dest := t.TempDir()
	z := zipOf(t, map[string]string{"Blitz/": "", "Blitz/Blitz.exe": "app", "Blitz/resources/app/package.json": "{}"})
	zr, err := zip.NewReader(bytes.NewReader(z), int64(len(z)))
	require.NoError(t, err)
	require.NoError(t, Unpack(zr, dest, "Blitz"))
	data, err := os.ReadFile(filepath.Join(dest, "Blitz.exe"))
	require.NoError(t, err)
	assert.Equal(t, "app", string(data))
	assert.FileExists(t, filepath.Join(dest, "resources", "app", "package.json"))

	evil := zipOf(t, map[string]string{"Blitz/../../evil.txt": "x"})
	zr, err = zip.NewReader(bytes.NewReader(evil), int64(len(evil)))
	require.NoError(t, err)
	assert.ErrorContains(t, Unpack(zr, filepath.Join(t.TempDir(), "app"), "Blitz"), "outside")
}

// Placing the app puts it at root, an older one moved aside and removed.
func TestPlace(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "Programs", "Blitz")
	write := func(dir, body string) string {
		require.NoError(t, os.MkdirAll(dir, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, App), []byte(body), 0o644))
		return dir
	}
	require.NoError(t, Place(write(filepath.Join(base, "new1"), "v1"), root))
	require.NoError(t, Place(write(filepath.Join(base, "new2"), "v2"), root))
	data, err := os.ReadFile(filepath.Join(root, App))
	require.NoError(t, err)
	assert.Equal(t, "v2", string(data))
	left, err := filepath.Glob(root + ".old-*")
	require.NoError(t, err)
	assert.Empty(t, left, "the older app was removed")

	assert.Error(t, Place(filepath.Join(base, "missing"), root))
	data, err = os.ReadFile(filepath.Join(root, App))
	require.NoError(t, err)
	assert.Equal(t, "v2", string(data), "a failed place keeps the app there")
}

func TestEntryAndHelpers(t *testing.T) {
	root := filepath.Join("C:", "Users", "me", "AppData", "Local", "Programs", "Blitz")
	e := Entry{Root: root, Version: "0.7.1", SizeKB: 300_000}
	s := e.Strings()
	assert.Equal(t, "Blitz", s["DisplayName"])
	assert.Equal(t, "0.7.1", s["DisplayVersion"])
	assert.Equal(t, `"`+filepath.Join(root, Uninstaller)+`"`, s["UninstallString"])
	assert.Equal(t, s["UninstallString"]+" /S", s["QuietUninstallString"])
	assert.Equal(t, uint32(300_000), e.Numbers()["EstimatedSize"])
	assert.Equal(t, uint32(1), e.Numbers()["NoModify"])

	assert.Equal(t, filepath.Join("L", "Programs", "Blitz"), DefaultRoot("L"))
	assert.Equal(t, "0.7.1", TrayVersion("blitz-tray 0.7.1\n"))
	assert.Empty(t, TrayVersion("something else"))

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a"), make([]byte, 2048), 0o644))
	assert.Equal(t, int64(2), Size(dir))
	assert.NoError(t, SetDisplayVersion("0.7.1"), "nothing to do off Windows, or without an entry")
	if runtime.GOOS != "windows" {
		assert.ErrorIs(t, WriteEntry(e), errNotWindows)
		assert.ErrorIs(t, DeleteEntry(), errNotWindows)
		assert.Empty(t, InstallLocation())
	}
}

type failAfterWriter struct {
	remaining int
	err       error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	if w.remaining <= 0 {
		return 0, w.err
	}
	w.remaining--
	return len(p), nil
}

type failReaderAt struct{ err error }

func (r failReaderAt) ReadAt([]byte, int64) (int, error) { return 0, r.err }

func TestPayloadAndAppendErrors(t *testing.T) {
	boom := errors.New("write failed")
	for _, tc := range []struct {
		name      string
		remaining int
	}{
		{"zip data write fails", 0},
		{"length trailer write fails", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := AppendPayload(&failAfterWriter{remaining: tc.remaining, err: boom}, []byte("zip"))
			assert.ErrorIs(t, err, boom)
		})
	}

	readErr := errors.New("read failed")
	_, err := Payload(failReaderAt{err: readErr}, int64(trailer))
	assert.ErrorIs(t, err, readErr)

	wrongMagic := append([]byte{1, 0, 0, 0, 0, 0, 0, 0}, []byte("NOTBLITZ")...)
	_, err = Payload(bytes.NewReader(wrongMagic), int64(len(wrongMagic)))
	assert.ErrorIs(t, err, ErrNoPayload)
}

func zipWithDirAndExec(t *testing.T) *zip.Reader {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	dh := &zip.FileHeader{Name: "Blitz/sub/"}
	dh.SetMode(os.ModeDir | 0o755)
	_, err := w.CreateHeader(dh)
	require.NoError(t, err)

	fh := &zip.FileHeader{Name: "Blitz/sub/tool"}
	fh.SetMode(0o755)
	fw, err := w.CreateHeader(fh)
	require.NoError(t, err)
	_, err = fw.Write([]byte("bin"))
	require.NoError(t, err)
	require.NoError(t, w.Close())

	zr, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	require.NoError(t, err)
	return zr
}

func TestUnpackModesAndErrors(t *testing.T) {
	zr := zipWithDirAndExec(t)
	dest := t.TempDir()
	require.NoError(t, Unpack(zr, dest, "Blitz"))
	info, err := os.Stat(filepath.Join(dest, "sub", "tool"))
	require.NoError(t, err)
	assert.NotZero(t, info.Mode()&0o111)

	// Regular file blocking dest causes MkdirAll error on directory entry.
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	assert.Error(t, Unpack(zr, blocker, "Blitz"))

	// File-only zip with regular file blocking parent dir fails in unpackFile.
	fileZip := zipOf(t, map[string]string{"Blitz/sub/tool": "bin"})
	fzr, err := zip.NewReader(bytes.NewReader(fileZip), int64(len(fileZip)))
	require.NoError(t, err)
	assert.Error(t, Unpack(fzr, blocker, "Blitz"))

	// File blocking target file path fails os.OpenFile.
	dest2 := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dest2, "sub", "tool"), 0o755))
	assert.Error(t, Unpack(fzr, dest2, "Blitz"))
}

func TestPlaceErrors(t *testing.T) {
	// Regular file blocking parent dir causes MkdirAll error.
	blocker := filepath.Join(t.TempDir(), "blocker")
	require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o644))
	assert.Error(t, Place(t.TempDir(), filepath.Join(blocker, "Blitz")))

	// Read-only parent dir prevents moving existing root aside.
	ro := filepath.Join(t.TempDir(), "ro")
	root := filepath.Join(ro, "Blitz")
	require.NoError(t, os.MkdirAll(root, 0o755))
	require.NoError(t, os.Chmod(ro, 0o555))
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	if os.Geteuid() != 0 {
		err := Place(t.TempDir(), root)
		assert.ErrorContains(t, err, "moving the installed app aside")
	}
	var _ io.Writer = (*failAfterWriter)(nil)
}
