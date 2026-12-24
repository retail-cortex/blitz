// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package images

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeTool puts an executable shell script called name on PATH.
func fakeTool(t *testing.T, dir, name, script string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
}

// On Linux the clipboard is read with wl-paste, else xclip; a tool that
// fails or prints nothing is skipped, and none at all is no image.
func TestReadClipboardLinux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	wantBytes := func(want string) func(*testing.T, []byte, error) {
		return func(t *testing.T, got []byte, err error) {
			t.Helper()
			require.NoError(t, err)
			assert.Equal(t, want, string(got))
		}
	}
	cases := []struct {
		name  string
		tools map[string]string
		check func(t *testing.T, got []byte, err error)
	}{
		{name: "wl-paste", tools: map[string]string{"wl-paste": "printf wl", "xclip": "printf xc"}, check: wantBytes("wl")},
		{name: "wl-paste fails", tools: map[string]string{"wl-paste": "exit 1", "xclip": "printf xc"}, check: wantBytes("xc")},
		{name: "wl-paste empty", tools: map[string]string{"wl-paste": "true", "xclip": "printf xc"}, check: wantBytes("xc")},
		{name: "xclip only", tools: map[string]string{"xclip": "printf xc"}, check: wantBytes("xc")},
		{name: "neither has an image", tools: map[string]string{"wl-paste": "exit 1", "xclip": "exit 1"}, check: wantNoClipboardImage},
		{name: "no tools", check: wantNoClipboardImage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			for tool, script := range tc.tools {
				fakeTool(t, bin, tool, script)
			}
			t.Setenv("PATH", bin)
			got, err := readClipboardForOS(context.Background(), "linux")
			tc.check(t, got, err)
		})
	}
}

func TestReadClipboardDarwinAndWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	wantBytes := func(want string) func(*testing.T, []byte, error) {
		return func(t *testing.T, got []byte, err error) {
			t.Helper()
			require.NoError(t, err)
			assert.Equal(t, want, string(got))
		}
	}
	darwinOK := "rest=${2#*POSIX file \\\"}; p=${rest%%\\\"*}; printf darwin-png > \"$p\""
	winOK := "rest=${4#*Save(\\'}; p=${rest%%\\'*}; printf win-png > \"$p\""
	cases := []struct {
		name  string
		goos  string
		tools map[string]string
		check func(t *testing.T, got []byte, err error)
	}{
		{name: "darwin writes png", goos: "darwin", tools: map[string]string{"osascript": darwinOK}, check: wantBytes("darwin-png")},
		{name: "darwin fails", goos: "darwin", tools: map[string]string{"osascript": "exit 1"}, check: wantNoClipboardImage},
		{name: "windows writes png", goos: "windows", tools: map[string]string{"powershell": winOK}, check: wantBytes("win-png")},
		{name: "windows fails", goos: "windows", tools: map[string]string{"powershell": "exit 1"}, check: wantNoClipboardImage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			for tool, script := range tc.tools {
				fakeTool(t, bin, tool, script)
			}
			t.Setenv("PATH", bin)
			got, err := readClipboardForOS(context.Background(), tc.goos)
			tc.check(t, got, err)
		})
	}
}

func TestReadClipboardDefaultNoTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	t.Setenv("PATH", t.TempDir())
	_, err := readClipboard(context.Background())
	assert.ErrorIs(t, err, ErrNoClipboardImage)
}

func wantNoClipboardImage(t *testing.T, _ []byte, err error) {
	t.Helper()
	assert.ErrorIs(t, err, ErrNoClipboardImage)
}

// viaTempFile returns what the command wrote to the file it was given, and
// no image when the command fails or writes nothing.
func TestViaTempFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses sh")
	}
	cases := map[string]struct {
		script string
		check  func(t *testing.T, got []byte, err error)
	}{
		"written": {
			script: `printf png > "$1"`,
			check: func(t *testing.T, got []byte, err error) {
				require.NoError(t, err)
				assert.Equal(t, "png", string(got))
			},
		},
		"fails":   {script: `printf png > "$1"; exit 1`, check: wantNoClipboardImage},
		"empty":   {script: `: > "$1"`, check: wantNoClipboardImage},
		"nothing": {script: `true`, check: wantNoClipboardImage},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var path string
			got, err := viaTempFile(context.Background(), func(p string) *exec.Cmd {
				path = p
				return exec.Command("sh", "-c", tc.script, "sh", p)
			})
			tc.check(t, got, err)
			assert.NoDirExists(t, filepath.Dir(path), "the temporary directory is removed")
		})
	}
}

// Without a temporary directory there's nothing to read the image into.
func TestViaTempFileNoTempDir(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	_, err := viaTempFile(context.Background(), func(string) *exec.Cmd { return exec.Command("true") })
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoClipboardImage)
}
