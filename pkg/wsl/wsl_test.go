// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package wsl

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const sampleWSLUNCPath = `\\wsl.localhost\Ubuntu-24.04\home\ryan\repo`

func encodeUTF16LE(s string, withBOM bool) []byte {
	u16 := utf16.Encode([]rune(s))
	offset := 0
	if withBOM {
		offset = 2
	}
	out := make([]byte, offset+len(u16)*2)
	if withBOM {
		out[0], out[1] = 0xFF, 0xFE
	}
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(out[offset+i*2:offset+i*2+2], v)
	}
	return out
}

func TestValidDistro(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "simple", input: "Ubuntu", want: true},
		{name: "versioned", input: "Ubuntu-24.04", want: true},
		{name: "underscores and digits", input: "OracleLinux_9_1", want: true},
		{name: "empty", input: "", want: false},
		{name: "dot", input: ".", want: false},
		{name: "dotdot", input: "..", want: false},
		{name: "leading dash flag", input: "--user", want: false},
		{name: "short dash flag", input: "-d", want: false},
		{name: "spaces", input: "Ubuntu 24", want: false},
		{name: "injection flags", input: "Ubuntu --user root", want: false},
		{name: "slash", input: "Ubuntu/root", want: false},
		{name: "backslash", input: `Ubuntu\root`, want: false},
		{name: "semicolon", input: "Ubuntu;id", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ValidDistro(tc.input))
		})
	}
}

func TestParseSpec(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		raw        string
		wantDistro string
		wantOK     bool
	}{
		{name: "bare wsl", raw: "wsl", wantDistro: "", wantOK: true},
		{name: "upper WSL", raw: "WSL", wantDistro: "", wantOK: true},
		{name: "wsl.exe", raw: "wsl.exe", wantDistro: "", wantOK: true},
		{name: "mixed case WSL.EXE with spaces", raw: "  WsL.ExE  ", wantDistro: "", wantOK: true},
		{name: "distro spec", raw: "wsl:Ubuntu-24.04", wantDistro: "Ubuntu-24.04", wantOK: true},
		{name: "upper prefix preserves distro case", raw: "  WSL:Debian_12  ", wantDistro: "Debian_12", wantOK: true},
		{name: "empty after colon", raw: "wsl:", wantDistro: "", wantOK: false},
		{name: "space after colon", raw: "wsl: Ubuntu", wantDistro: "", wantOK: false},
		{name: "flag injection in distro", raw: "wsl:Ubuntu --user root", wantDistro: "", wantOK: false},
		{name: "leading dash distro", raw: "wsl:--exec", wantDistro: "", wantOK: false},
		{name: "dotdot distro", raw: "wsl:..", wantDistro: "", wantOK: false},
		{name: "wsl.exe with colon rejected", raw: "wsl.exe:Ubuntu", wantDistro: "", wantOK: false},
		{name: "bash not wsl", raw: "bash", wantDistro: "", wantOK: false},
		{name: "pwsh not wsl", raw: "pwsh", wantDistro: "", wantOK: false},
		{name: "empty", raw: "", wantDistro: "", wantOK: false},
		{name: "whitespace only", raw: "   ", wantDistro: "", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			distro, ok := ParseSpec(tc.raw)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantDistro, distro)
		})
	}
}

func TestToWSLPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		winPath    string
		wantPath   string
		wantDistro string
		wantOK     bool
	}{
		{name: "drive backslash", winPath: `C:\Users\ryan\repo`, wantPath: "/mnt/c/Users/ryan/repo", wantOK: true},
		{name: "drive forward slash", winPath: "C:/Users/ryan/repo", wantPath: "/mnt/c/Users/ryan/repo", wantOK: true},
		{name: "drive mixed slashes with trailing", winPath: `D:\work/sub\`, wantPath: "/mnt/d/work/sub", wantOK: true},
		{name: "lowercase drive root backslash", winPath: `c:\`, wantPath: "/mnt/c", wantOK: true},
		{name: "uppercase drive root slash", winPath: "Z:/", wantPath: "/mnt/z", wantOK: true},
		{name: "drive path with spaces and dotdot", winPath: `C:\Program Files\App\..\Tools`, wantPath: "/mnt/c/Program Files/Tools", wantOK: true},
		{name: "unc wsl.localhost backslash", winPath: sampleWSLUNCPath, wantPath: "/home/ryan/repo", wantDistro: "Ubuntu-24.04", wantOK: true},
		{name: "unc wsl$ backslash", winPath: `\\wsl$\Ubuntu-24.04\home\ryan\repo`, wantPath: "/home/ryan/repo", wantDistro: "Ubuntu-24.04", wantOK: true},
		{name: "unc wsl.localhost forward slash", winPath: "//wsl.localhost/Debian/etc/hosts", wantPath: "/etc/hosts", wantDistro: "Debian", wantOK: true},
		{name: "unc wsl$ forward slash", winPath: "//wsl$/Alpine/var/log", wantPath: "/var/log", wantDistro: "Alpine", wantOK: true},
		{name: "unc uppercase host", winPath: `\\WSL.LOCALHOST\Ubuntu\tmp`, wantPath: "/tmp", wantDistro: "Ubuntu", wantOK: true},
		{name: "unc root without trailing slash", winPath: `\\wsl.localhost\Ubuntu-24.04`, wantPath: "/", wantDistro: "Ubuntu-24.04", wantOK: true},
		{name: "unc root with trailing slash", winPath: `\\wsl.localhost\Ubuntu-24.04\`, wantPath: "/", wantDistro: "Ubuntu-24.04", wantOK: true},
		{name: "unc missing distro", winPath: `\\wsl.localhost\`, wantOK: false},
		{name: "unc host only", winPath: `\\wsl.localhost`, wantOK: false},
		{name: "unc invalid distro", winPath: `\\wsl.localhost\bad distro\home`, wantOK: false},
		{name: "non-wsl unc share", winPath: `\\fileserver\share\repo`, wantOK: false},
		{name: "relative backslash", winPath: `foo\bar`, wantOK: false},
		{name: "relative forward slash", winPath: "foo/bar", wantOK: false},
		{name: "drive-relative rejected", winPath: "C:relative", wantOK: false},
		{name: "posix path rejected", winPath: "/home/ryan/repo", wantOK: false},
		{name: "empty rejected", winPath: "", wantOK: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotPath, gotDistro, gotOK := ToWSLPath(tc.winPath)
			assert.Equal(t, tc.wantOK, gotOK)
			assert.Equal(t, tc.wantPath, gotPath)
			assert.Equal(t, tc.wantDistro, gotDistro)
		})
	}
}

func TestFromWSLPath(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		wslPath string
		distro  string
		want    string
	}{
		{name: "mnt drive nested", wslPath: "/mnt/c/Users/ryan/repo", distro: "Ubuntu", want: `C:\Users\ryan\repo`},
		{name: "mnt drive root", wslPath: "/mnt/c", distro: "", want: `C:\`},
		{name: "mnt drive root with slash", wslPath: "/mnt/d/", distro: "", want: `D:\`},
		{name: "mnt non-drive folder with distro", wslPath: "/mnt/cdrom/data", distro: "Ubuntu", want: `\\wsl.localhost\Ubuntu\mnt\cdrom\data`},
		{name: "mnt non-drive folder without distro", wslPath: "/mnt/cdrom/data", distro: "", want: "/mnt/cdrom/data"},
		{name: "native linux path with distro", wslPath: "/home/ryan/repo", distro: "Ubuntu-24.04", want: sampleWSLUNCPath},
		{name: "native linux root with distro", wslPath: "/", distro: "Ubuntu-24.04", want: `\\wsl.localhost\Ubuntu-24.04`},
		{name: "native linux path without distro", wslPath: "/home/ryan/repo", distro: "", want: "/home/ryan/repo"},
		{name: "relative path unchanged", wslPath: "relative/path", distro: "Ubuntu", want: "relative/path"},
		{name: "empty unchanged", wslPath: "", distro: "Ubuntu", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, FromWSLPath(tc.wslPath, tc.distro))
		})
	}
}

func TestPathRoundTrip(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		winPath string
	}{
		{name: "drive file", winPath: `C:\Users\ryan\repo\main.go`},
		{name: "drive root", winPath: `C:\`},
		{name: "unc distro file", winPath: sampleWSLUNCPath},
		{name: "unc distro root", winPath: `\\wsl.localhost\Ubuntu-24.04`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wslPath, distro, ok := ToWSLPath(tc.winPath)
			require.True(t, ok)
			assert.Equal(t, tc.winPath, FromWSLPath(wslPath, distro))
		})
	}
}

func TestParseListOutput(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  []byte
		want []string
	}{
		{name: "empty", raw: nil, want: nil},
		{name: "utf8 lf", raw: []byte("Ubuntu-24.04\nDebian\n\n"), want: []string{"Ubuntu-24.04", "Debian"}},
		{name: "utf8 crlf with spaces", raw: []byte("  Ubuntu-24.04 \r\n\r\n  Alpine\t\r\n"), want: []string{"Ubuntu-24.04", "Alpine"}},
		{name: "utf8 with bom", raw: append([]byte{0xEF, 0xBB, 0xBF}, []byte("Ubuntu\r\nDebian\r\n")...), want: []string{"Ubuntu", "Debian"}},
		{name: "utf16le with bom", raw: encodeUTF16LE("Ubuntu-24.04\r\nDebian\r\n\r\n", true), want: []string{"Ubuntu-24.04", "Debian"}},
		{name: "utf16le without bom", raw: encodeUTF16LE("Ubuntu\r\ndocker-desktop\r\n", false), want: []string{"Ubuntu", "docker-desktop"}},
		{name: "utf16le odd trailing byte ignored", raw: append(encodeUTF16LE("Ubuntu\r\n", false), 0x00), want: []string{"Ubuntu"}},
		{name: "blank lines only", raw: []byte(" \r\n\t\n"), want: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, ParseListOutput(tc.raw))
		})
	}
}

func stubWSLSeams(t *testing.T, goos string, exists func(string) bool, runner func(context.Context, string, []string, []string) ([]byte, error)) {
	t.Helper()
	origGOOS, origExists, origRunner := currentGOOS, fileExists, listRunner
	if goos != "" {
		currentGOOS = func() string { return goos }
	}
	if exists != nil {
		fileExists = exists
	}
	if runner != nil {
		listRunner = runner
	}
	t.Cleanup(func() {
		currentGOOS = origGOOS
		fileExists = origExists
		listRunner = origRunner
	})
}

func TestFindExe(t *testing.T) {
	t.Run("windows SystemRoot hit", func(t *testing.T) {
		root := t.TempDir()
		exePath := filepath.Join(root, "System32", "wsl.exe")
		require.NoError(t, os.MkdirAll(filepath.Dir(exePath), 0o755))
		require.NoError(t, os.WriteFile(exePath, []byte("stub"), 0o600))
		t.Setenv("SystemRoot", root)
		stubWSLSeams(t, "windows", isRegularFile, nil)

		got, err := FindExe(func(string) (string, error) {
			return "", errors.New("should not call lookPath")
		})
		require.NoError(t, err)
		assert.Equal(t, exePath, got)
	})

	t.Run("windows SystemRoot dir ignored falls back to lookPath", func(t *testing.T) {
		root := t.TempDir()
		dirPath := filepath.Join(root, "System32", "wsl.exe")
		require.NoError(t, os.MkdirAll(dirPath, 0o755))
		t.Setenv("SystemRoot", root)
		stubWSLSeams(t, "windows", isRegularFile, nil)

		got, err := FindExe(func(name string) (string, error) {
			if name == "wsl.exe" {
				return `C:\custom\wsl.exe`, nil
			}
			return "", exec.ErrNotFound
		})
		require.NoError(t, err)
		assert.Equal(t, `C:\custom\wsl.exe`, got)
	})

	t.Run("windows WINDIR fallback", func(t *testing.T) {
		t.Setenv("SystemRoot", "")
		t.Setenv("WINDIR", `C:\Windows`)
		want := filepath.Join(`C:\Windows`, "System32", "wsl.exe")
		stubWSLSeams(t, "windows", func(p string) bool { return p == want }, nil)

		got, err := FindExe(func(string) (string, error) { return "", exec.ErrNotFound })
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("non-windows falls back to wsl", func(t *testing.T) {
		stubWSLSeams(t, "linux", nil, nil)
		got, err := FindExe(func(name string) (string, error) {
			if name == "wsl" {
				return "/usr/bin/wsl", nil
			}
			return "", exec.ErrNotFound
		})
		require.NoError(t, err)
		assert.Equal(t, "/usr/bin/wsl", got)
	})

	t.Run("not found returns error", func(t *testing.T) {
		stubWSLSeams(t, "linux", nil, nil)
		_, err := FindExe(func(string) (string, error) { return "", exec.ErrNotFound })
		require.Error(t, err)
		assert.ErrorIs(t, err, exec.ErrNotFound)
	})
}

func TestListDistros(t *testing.T) {
	t.Run("parses output and sets WSL_UTF8=1", func(t *testing.T) {
		t.Setenv("SystemRoot", `C:\Windows`)
		t.Setenv("WSL_UTF8", "0")
		wantExe := filepath.Join(`C:\Windows`, "System32", "wsl.exe")
		var gotExe string
		var gotArgs []string
		var gotEnv []string

		stubWSLSeams(t, "windows",
			func(p string) bool { return p == wantExe },
			func(_ context.Context, exe string, args, env []string) ([]byte, error) {
				gotExe, gotArgs, gotEnv = exe, args, env
				return []byte("Ubuntu-24.04\r\nDebian\r\n"), nil
			},
		)

		distros, err := ListDistros(context.Background())
		require.NoError(t, err)
		assert.Equal(t, []string{"Ubuntu-24.04", "Debian"}, distros)
		assert.Equal(t, wantExe, gotExe)
		assert.Equal(t, []string{"--list", "--quiet"}, gotArgs)
		assert.Contains(t, gotEnv, "WSL_UTF8=1")
		assert.NotContains(t, gotEnv, "WSL_UTF8=0")
	})

	t.Run("command error propagates", func(t *testing.T) {
		t.Setenv("SystemRoot", `C:\Windows`)
		wantExe := filepath.Join(`C:\Windows`, "System32", "wsl.exe")
		boom := errors.New("wsl service unavailable")
		stubWSLSeams(t, "windows",
			func(p string) bool { return p == wantExe },
			func(context.Context, string, []string, []string) ([]byte, error) {
				return nil, boom
			},
		)

		_, err := ListDistros(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, boom)
	})

	t.Run("missing executable propagates error", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		stubWSLSeams(t, "linux", nil, nil)

		_, err := ListDistros(context.Background())
		require.Error(t, err)
		assert.ErrorIs(t, err, exec.ErrNotFound)
	})
}

func TestMergeWSLENV(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		env     []string
		entries []string
		want    []string
	}{
		{
			name:    "appends new WSLENV when absent",
			env:     []string{"PATH=/usr/bin", "TERM=xterm-256color"},
			entries: []string{"TERM/u", "COLORTERM/u", "LANG/u"},
			want:    []string{"PATH=/usr/bin", "TERM=xterm-256color", "WSLENV=TERM/u:COLORTERM/u:LANG/u"},
		},
		{
			name:    "merges into existing WSLENV without duplicating keys",
			env:     []string{"FOO=bar", "WSLENV=TERM/u:GOPATH/l", "BAZ=1"},
			entries: []string{"TERM/w", "term/u", "COLORTERM/u", "GOOGLE_APPLICATION_CREDENTIALS/p"},
			want:    []string{"FOO=bar", "WSLENV=TERM/u:GOPATH/l:COLORTERM/u:GOOGLE_APPLICATION_CREDENTIALS/p", "BAZ=1"},
		},
		{
			name:    "case-insensitive key lookup consolidates duplicate WSLENV entries",
			env:     []string{"wslenv=TERM/u", "WSLENV=LANG/u:TERM/w"},
			entries: []string{"COLORTERM/u"},
			want:    []string{"WSLENV=TERM/u:LANG/u:COLORTERM/u"},
		},
		{
			name:    "ignores blank or flag-only entries",
			env:     []string{"A=1"},
			entries: []string{"", "  ", "/u", "TERM/u"},
			want:    []string{"A=1", "WSLENV=TERM/u"},
		},
		{
			name:    "empty entries with empty existing drops empty WSLENV",
			env:     []string{"A=1", "WSLENV="},
			entries: []string{"", "  "},
			want:    []string{"A=1"},
		},
		{
			name:    "no entries leaves env unchanged",
			env:     []string{"A=1"},
			entries: nil,
			want:    []string{"A=1"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			orig := append([]string(nil), tc.env...)
			got := MergeWSLENV(tc.env, tc.entries...)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, orig, tc.env, "input env must not be mutated")
		})
	}
}

func TestScrubWSLENV(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		env      []string
		patterns []string
		want     []string
	}{
		{
			name:     "removes matching secret entries case-insensitively",
			env:      []string{"PATH=/bin", "WSLENV=TERM/u:OPENAI_API_KEY/u:aws_session_token/w:GOOGLE_APPLICATION_CREDENTIALS/p:LANG/u"},
			patterns: []string{"*_API_KEY", "AWS_SESSION_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS"},
			want:     []string{"PATH=/bin", "WSLENV=TERM/u:LANG/u"},
		},
		{
			name:     "drops WSLENV completely when all entries scrubbed",
			env:      []string{"PATH=/bin", "WSLENV=OPENAI_API_KEY/u:ANTHROPIC_API_KEY"},
			patterns: []string{"*_API_KEY"},
			want:     []string{"PATH=/bin"},
		},
		{
			name:     "preserves lowercase wslenv key when non-empty",
			env:      []string{"wslenv=TERM/u:MY_SECRET/u"},
			patterns: []string{"*_SECRET"},
			want:     []string{"wslenv=TERM/u"},
		},
		{
			name:     "empty patterns returns copy",
			env:      []string{"WSLENV=MY_SECRET/u"},
			patterns: nil,
			want:     []string{"WSLENV=MY_SECRET/u"},
		},
		{
			name:     "invalid glob pattern ignored safely",
			env:      []string{"WSLENV=TERM/u:BAD_SECRET/u"},
			patterns: []string{"[invalid", "*_SECRET"},
			want:     []string{"WSLENV=TERM/u"},
		},
		{
			name:     "no WSLENV entry passes through unchanged",
			env:      []string{"PATH=/bin", "OPENAI_API_KEY=secret"},
			patterns: []string{"*_API_KEY"},
			want:     []string{"PATH=/bin", "OPENAI_API_KEY=secret"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			orig := append([]string(nil), tc.env...)
			got := ScrubWSLENV(tc.env, tc.patterns)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, orig, tc.env, "input env must not be mutated")
		})
	}
}

func TestSetEnvVar(t *testing.T) {
	t.Parallel()
	assert.Equal(t, []string{"A=1", "WSL_UTF8=1"}, setEnvVar([]string{"A=1"}, "WSL_UTF8", "1"))
	assert.Equal(t, []string{"WSL_UTF8=1", "A=1"}, setEnvVar([]string{"wsl_utf8=0", "WSL_UTF8=2", "A=1"}, "WSL_UTF8", "1"))
}

func TestRunListCommandExecutesHelper(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := runListCommand(ctx, "wsl.exe", []string{"--list", "--quiet"}, os.Environ())
	require.Error(t, err)
}

func FuzzParseListOutput(f *testing.F) {
	f.Add([]byte("Ubuntu-24.04\nDebian\n"))
	f.Add(encodeUTF16LE("Ubuntu\r\nAlpine\r\n", true))
	f.Add(encodeUTF16LE("Ubuntu\r\n", false))
	f.Add([]byte{0xFF, 0xFE, 0x00})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		got := ParseListOutput(data)
		for _, d := range got {
			if strings.TrimSpace(d) == "" {
				t.Fatalf("empty distro in %q", got)
			}
		}
	})
}
