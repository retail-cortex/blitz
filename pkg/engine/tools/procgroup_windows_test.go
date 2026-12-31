// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Killing a command kills what it started too: cmd starts ping, which
// holds the output pipe open, so Wait returns only once both are gone
// (VE-46). Without the job, ping would run its 30 seconds.
func TestKillTakesTheWholeJob(t *testing.T) {
	var out bytes.Buffer
	var e *ExecEnv
	cmd, err := e.command(context.Background(), []string{"cmd", "/c", "ping -n 30 127.0.0.1"})
	require.NoError(t, err)
	cmd.Stdout = &out
	require.NoError(t, cmd.Start())
	time.Sleep(500 * time.Millisecond) // ping is running
	start := time.Now()
	require.NoError(t, killProcessGroup(cmd.Cmd))
	_ = cmd.Wait()
	assert.Less(t, time.Since(start), 10*time.Second, "the child outlived the kill")
}

// Releasing a finished command closes its job, killing anything it left.
func TestReleaseClosesTheJob(t *testing.T) {
	var e *ExecEnv
	cmd, err := e.command(context.Background(), []string{"cmd", "/c", "exit 0"})
	require.NoError(t, err)
	require.NoError(t, cmd.Run())
	_, held := jobs.Load(cmd.Cmd)
	assert.False(t, held, "released with the command")
}

// TestGuardArgvWindowsBatch verifies .cmd/.bat launchers are wrapped with
// ComSpec /d /c while regular executables and empty argvs pass through
// unchanged (Implements: ENV-02, ENV-04).
func TestGuardArgvWindowsBatch(t *testing.T) {
	t.Setenv("ComSpec", `C:\Windows\System32\cmd.exe`)

	cases := []struct {
		name string
		argv []string
		want []string
	}{
		{
			name: "empty argv unchanged",
			argv: nil,
			want: nil,
		},
		{
			name: "exe runs directly",
			argv: []string{`C:\tools\gopls.exe`, "serve"},
			want: []string{`C:\tools\gopls.exe`, "serve"},
		},
		{
			name: "cmd script wrapped with ComSpec /d /c",
			argv: []string{`C:\tools\pyright-langserver.cmd`, "--stdio"},
			want: []string{`C:\Windows\System32\cmd.exe`, "/d", "/c", `C:\tools\pyright-langserver.cmd`, "--stdio"},
		},
		{
			name: "uppercase BAT script wrapped case-insensitively",
			argv: []string{`C:\tools\SERVER.BAT`, "--stdio"},
			want: []string{`C:\Windows\System32\cmd.exe`, "/d", "/c", `C:\tools\SERVER.BAT`, "--stdio"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, childEnd, release, err := guardArgv(tc.argv)
			require.NoError(t, err)
			defer release()
			assert.Nil(t, childEnd)
			assert.Equal(t, tc.want, got)
		})
	}

	// Regular existing .cmd file keeps its path verbatim.
	dir := t.TempDir()
	script := filepath.Join(dir, "tool.cmd")
	require.NoError(t, os.WriteFile(script, []byte("@echo off\r\n"), 0o755))
	got, _, release, err := guardArgv([]string{script, "--stdio"})
	require.NoError(t, err)
	defer release()
	assert.Equal(t, []string{`C:\Windows\System32\cmd.exe`, "/d", "/c", script, "--stdio"}, got)
}
