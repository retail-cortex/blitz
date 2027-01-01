// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBwrapArgs(t *testing.T) {
	ws := t.TempDir()
	ro := filepath.Join(ws, "vendor-ro")
	os.Mkdir(ro, 0o755)
	writeFile(t, filepath.Join(ws, ".git", "config"), "[core]\n")
	writeFile(t, filepath.Join(ws, ".git", "hooks", "pre-commit.sample"), "#!/bin/sh\n")
	writeFile(t, filepath.Join(ws, ".git", "modules", "sub", "config"), "[core]\n")
	spec := OSSandboxSpec{WritableDirs: []string{ws, "/definitely/missing"}, ReadOnlyDirs: []string{ro}}

	args := bwrapArgs("bwrap", spec, []string{ws + "/.env"}, []string{ws + "/secrets"})
	joined := strings.Join(args, " ")
	for _, want := range []string{
		"bwrap --die-with-parent --ro-bind / / --dev-bind /dev /dev",
		"--bind " + ws + " " + ws,
		"--ro-bind " + ro + " " + ro,
		"--ro-bind /dev/null " + ws + "/.env",
		"--tmpfs " + ws + "/secrets --remount-ro " + ws + "/secrets",
		"--unshare-net",
		// git's config and hooks stay the person's (SH-23b).
		"--ro-bind " + ws + "/.git/config " + ws + "/.git/config",
		"--ro-bind " + ws + "/.git/hooks " + ws + "/.git/hooks",
		"--ro-bind " + ws + "/.git/modules/sub/config " + ws + "/.git/modules/sub/config",
	} {
		t.Run(want, func(t *testing.T) {
			assert.Contains(t, joined, want, "args missing %q:\n%s", want, joined)
		})
	}
	assert.NotContains(t, joined, "/definitely/missing", "missing writable dir should be skipped (bwrap fails on it)")
	assert.Equal(t, "--", args[len(args)-1], "args must end with --")
	// Order: read-only and masks come after writable binds so they win.
	assert.LessOrEqual(t, slices.Index(args, "--bind"), slices.Index(args, ro), "read-only bind must follow writable binds")
	spec.AllowNetwork = true
	assert.NotContains(t, strings.Join(bwrapArgs("bwrap", spec, nil, nil), " "), "--unshare-net", "network should be shared when allowed")
}

// expandBlocked resolves blocked-path patterns to concrete existing paths
// with a fresh scan, since bubblewrap can only mask paths, not patterns.
func expandBlocked(spec OSSandboxSpec) (files, dirs []string) {
	return newBlockedScan(spec).expand()
}

func TestExpandBlocked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	ws := t.TempDir()
	writeFile(t, filepath.Join(ws, ".env"), "x")
	writeFile(t, filepath.Join(ws, "deep", "a", "server.pem"), "x")
	writeFile(t, filepath.Join(ws, "node_modules", "pkg", ".env"), "x") // skipped dir
	writeFile(t, filepath.Join(ws, "ok.txt"), "x")
	writeFile(t, filepath.Join(home, ".ssh", "id_ed25519"), "x")

	m, err := NewPathMatcher([]string{".env", "*.pem", "~/.ssh"}, []string{ws})
	require.NoError(t, err)
	files, dirs := expandBlocked(OSSandboxSpec{WritableDirs: []string{ws}, Blocked: m})
	joined := strings.Join(append(files, dirs...), ",")
	for _, want := range []string{filepath.Join(ws, ".env"), filepath.Join(ws, "deep", "a", "server.pem"), filepath.Join(home, ".ssh")} {
		t.Run(want, func(t *testing.T) {
			assert.Contains(t, joined, want, "expected %s blocked; got %s", want, joined)
		})
	}
	assert.NotContains(t, joined, "ok.txt", "unexpected entries: %s", joined)
	assert.NotContains(t, joined, filepath.Join(ws, "node_modules", "pkg", ".env"), "a blocked name under node_modules is skipped in blocked scan")
	assert.Contains(t, dirs, filepath.Join(home, ".ssh"), "~/.ssh should be masked as a directory")
	f, d := expandBlocked(OSSandboxSpec{WritableDirs: []string{ws}})
	assert.Equal(t, 0, len(f)+len(d), "no matcher -> nothing blocked")
}

