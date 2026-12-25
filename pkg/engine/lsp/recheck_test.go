// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package lsp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestManagerProactiveStatusAndRecheck verifies proactive binary detection via
// SetResolver (exposing ResolvedPath and Source before launch), immediate
// StateMissing reporting on OpenDocument/Status, and clearing cached failures
// via Recheck and RecheckAll (Implements: ENV-02, ENV-04).
func TestManagerProactiveStatusAndRecheck(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	goFile := filepath.Join(dir, "main.go")
	pyFile := filepath.Join(dir, "app.py")
	require.NoError(t, os.WriteFile(goFile, []byte("package main\nfunc Foo() {}\n"), 0o644))
	require.NoError(t, os.WriteFile(pyFile, []byte("x = 1\n"), 0o644))

	var goInstalled atomic.Bool
	var pyInstalled atomic.Bool
	var resolveErr atomic.Bool
	var launchCalls atomic.Int32

	f := &fakeServer{answer: func(_ *fakeServer, method string, _ json.RawMessage) (any, string) {
		if method == "initialize" {
			return map[string]any{"capabilities": map[string]any{}}, ""
		}
		return nil, ""
	}}
	fakeLaunch := f.launcher()

	launch := func(ctx context.Context, root string, argv, env []string) (Process, error) {
		launchCalls.Add(1)
		if len(argv) > 0 && argv[0] == "gopls" && !goInstalled.Load() {
			return nil, &NotInstalledError{Command: "gopls"}
		}
		if len(argv) > 0 && argv[0] == "pyright-langserver" && !pyInstalled.Load() {
			return nil, &NotInstalledError{Command: "pyright-langserver"}
		}
		return fakeLaunch(ctx, root, argv, env)
	}

	servers := []Server{
		{Language: "go", Command: []string{"gopls"}, Extensions: []string{".go"}},
		{Language: "python", Command: []string{"pyright-langserver", "--stdio"}, Extensions: []string{".py"}},
	}
	m := NewManager(dir, servers, launch)
	t.Cleanup(m.Close)

	m.SetResolver(func(language string, command []string) (string, string, error) {
		if resolveErr.Load() && language == "python" {
			return "", "none", errors.New("resolver boom")
		}
		switch language {
		case "go":
			if goInstalled.Load() {
				return "/sandbox/bin/gopls", "blitz_sandbox", nil
			}
			return "", "none", &NotInstalledError{Command: command[0]}
		case "python":
			if pyInstalled.Load() {
				return "/usr/local/bin/pyright-langserver", "system_path", nil
			}
			return "", "none", nil
		default:
			return "", "none", nil
		}
	})

	statusByLang := func() map[string]ServerStatus {
		out := make(map[string]ServerStatus)
		for _, st := range m.Status() {
			out[st.Language] = st
		}
		return out
	}

	// Proactive MISSING detection before any launch attempt.
	st := statusByLang()
	assert.Equal(t, StateMissing, st["go"].State)
	assert.Equal(t, "none", st["go"].Source)
	assert.Empty(t, st["go"].ResolvedPath)
	assert.Equal(t, InstallHint("go"), st["go"].Install)
	assert.Contains(t, st["go"].Err, "gopls isn't installed")

	assert.Equal(t, StateMissing, st["python"].State)
	assert.Equal(t, InstallHint("python"), st["python"].Install)
	assert.Zero(t, launchCalls.Load(), "proactive Status must not launch servers")

	// OpenDocument also sees proactive StateMissing without launching.
	info := m.OpenDocument(context.Background(), "w1", goFile, "package main\n", 1)
	assert.Equal(t, StateMissing, info.State)
	assert.Equal(t, InstallHint("go"), info.Install)
	assert.Zero(t, launchCalls.Load())

	// Non-NotInstalled resolver error surfaces as StateFailed.
	resolveErr.Store(true)
	st = statusByLang()
	assert.Equal(t, StateFailed, st["python"].State)
	assert.Contains(t, st["python"].Err, "resolver boom")
	resolveErr.Store(false)

	// Trigger cached launch failures for both go and python.
	_, err = m.For(context.Background(), goFile)
	require.Error(t, err)
	_, err = m.For(context.Background(), pyFile)
	require.Error(t, err)
	assert.EqualValues(t, 2, launchCalls.Load())

	// Simulate installing gopls: before Recheck, cached failure still blocks For.
	goInstalled.Store(true)
	_, err = m.For(context.Background(), goFile)
	require.Error(t, err, "cached failure persists until Recheck")
	assert.EqualValues(t, 2, launchCalls.Load())

	// Recheck("go") clears only go's cached failure; Status immediately reflects idle + sandbox path.
	m.Recheck("go")
	st = statusByLang()
	assert.Equal(t, StateIdle, st["go"].State)
	assert.Equal(t, "/sandbox/bin/gopls", st["go"].ResolvedPath)
	assert.Equal(t, "blitz_sandbox", st["go"].Source)
	assert.Empty(t, st["go"].Err)
	assert.Equal(t, StateMissing, st["python"].State, "other language failure untouched")

	// Immediate launch succeeds and transitions to StateReady with ResolvedPath and Source.
	_, err = m.For(context.Background(), goFile)
	require.NoError(t, err)
	st = statusByLang()
	assert.Equal(t, StateReady, st["go"].State)
	assert.Equal(t, "/sandbox/bin/gopls", st["go"].ResolvedPath)
	assert.Equal(t, "blitz_sandbox", st["go"].Source)

	// Install python and clear all failures via Recheck("") -> delegates to RecheckAll.
	pyInstalled.Store(true)
	m.Recheck("")
	st = statusByLang()
	assert.Equal(t, StateIdle, st["python"].State)
	assert.Equal(t, "/usr/local/bin/pyright-langserver", st["python"].ResolvedPath)
	assert.Equal(t, "system_path", st["python"].Source)
	assert.Equal(t, StateReady, st["go"].State, "running server stays ready across RecheckAll")

	// Empty command edge case in missingStateFromResolve.
	emptyState, emptyErr := missingStateFromResolve(Server{Language: "x"}, "", "none", nil)
	assert.Equal(t, StateMissing, emptyState)
	assert.Error(t, emptyErr)
}
