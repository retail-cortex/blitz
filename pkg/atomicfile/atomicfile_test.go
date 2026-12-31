// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWrite(t *testing.T) {
	tests := []struct {
		name string
		old  bool
		perm fs.FileMode
	}{
		{name: "new file owner-only", old: false, perm: 0o600},
		{name: "replace existing readable by others", old: true, perm: 0o644},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "SKILL.md")
			if tt.old {
				require.NoError(t, os.WriteFile(p, []byte("old"), 0o600))
			}
			require.NoError(t, Write(p, []byte("new"), tt.perm))
			data, err := os.ReadFile(p)
			require.NoError(t, err)
			assert.Equal(t, "new", string(data))
			if goruntime.GOOS != "windows" {
				info, err := os.Stat(p)
				require.NoError(t, err)
				assert.Equal(t, tt.perm, info.Mode().Perm())
			}
			entries, err := os.ReadDir(dir)
			require.NoError(t, err)
			assert.Len(t, entries, 1, "no temporary file left")
		})
	}

	t.Run("missing parent directory", func(t *testing.T) {
		assert.Error(t, Write(filepath.Join(t.TempDir(), "missing", "x"), nil, 0o600))
	})

	t.Run("target is an existing directory", func(t *testing.T) {
		dir := t.TempDir()
		taken := filepath.Join(dir, "taken")
		require.NoError(t, os.Mkdir(taken, 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(taken, "x"), nil, 0o600))
		assert.Error(t, Write(taken, []byte("x"), 0o600))
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Len(t, entries, 1, "no temporary file left on rename error")
	})
}

func TestMkdirWrite(t *testing.T) {
	t.Run("creates parent directories", func(t *testing.T) {
		base := t.TempDir()
		p := filepath.Join(base, "nested", "dir", "file.txt")
		require.NoError(t, MkdirWrite(p, []byte("hello"), 0o700, 0o600))
		data, err := os.ReadFile(p)
		require.NoError(t, err)
		assert.Equal(t, "hello", string(data))
		if goruntime.GOOS != "windows" {
			info, err := os.Stat(p)
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
			dinfo, err := os.Stat(filepath.Dir(p))
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o700), dinfo.Mode().Perm())
		}
	})

	t.Run("parent path is a file", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "file")
		require.NoError(t, os.WriteFile(file, nil, 0o600))
		assert.Error(t, MkdirWrite(filepath.Join(file, "child"), []byte("x"), 0o700, 0o600))
	})
}

func TestWriteJSON(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "f.json")
	require.NoError(t, WriteJSON(p, map[string]int{"a": 1}, 0o600))
	require.NoError(t, WriteJSON(p, map[string]int{"a": 2}, 0o600))

	data, err := os.ReadFile(p)
	require.NoError(t, err)
	assert.Equal(t, "{\n  \"a\": 2\n}\n", string(data))
	if goruntime.GOOS != "windows" {
		info, err := os.Stat(p)
		require.NoError(t, err)
		assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
	}

	t.Run("unmarshalable value", func(t *testing.T) {
		bad := filepath.Join(dir, "chan.json")
		assert.Error(t, WriteJSON(bad, make(chan int), 0o600))
		assert.NoFileExists(t, bad)
	})
}

type readJSONPayload struct {
	A int `json:"a"`
}

func TestReadJSONOrQuarantineSuccess(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, p string)
		wantOK  bool
		wantVal readJSONPayload
	}{
		{
			name:    "missing file",
			setup:   func(*testing.T, string) {},
			wantOK:  false,
			wantVal: readJSONPayload{},
		},
		{
			name: "valid JSON",
			setup: func(t *testing.T, p string) {
				require.NoError(t, os.WriteFile(p, []byte(`{"a":42}`), 0o600))
			},
			wantOK:  true,
			wantVal: readJSONPayload{A: 42},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "state.json")
			tc.setup(t, p)

			var got readJSONPayload
			ok, err := ReadJSONOrQuarantine(p, &got)
			require.NoError(t, err)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantVal, got)
		})
	}
}

