// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build windows

package tools

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// outsideDir is a directory the sandbox doesn't let commands write in:
// in the home folder, not the temporary one (which is writable).
func outsideDir(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	d, err := os.MkdirTemp(home, "blitz-sandbox-test-")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// The sandbox lets commands write in the workspace and nowhere else, not
// even in its read-only folders; deleting counts as writing; reading
// anywhere still works.
func TestWindowsSandboxConfinesWrites(t *testing.T) {
	ws, outside := t.TempDir(), outsideDir(t)
	ro := filepath.Join(ws, "ro")
	require.NoError(t, os.Mkdir(ro, 0o755))
	keep := filepath.Join(outside, "keep.txt")
	require.NoError(t, os.WriteFile(keep, []byte("kept"), 0o644))

	osb, err := NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired, WritableDirs: []string{ws}, ReadOnlyDirs: []string{ro}})
	require.NoError(t, err)
	require.True(t, osb.Active(), osb.Status())
	assert.Contains(t, osb.Status(), sandboxLimits)
	ps := realPowerShell(t)
	env := &ExecEnv{Sandbox: osb, Dir: ws, Shell: ps}
	run := func(command string) (string, int) {
		t.Helper()
		cmd, err := env.shellCommand(t.Context(), command)
		require.NoError(t, err)
		cmd.Dir = ws
		out, _ := cmd.CombinedOutput()
		return string(out), cmd.ProcessState.ExitCode()
	}
	q := func(p string) string { return "'" + strings.ReplaceAll(p, "'", "''") + "'" }

	out, code := run("Set-Content -Path " + q(filepath.Join(ws, "a.txt")) + " -Value hi; New-Item -ItemType Directory " + q(filepath.Join(ws, "sub")) + " | Out-Null; Set-Content -Path " + q(filepath.Join(ws, "sub", "b.txt")) + " -Value hi")
	require.Equal(t, 0, code, out)
	assert.FileExists(t, filepath.Join(ws, "sub", "b.txt"))

	out, code = run("cmd /c \"echo native> " + filepath.Join(ws, "c.txt") + "\"")
	assert.Equal(t, 0, code, out)
	assert.FileExists(t, filepath.Join(ws, "c.txt"), "native programs write in the workspace too")

	out, code = run("Set-Content -Path " + q(filepath.Join(outside, "x.txt")) + " -Value no")
	assert.NotEqual(t, 0, code, out)
	assert.NoFileExists(t, filepath.Join(outside, "x.txt"), "written outside the workspace")

	out, code = run("Remove-Item -Force " + q(keep))
	assert.NotEqual(t, 0, code, out)
	assert.FileExists(t, keep, "deleted outside the workspace")

	out, code = run("Set-Content -Path " + q(filepath.Join(ro, "y.txt")) + " -Value no")
	assert.NotEqual(t, 0, code, out)
	assert.NoFileExists(t, filepath.Join(ro, "y.txt"), "written in a read-only folder")

	out, code = run("Get-Content " + q(keep))
	assert.Equal(t, 0, code, out)
	assert.Contains(t, out, "kept", "reading is not limited")
}

// The sandbox's ACL entries are made once: opening it again finds them.
func TestWindowsSandboxACEsAreKept(t *testing.T) {
	ws := t.TempDir()
	sid, err := sandboxSID()
	require.NoError(t, err)
	_, err = NewOSSandbox(OSSandboxSpec{Mode: SandboxRequired, WritableDirs: []string{ws}})
	require.NoError(t, err)
	again, err := sandboxSID()
	require.NoError(t, err)
	assert.True(t, sid.Equals(again), "the same SID")
	require.NoError(t, ensureACE(ws, sid, windows.GRANT_ACCESS))
}