// TestBwrapArgsScratchIsolation verifies bubblewrap blocks global and workspace
// scratches by default, mounts ONLY the current workspace's scratches read-only
// when explicitly opted in, and never mounts global or other workspaces'
// scratches (Implements: SCR-13).
func TestBwrapArgsScratchIsolation(t *testing.T) {
	base, err := canonicalDir(t.TempDir())
	require.NoError(t, err)
	blitzDir := filepath.Join(base, ".blitz")
	wsDir := filepath.Join(base, "proj-a")
	otherDir := filepath.Join(base, "proj-b")
	customGlobal := filepath.Join(base, "custom-global-scratches")
	require.NoError(t, os.MkdirAll(wsDir, 0o755))
	require.NoError(t, os.MkdirAll(otherDir, 0o755))

	cfg := config.DefaultConfig()
	cfg.Dir = blitzDir
	cfg.Tools.WorkspaceDir = wsDir
	cfg.Scratches.GlobalDir = customGlobal

	defaultGlobal := filepath.Join(blitzDir, "scratches")
	wsScratch := config.WorkspaceScratchDir(cfg.Dir, wsDir)
	otherScratch := config.WorkspaceScratchDir(cfg.Dir, otherDir)
	writeFile(t, filepath.Join(customGlobal, "g.txt"), "global")
	writeFile(t, filepath.Join(defaultGlobal, "d.txt"), "default-global")
	writeFile(t, filepath.Join(wsScratch, "w.sql"), "select 1;")
	writeFile(t, filepath.Join(otherScratch, "o.sql"), "select 2;")

	m, err := NewPathMatcher(blockedPathsForConfig(cfg, nil), []string{wsDir})
	require.NoError(t, err)

	baseSpec := OSSandboxSpec{
		WritableDirs:        []string{wsDir},
		Blocked:             m,
		WorkspaceScratchDir: wsScratch,
		GlobalScratchDir:    customGlobal,
	}
	files, dirs := expandBlocked(baseSpec)
	assert.Contains(t, dirs, customGlobal)
	assert.Contains(t, dirs, defaultGlobal)
	assert.Contains(t, dirs, wsScratch)
	assert.Contains(t, dirs, otherScratch)

	// Default: every scratch directory is masked with a read-only empty tmpfs.
	defArgs := strings.Join(bwrapArgs("bwrap", baseSpec, files, dirs), " ")
	for _, d := range []string{customGlobal, defaultGlobal, wsScratch, otherScratch} {
		assert.Contains(t, defArgs, "--tmpfs "+d+" --remount-ro "+d)
		assert.NotContains(t, defArgs, "--ro-bind "+d+" "+d)
		assert.NotContains(t, defArgs, "--bind "+d+" "+d)
	}

	// Opt-in read-only mount: only wsScratch is --ro-bind mounted; never writable;
	// global and other workspaces' scratches remain masked.
	optInSpec := baseSpec
	optInSpec.ScratchReadOnlyDir = wsScratch
	optInArgs := strings.Join(bwrapArgs("bwrap", optInSpec, files, dirs), " ")
	assert.NotContains(t, optInArgs, "--tmpfs "+wsScratch)
	assert.Contains(t, optInArgs, "--ro-bind "+wsScratch+" "+wsScratch)
	assert.NotContains(t, optInArgs, "--bind "+wsScratch+" "+wsScratch)
	for _, d := range []string{customGlobal, defaultGlobal, otherScratch} {
		assert.Contains(t, optInArgs, "--tmpfs "+d+" --remount-ro "+d)
		assert.NotContains(t, optInArgs, "--ro-bind "+d+" "+d)
	}

	// Attempting to mount global or another workspace's scratches is rejected.
	for name, rejected := range map[string]string{
		"custom global scratches": customGlobal,
		"other workspace":         otherScratch,
	} {
		t.Run(name, func(t *testing.T) {
			badSpec := baseSpec
			badSpec.ScratchReadOnlyDir = rejected
			badArgs := strings.Join(bwrapArgs("bwrap", badSpec, files, dirs), " ")
			assert.Contains(t, badArgs, "--tmpfs "+rejected+" --remount-ro "+rejected)
			assert.NotContains(t, badArgs, "--ro-bind "+rejected+" "+rejected)
		})
	}
}