func TestReadJSONOrQuarantineErrors(t *testing.T) {
	tests := []struct {
		name    string
		setup   func(t *testing.T, p string)
		wantErr string
	}{
		{
			name: "corrupt JSON when quarantine rename fails",
			setup: func(t *testing.T, p string) {
				require.NoError(t, os.WriteFile(p, []byte("{not json"), 0o600))
				// A non-empty directory at p+".damaged" blocks os.Rename on all platforms.
				damaged := p + ".damaged"
				require.NoError(t, os.Mkdir(damaged, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(damaged, "keep"), []byte("x"), 0o600))
			},
			wantErr: "damaged JSON in state.json (set aside)",
		},
		{
			name: "unreadable file",
			setup: func(t *testing.T, p string) {
				require.NoError(t, os.Mkdir(p, 0o700))
			},
			wantErr: "reading state.json",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "state.json")
			tc.setup(t, p)

			var got readJSONPayload
			ok, err := ReadJSONOrQuarantine(p, &got)
			assert.False(t, ok)
			assert.Equal(t, readJSONPayload{}, got)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestReadJSONOrQuarantineSetsAsideCorruptFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	require.NoError(t, os.WriteFile(p, []byte("{not json"), 0o600))

	var got readJSONPayload
	ok, err := ReadJSONOrQuarantine(p, &got)
	assert.False(t, ok)
	assert.Equal(t, readJSONPayload{}, got)
	require.ErrorContains(t, err, "damaged JSON in state.json (set aside)")
	assert.NoFileExists(t, p)

	data, rerr := os.ReadFile(p + ".damaged")
	require.NoError(t, rerr)
	assert.Equal(t, "{not json", string(data))
}

type fakeTempFile struct {
	name     string
	writeErr error
	chmodErr error
	syncErr  error
	closeErr error
	closed   bool
}

func (f *fakeTempFile) Name() string                { return f.name }
func (f *fakeTempFile) Write(p []byte) (int, error) { return len(p), f.writeErr }
func (f *fakeTempFile) Chmod(fs.FileMode) error     { return f.chmodErr }
func (f *fakeTempFile) Sync() error                 { return f.syncErr }
func (f *fakeTempFile) Close() error {
	f.closed = true
	return f.closeErr
}

func TestWriteTempFileErrors(t *testing.T) {
	tests := []struct {
		name    string
		file    func(name string) *fakeTempFile
		wantErr string
	}{
		{
			name:    "write error",
			file:    func(name string) *fakeTempFile { return &fakeTempFile{name: name, writeErr: errors.New("disk full")} },
			wantErr: "disk full",
		},
		{
			name: "chmod error",
			file: func(name string) *fakeTempFile {
				return &fakeTempFile{name: name, chmodErr: errors.New("chmod denied")}
			},
			wantErr: "chmod denied",
		},
		{
			name:    "sync error",
			file:    func(name string) *fakeTempFile { return &fakeTempFile{name: name, syncErr: errors.New("io error")} },
			wantErr: "io error",
		},
		{
			name: "close error",
			file: func(name string) *fakeTempFile {
				return &fakeTempFile{name: name, closeErr: errors.New("close failed")}
			},
			wantErr: "close failed",
		},
	}

	orig := createTemp
	t.Cleanup(func() { createTemp = orig })

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			ft := tc.file(filepath.Join(dir, ".tmp"))
			createTemp = func(string, string) (tempFile, error) { return ft, nil }

			err := Write(filepath.Join(dir, "out.txt"), []byte("hello"), 0o600)
			require.ErrorContains(t, err, tc.wantErr)
			assert.True(t, ft.closed)
		})
	}
}

