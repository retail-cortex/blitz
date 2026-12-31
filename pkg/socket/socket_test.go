// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package socket

import (
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// shortTemp is a temporary directory short enough for a Unix socket path.
func shortTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "sk") // socket paths must be short
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// TestDefaultSocket checks $BLITZ_SOCKET wins and the home default otherwise.
func TestDefaultSocket(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BLITZ_SOCKET", "")
	assert.Equal(t, filepath.Join(home, ".blitz", "run", "blitz.sock"), DefaultSocket())
	t.Setenv("BLITZ_SOCKET", "~/x.sock")
	assert.Equal(t, filepath.Join(home, "x.sock"), DefaultSocket(), "the variable is expanded")
}

// TestListen checks the socket and its directory are private, a second
// listener is refused while the first answers, and a stale socket is replaced.
func TestListen(t *testing.T) {
	path := filepath.Join(shortTemp(t), "run", "b.sock")
	assert.False(t, Running(path), "nothing listens yet")

	l, err := Listen(path)
	require.NoError(t, err)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	dirInfo, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
	assert.True(t, Running(path))

	_, err = Listen(path)
	require.ErrorIs(t, err, ErrRunning)

	// A socket left behind by a service that died is replaced.
	l.(interface{ SetUnlinkOnClose(bool) }).SetUnlinkOnClose(false)
	require.NoError(t, l.Close())
	_, err = os.Lstat(path)
	require.NoError(t, err, "the stale socket stays on disk")
	l2, err := Listen(path)
	require.NoError(t, err)
	defer l2.Close()
	assert.True(t, Running(path))
}

// TestListenErrors checks Listen reports a directory it cannot create and a
// stale socket it cannot remove.
func TestListenErrors(t *testing.T) {
	dir := shortTemp(t)
	file := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	_, err := Listen(filepath.Join(file, "b.sock"))
	assert.Error(t, err, "a file where the directory should be")

	// A stale socket in a folder it can't be removed from.
	locked := filepath.Join(dir, "locked")
	l, err := Listen(filepath.Join(locked, "d.sock"))
	require.NoError(t, err)
	l.(interface{ SetUnlinkOnClose(bool) }).SetUnlinkOnClose(false)
	require.NoError(t, l.Close())
	require.NoError(t, os.Chmod(locked, 0o500))
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	_, err = Listen(filepath.Join(locked, "d.sock"))
	assert.ErrorContains(t, err, "removing stale socket")

	_, err = Listen(filepath.Join(dir, strings.Repeat("s", 200)+".sock"))
	assert.Error(t, err, "a socket path longer than the OS allows")
}

// Listen never removes a file that isn't a socket, and leaves the mode of
// a folder it didn't create (N26 pkg-small-2#21).
func TestListenLeavesOthersAlone(t *testing.T) {
	dir := shortTemp(t)
	require.NoError(t, os.Chmod(dir, 0o755))
	for name, create := range map[string]func(string) error{
		"a file":   func(p string) error { return os.WriteFile(p, []byte("notes"), 0o600) },
		"a folder": func(p string) error { return os.Mkdir(p, 0o700) },
		"a link":   func(p string) error { return os.Symlink(filepath.Join(dir, "elsewhere"), p) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "-"))
			require.NoError(t, create(path))
			_, err := Listen(path)
			assert.ErrorContains(t, err, "isn't a socket")
			_, err = os.Lstat(path)
			assert.NoError(t, err, "still there")
		})
	}
	l, err := Listen(filepath.Join(dir, "b.sock"))
	require.NoError(t, err)
	defer l.Close()
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), "the folder was there: its mode is kept")
}

// TestClient checks the client reaches an HTTP server on the socket.
func TestClient(t *testing.T) {
	path := filepath.Join(shortTemp(t), "c.sock")
	l, err := Listen(path)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })

	resp, err := Client(path).Get(BaseURL + "/x")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Equal(t, "ok", string(body))
}

// Each request names the program's front end, unless it names one
// already; with none set, nothing is added (spec_054_active_installs
// AI-02).
func TestClientNamesTheFrontEnd(t *testing.T) {
	path := filepath.Join(shortTemp(t), "n.sock")
	l, err := Listen(path)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.Header.Get(ClientHeader))
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { srv.Close() })
	saved := Front
	t.Cleanup(func() { Front = saved })

	get := func(named string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, BaseURL+"/x", nil)
		require.NoError(t, err)
		if named != "" {
			req.Header.Set(ClientHeader, named)
		}
		resp, err := Client(path).Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return string(body)
	}
	Front = ""
	assert.Equal(t, "", get(""))
	Front = "cli"
	assert.Equal(t, "cli", get(""))
	assert.Equal(t, "vscode", get("vscode"), "a request that names its own keeps it")
}

func failOnMode(target os.FileMode, msg string, fallback func(string, os.FileMode) error) func(string, os.FileMode) error {
	return func(p string, mode os.FileMode) error {
		if mode == target {
			return errors.New(msg)
		}
		return fallback(p, mode)
	}
}

func TestListenRestrictErrors(t *testing.T) {
	orig := restrict
	t.Cleanup(func() { restrict = orig })

	tests := []struct {
		name     string
		failMode os.FileMode
		wantErr  string
	}{
		{name: "directory chmod fails", failMode: 0o700, wantErr: "chmod dir failed"},
		{name: "socket chmod fails", failMode: 0o600, wantErr: "chmod sock failed"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(shortTemp(t), "newdir", "b.sock")
			restrict = failOnMode(tc.failMode, tc.wantErr, orig)

			l, err := Listen(path)
			assert.Nil(t, l)
			require.ErrorContains(t, err, tc.wantErr)
			assert.False(t, Running(path))
		})
	}
}

func TestWindowsRestrictAndIsSocket(t *testing.T) {
	origGOOS := goos
	t.Cleanup(func() { goos = origGOOS })

	t.Run("defaultRestrict is a no-op on windows", func(t *testing.T) {
		goos = "windows"
		require.NoError(t, defaultRestrict(filepath.Join(t.TempDir(), "missing"), 0o600))
	})

	tests := []struct {
		name string
		os   string
		mode fs.FileMode
		want bool
	}{
		{name: "windows irregular is socket", os: "windows", mode: fs.ModeIrregular, want: true},
		{name: "linux irregular is not socket", os: "linux", mode: fs.ModeIrregular, want: false},
		{name: "unix mode socket", os: "darwin", mode: fs.ModeSocket, want: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			goos = tc.os
			assert.Equal(t, tc.want, isSocket(tc.mode))
		})
	}
}

func TestRealSocketBlockedDuringTests(t *testing.T) {
	realBlitz := atomicfile.RealHomeBlitzDir()
	if realBlitz == "" {
		t.Skip("no startup home directory")
	}
	realSock := filepath.Join(realBlitz, "run", "blitz.sock")
	assert.False(t, Running(realSock))
	_, err := Listen(realSock)
	require.ErrorContains(t, err, "refusing to write real user config")
	_, err = Client(realSock).Get(BaseURL + "/x")
	require.ErrorContains(t, err, "refusing to write real user config")
}