// Windows' writable folders outside the workspace are the temporary one
// and the tools' caches, which exist once asked for.
func TestWindowsWritableDirs(t *testing.T) {
	dirs := DefaultShellWritableDirs()
	require.NotEmpty(t, dirs)
	local := os.Getenv("LOCALAPPDATA")
	for _, d := range dirs {
		assert.NotEqual(t, strings.ToLower(filepath.Clean(local)), strings.ToLower(filepath.Clean(d)), "not all of LOCALAPPDATA")
	}
	assert.DirExists(t, filepath.Join(local, "go-build"))
}

// Commands run in PowerShell by default here.
func TestWindowsDefaultShellIsPowerShell(t *testing.T) {
	sh, err := ResolveCommandShell("")
	require.NoError(t, err)
	assert.Equal(t, ShellPowerShell, sh.Kind)
}

// Implements: SEC-08 — ShellWSL delegates wsl.exe --exec invocations to
// Bubblewrap inside WSL (skipping the Windows restricted token so WslService
// COM/RPC calls succeed) while still confining non-WSL Windows subprocesses
// (MCP stdio servers, Args-based plugin hooks) with the restricted token.
func TestWindowsNativeSandboxWSLSkipsRestrictedToken(t *testing.T) {
	withWSLProbe(t, func(_ context.Context, _ string, _ []string) ([]byte, error) {
		return []byte("/home/ryan\n"), nil
	})
	prevApply := applyRestrictedToken
	t.Cleanup(func() { applyRestrictedToken = prevApply })

	var restrictedCmds []string
	applyRestrictedToken = func(cmd *exec.Cmd, sid *windows.SID) (func(), error) {
		require.NotNil(t, sid, "sandbox SID must be initialized")
		restrictedCmds = append(restrictedCmds, strings.Join(cmd.Args, " "))
		return func() {}, nil
	}

	spec := OSSandboxSpec{
		Mode: SandboxRequired,
		WritableDirs: []string{
			t.TempDir(),
			`\\wsl.localhost\Ubuntu-24.04\home\ryan\repo`,
		},
		ShellKind: ShellWSL,
		WSLDistro: "Ubuntu-24.04",
		WSLPath:   `C:\Windows\System32\wsl.exe`,
	}
	prep := nativePrepare(spec)
	require.NotNil(t, prep, "nativePrepare must still confine non-WSL Windows children")

	osb, err := NewOSSandbox(spec)
	require.NoError(t, err)
	assert.True(t, osb.Active())
	require.NotNil(t, osb.prepare)
	assert.Contains(t, osb.Status(), "network blocked")
	assert.NotContains(t, osb.Status(), sandboxLimits)

	// wsl.exe --exec ... skips the Windows restricted token.
	wslCmd := exec.Command(`C:\Windows\System32\wsl.exe`, "-d", "Ubuntu-24.04", "--exec", "bwrap", "--", "bash", "-c", "echo hi")
	done, err := osb.prepareCmd(wslCmd)
	require.NoError(t, err)
	assert.Nil(t, done, "wsl.exe --exec must not get a Windows restricted token")
	assert.Empty(t, restrictedCmds, "wsl.exe --exec must not invoke applyRestrictedToken")

	// Native Windows children (including non-WSL tools passing --exec and
	// wsl.exe without --exec) must receive a restricted token.
	for _, tc := range []struct {
		name string
		argv []string
	}{
		{"mcp stdio server", []string{"mcp-server.exe", "--stdio"}},
		{"non-wsl tool with --exec", []string{"mytool.exe", "--exec", "foo"}},
		{"wsl without --exec", []string{`C:\Windows\System32\wsl.exe`, "--", "bash", "-c", "id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := len(restrictedCmds)
			cmd := exec.Command(tc.argv[0], tc.argv[1:]...)
			release, err := osb.prepareCmd(cmd)
			require.NoError(t, err)
			require.NotNil(t, release)
			defer release()
			assert.Len(t, restrictedCmds, before+1, "native Windows command must be confined with a restricted token")
		})
	}
}