func TestGuardTestWriteAndPathResolution(t *testing.T) {
	fakeHome := t.TempDir()
	fakeBlitz := filepath.Join(fakeHome, ".blitz")
	require.NoError(t, os.MkdirAll(fakeBlitz, 0o700))
	resolvedBlitz := ResolveGuardPath(fakeBlitz)

	assert.Equal(t, `C:\Users\dev\.blitz`, stripWindowsExtendedPrefix(`\\?\C:\Users\dev\.blitz`))
	assert.Equal(t, `\\srv\share\.blitz`, stripWindowsExtendedPrefix(`\\?\UNC\srv\share\.blitz`))
	assert.Equal(t, "", ResolveGuardPath("   "))

	cases := []struct {
		name            string
		path            string
		protected       string
		caseInsensitive bool
		wantErr         string
	}{
		{
			name:      "exact blitz dir blocked",
			path:      fakeBlitz,
			protected: resolvedBlitz,
			wantErr:   "refusing to write real user config",
		},
		{
			name:      "env toml inside blitz dir blocked",
			path:      filepath.Join(fakeBlitz, ".env.toml"),
			protected: resolvedBlitz,
			wantErr:   "refusing to write real user config",
		},
		{
			name:      "nonexistent nested workspace overlay blocked",
			path:      filepath.Join(fakeBlitz, "workspaces", "proj-1234", ".env.toml"),
			protected: resolvedBlitz,
			wantErr:   "refusing to write real user config",
		},
		{
			name:            "windows style case mismatch blocked",
			path:            filepath.Join(strings.ToUpper(fakeBlitz), ".ENV.TOML"),
			protected:       strings.ToLower(resolvedBlitz),
			caseInsensitive: true,
			wantErr:         "refusing to write real user config",
		},
		{
			name:      "sibling blitz-other allowed",
			path:      filepath.Join(fakeHome, ".blitz-other", ".env.toml"),
			protected: resolvedBlitz,
		},
		{
			name:      "temp dir allowed",
			path:      filepath.Join(t.TempDir(), ".env.toml"),
			protected: resolvedBlitz,
		},
		{
			name:      "empty protected dir allowed",
			path:      filepath.Join(fakeBlitz, ".env.toml"),
			protected: "",
		},
		{
			name:      "empty target path allowed",
			path:      "  ",
			protected: resolvedBlitz,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkProtectedPath(tc.path, tc.protected, tc.caseInsensitive, defaultHomeGuardHint)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestGuardTestWriteSymlinksAndAtomicOps(t *testing.T) {
	fakeHome := t.TempDir()
	fakeBlitz := filepath.Join(fakeHome, ".blitz")
	require.NoError(t, os.MkdirAll(fakeBlitz, 0o700))
	resolvedBlitz := ResolveGuardPath(fakeBlitz)

	t.Run("symlink and dangling symlink into protected dir blocked", func(t *testing.T) {
		outer := t.TempDir()
		link := filepath.Join(outer, "link-to-blitz")
		if err := os.Symlink(fakeBlitz, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		require.ErrorContains(t, GuardTestWriteDir(filepath.Join(link, ".env.toml"), resolvedBlitz, defaultHomeGuardHint), "refusing to write real user config")

		dangling := filepath.Join(outer, "dangling")
		require.NoError(t, os.Symlink(filepath.Join(fakeBlitz, "future", "sub"), dangling))
		require.ErrorContains(t, GuardTestWriteDir(filepath.Join(dangling, ".env.toml"), resolvedBlitz, defaultHomeGuardHint), "refusing to write real user config")
	})

	t.Run("atomicfile Write and MkdirWrite block real home blitz dir", func(t *testing.T) {
		realBlitz := RealHomeBlitzDir()
		if realBlitz == "" {
			t.Skip("no startup home directory")
		}
		target := filepath.Join(realBlitz, "never-created-by-test", "probe.json")
		require.ErrorContains(t, Write(target, []byte("x"), 0o600), "refusing to write real user config")
		require.ErrorContains(t, MkdirWrite(target, []byte("x"), 0o700, 0o600), "refusing to write real user config")
		assert.NoDirExists(t, filepath.Dir(target))

		t.Setenv(AllowRealConfigWriteEnv, "1")
		require.NoError(t, GuardTestWrite(target))
	})

	t.Run("ReadJSONOrQuarantine refuses to rename inside protected real blitz dir", func(t *testing.T) {
		dir := t.TempDir()
		savedPrimary, savedDirs := realHomeBlitzDir, realHomeBlitzDirs
		resolved := ResolveGuardPath(dir)
		realHomeBlitzDir = resolved
		realHomeBlitzDirs = []string{resolved}
		t.Cleanup(func() {
			realHomeBlitzDir = savedPrimary
			realHomeBlitzDirs = savedDirs
		})

		corrupt := filepath.Join(dir, "trust.json")
		require.NoError(t, os.WriteFile(corrupt, []byte("{bad"), 0o600))
		var dst readJSONPayload
		ok, err := ReadJSONOrQuarantine(corrupt, &dst)
		assert.False(t, ok)
		require.ErrorContains(t, err, "refusing to write real user config")
		assert.FileExists(t, corrupt)
		assert.NoFileExists(t, corrupt+".damaged")
	})

	t.Run("relative dangling link seam, root fallback, and boundary checks", func(t *testing.T) {
		assert.False(t, IsSameOrWithinDir("", resolvedBlitz, false))
		assert.False(t, IsSameOrWithinDir(resolvedBlitz, ".", false))
		root := filepath.VolumeName(resolvedBlitz) + string(filepath.Separator)
		assert.True(t, IsSameOrWithinDir(resolvedBlitz, root, goruntime.GOOS == "windows"))

		origEval, origReadlink := evalSymlinks, readlink
		t.Cleanup(func() {
			evalSymlinks = origEval
			readlink = origReadlink
		})

		danglingLink := filepath.Join(fakeHome, "other", "rel-link")
		readlink = func(p string) (string, error) {
			if p == danglingLink {
				return filepath.Join("..", ".blitz", "future"), nil
			}
			return "", os.ErrInvalid
		}
		got := ResolveGuardPath(filepath.Join(danglingLink, ".env.toml"))
		assert.Equal(t, filepath.Join(resolvedBlitz, "future", ".env.toml"), got)

		evalSymlinks = func(string) (string, error) { return "", os.ErrNotExist }
		readlink = func(string) (string, error) { return "", os.ErrInvalid }
		fallback := ResolveGuardPath(filepath.Join(fakeBlitz, "leaf.toml"))
		assert.Equal(t, stripWindowsExtendedPrefix(filepath.Join(fakeBlitz, "leaf.toml")), fallback)
	})
}

func TestGuardTestWriteStartupHomeCandidates(t *testing.T) {
	primaryHome := t.TempDir()
	msysHome := t.TempDir()
	profileHome := t.TempDir()

	primary, dirs := collectHomeBlitzDirs(primaryHome, func(k string) string {
		switch k {
		case "HOME":
			return msysHome
		case "USERPROFILE":
			return primaryHome // duplicate of primaryHome
		default:
			return ""
		}
	})
	assert.Equal(t, ResolveGuardPath(filepath.Join(primaryHome, ".blitz")), primary)
	assert.Equal(t, []string{
		ResolveGuardPath(filepath.Join(primaryHome, ".blitz")),
		ResolveGuardPath(filepath.Join(msysHome, ".blitz")),
	}, dirs)

	// Windows case-insensitive deduplication vs distinct third home.
	deduped := uniqueResolvedGuardDirs([]string{
		"   ",
		filepath.Join(primaryHome, ".blitz"),
		strings.ToUpper(filepath.Join(primaryHome, ".blitz")),
		filepath.Join(profileHome, ".blitz"),
	}, true)
	assert.Len(t, deduped, 2)

	savedPrimary, savedDirs := realHomeBlitzDir, realHomeBlitzDirs
	_, allThree := collectHomeBlitzDirs(primaryHome, func(k string) string {
		switch k {
		case "HOME":
			return msysHome
		case "USERPROFILE":
			return profileHome
		default:
			return ""
		}
	})
	realHomeBlitzDirs = allThree
	t.Cleanup(func() {
		realHomeBlitzDir = savedPrimary
		realHomeBlitzDirs = savedDirs
	})

	assert.Equal(t, savedPrimary, RealHomeBlitzDir(), "RealHomeBlitzDir keeps primary UserHomeDir compatibility")
	for _, h := range []string{primaryHome, msysHome, profileHome} {
		require.ErrorContains(t, GuardTestWrite(filepath.Join(h, ".blitz", ".env.toml")), "refusing to write real user config")
	}
	require.NoError(t, GuardTestWrite(filepath.Join(t.TempDir(), ".blitz", ".env.toml")))
	require.NoError(t, GuardTestWriteDirs("   ", allThree, defaultHomeGuardHint))
	require.NoError(t, GuardTestWriteDirs(filepath.Join(primaryHome, ".blitz", ".env.toml"), nil, defaultHomeGuardHint))
}
