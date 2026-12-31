// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool { return &v }

func makeFakeBinary(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755))
}

func testSandboxConfig(t *testing.T, preferSandbox *bool, versions map[string]string) (*config.Config, string, string) {
	t.Helper()
	root := t.TempDir()
	toolsDir := filepath.Join(root, "tools")
	binDir := filepath.Join(root, "bin")
	cfg := &config.Config{
		Toolchain: config.ToolchainConfig{
			PreferSandbox: preferSandbox,
			ToolsDir:      toolsDir,
			BinDir:        binDir,
			Versions:      versions,
		},
	}
	return cfg, toolsDir, binDir
}

func stateByID(t *testing.T, states []ToolState, id ToolID) ToolState {
	t.Helper()
	for _, s := range states {
		if s.Spec.ID == id {
			return s
		}
	}
	t.Fatalf("tool %q not found in states", id)
	return ToolState{}
}

// TestCheckWorkspaceSandboxVsSystem verifies sandbox vs system PATH precedence,
// version pin matching/mismatching, installed version discovery, and
// prerequisite checks (Implements: ENV-01, ENV-02, ENV-04).
func TestCheckWorkspaceSandboxVsSystem(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	writeWorkspaceFile(t, ws, "go.mod", "module demo\n\ngo 1.23\n")
	writeWorkspaceFile(t, ws, "package.json", `{"name":"demo"}`)
	writeWorkspaceFile(t, ws, ".nvmrc", "22.14.0\n")
	writeWorkspaceFile(t, ws, "DESCRIPTION", "Package: demo\n")

	cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)

	// Install node 20.11.0 and 22.14.0 in sandbox, link 20.11.0 in binDir.
	node20 := filepath.Join(toolsDir, "node", "20.11.0", "bin", "node")
	node22 := filepath.Join(toolsDir, "node", "22.14.0", "bin", "node")
	makeFakeBinary(t, node20)
	makeFakeBinary(t, node22)
	require.NoError(t, atomicSymlink(node20, filepath.Join(binDir, "node")))

	// Install starpls 0.1.22 in sandbox.
	starplsBin := filepath.Join(toolsDir, "starpls", "0.1.22", "bin", "starpls")
	makeFakeBinary(t, starplsBin)
	require.NoError(t, atomicSymlink(starplsBin, filepath.Join(binDir, "starpls")))

	// Install R languageserver into sandbox r-libs.
	writeWorkspaceFile(t, filepath.Join(toolsDir, "r-libs"), "languageserver/DESCRIPTION", "Package: languageserver\nVersion: 0.3.16\n")

	sysBins := map[string]string{
		"node":    "/usr/local/bin/node",
		"gopls":   "/usr/local/bin/gopls",
		"R":       "/usr/local/bin/R",
		"Rscript": "/usr/local/bin/Rscript",
	}
	mgr := &Manager{
		OS: "linux",
		LookPath: func(file string) (string, error) {
			if p, ok := sysBins[file]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		CommandRunner: func(_ context.Context, name string, _ []string, _ []string, _ string) ([]byte, error) {
			if name == "/usr/local/bin/node" {
				return []byte("v20.10.0\n"), nil
			}
			if name == "/usr/local/bin/Rscript" {
				return []byte("0.3.15"), nil
			}
			return nil, errors.New("unexpected command")
		},
	}

	states, err := mgr.CheckWorkspace(ws, cfg)
	require.NoError(t, err)
	require.Len(t, states, 9)

	// node: pinned to 22.14.0 via .nvmrc -> resolves pinned sandbox binary directly.
	nodeState := stateByID(t, states, ToolNode)
	assert.True(t, nodeState.Detected)
	assert.Equal(t, StatusReady, nodeState.Status)
	assert.Equal(t, SourceBlitzSandbox, nodeState.Source)
	assert.Equal(t, node22, nodeState.BinaryPath)
	assert.Equal(t, "22.14.0", nodeState.ActiveVersion)
	assert.Equal(t, "22.14.0", nodeState.PinnedVersion)
	assert.Equal(t, ".nvmrc", nodeState.PinSource)
	assert.Equal(t, []string{"20.11.0", "22.14.0"}, nodeState.InstalledVersions)

	// gopls: missing from sandbox, found on system PATH, but prerequisite "go" missing.
	goplsState := stateByID(t, states, ToolGopls)
	assert.True(t, goplsState.Detected)
	assert.Equal(t, StatusReady, goplsState.Status)
	assert.Equal(t, SourceSystemPath, goplsState.Source)
	assert.Equal(t, "/usr/local/bin/gopls", goplsState.BinaryPath)
	assert.Equal(t, "go", goplsState.PrerequisiteMissing)

	// typescript-language-server: missing binary, but node prerequisite is satisfied by sandbox.
	tsState := stateByID(t, states, ToolTypeScriptLS)
	assert.Equal(t, StatusMissing, tsState.Status)
	assert.Equal(t, SourceNone, tsState.Source)
	assert.Empty(t, tsState.PrerequisiteMissing)

	// r-languageserver: sandbox r-libs wins when PreferSandbox is true.
	rState := stateByID(t, states, ToolRLanguageServer)
	assert.True(t, rState.Detected)
	assert.Equal(t, StatusReady, rState.Status)
	assert.Equal(t, SourceBlitzSandbox, rState.Source)
	assert.Equal(t, "0.3.16", rState.ActiveVersion)

	// Flip PreferSandbox to false: system PATH wins for node (20.10.0 vs pinned 22.14.0 -> mismatch) and R (0.3.15).
	cfg.Toolchain.PreferSandbox = boolPtr(false)
	sysStates, err := mgr.CheckWorkspace(ws, cfg)
	require.NoError(t, err)

	sysNode := stateByID(t, sysStates, ToolNode)
	assert.Equal(t, SourceSystemPath, sysNode.Source)
	assert.Equal(t, "/usr/local/bin/node", sysNode.BinaryPath)
	assert.Equal(t, "20.10.0", sysNode.ActiveVersion)
	assert.Equal(t, StatusVersionMismatch, sysNode.Status)

	sysR := stateByID(t, sysStates, ToolRLanguageServer)
	assert.Equal(t, SourceSystemPath, sysR.Source)
	assert.Equal(t, "0.3.15", sysR.ActiveVersion)
}

// TestCheckWorkspaceVersionMismatchSandbox verifies mismatch status when a
// pinned version is absent from sandbox even though another version is linked
// (Implements: ENV-02, ENV-04).
func TestCheckWorkspaceVersionMismatchSandbox(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	writeWorkspaceFile(t, ws, ".nvmrc", "23.5.0\n")

	cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)
	node20 := filepath.Join(toolsDir, "node", "20.11.0", "bin", "node")
	makeFakeBinary(t, node20)
	require.NoError(t, atomicSymlink(node20, filepath.Join(binDir, "node")))

	mgr := &Manager{
		OS: "linux",
		LookPath: func(string) (string, error) {
			return "", errors.New("not found")
		},
	}

	states, err := mgr.CheckWorkspace(ws, cfg)
	require.NoError(t, err)
	nodeState := stateByID(t, states, ToolNode)
	assert.Equal(t, StatusVersionMismatch, nodeState.Status)
	assert.Equal(t, SourceBlitzSandbox, nodeState.Source)
	assert.Equal(t, "20.11.0", nodeState.ActiveVersion)
	assert.Equal(t, "23.5.0", nodeState.PinnedVersion)
}

// TestResolvePathAndTopLevelHelpers verifies LookPath, CheckWorkspace, and
// BuildEnv package-level helpers as well as prefix version matching
// (Implements: ENV-02, ENV-04).
func TestResolvePathAndTopLevelHelpers(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), map[string]string{
		"node":             "22",
		"r-languageserver": "0.3",
	})

	node22 := filepath.Join(toolsDir, "node", "22.14.0", "bin", "node")
	makeFakeBinary(t, node22)
	writeWorkspaceFile(t, filepath.Join(toolsDir, "r-languageserver", "0.3.16"), "languageserver/DESCRIPTION", "Package: languageserver\nVersion: 0.3.16\n")

	// Major version pin "22" matches installed "22.14.0".
	gotPath, gotSource := LookPath("node", ws, cfg)
	assert.Equal(t, node22, gotPath)
	assert.Equal(t, SourceBlitzSandbox, gotSource)

	unknownPath, unknownSource := LookPath("unknown-tool", ws, cfg)
	assert.Empty(t, unknownPath)
	assert.Equal(t, SourceNone, unknownSource)

	// Top-level CheckWorkspace runs cleanly.
	states, err := CheckWorkspace(ws, cfg)
	require.NoError(t, err)
	assert.Len(t, states, 9)
	nodeState := stateByID(t, states, ToolNode)
	assert.Equal(t, StatusReady, nodeState.Status)
	assert.Equal(t, "22.14.0", nodeState.ActiveVersion)

	// Top-level BuildEnv prepends pinned node bin dir + binDir to PATH and pinned r-lib + r-libs to R_LIBS_USER.
	baseEnv := []string{
		"HOME=/home/dev",
		"PATH=/usr/bin" + string(os.PathListSeparator) + binDir,
		"R_LIBS_USER=/usr/lib/R/site-library",
	}
	built := BuildEnv(ws, cfg, baseEnv)
	// Base slice must not be mutated.
	assert.Equal(t, "PATH=/usr/bin"+string(os.PathListSeparator)+binDir, baseEnv[1])

	envMap := parseEnvSlice(built)
	wantPath := strings.Join([]string{
		filepath.Dir(node22),
		binDir,
		"/usr/bin",
	}, string(os.PathListSeparator))
	assert.Equal(t, wantPath, envMap["PATH"])

	wantRLibs := strings.Join([]string{
		filepath.Join(toolsDir, "r-languageserver", "0.3.16"),
		filepath.Join(toolsDir, "r-libs"),
		"/usr/lib/R/site-library",
	}, string(os.PathListSeparator))
	assert.Equal(t, wantRLibs, envMap["R_LIBS_USER"])
}

// TestBuildEnvPreferSandboxDisabledAndMissingVars verifies BuildEnv leaves
// baseEnv unchanged when PreferSandbox is false and adds PATH/R_LIBS_USER when
// absent (Implements: ENV-02, ENV-04).
func TestBuildEnvPreferSandboxDisabledAndMissingVars(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()

	cfgOff, _, _ := testSandboxConfig(t, boolPtr(false), nil)
	base := []string{"FOO=bar", "PATH=/usr/bin"}
	gotOff := BuildEnv(ws, cfgOff, base)
	assert.Equal(t, base, gotOff)

	cfgOn, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)
	gotEmpty := BuildEnv(ws, cfgOn, []string{"ONLY=one"})
	envMap := parseEnvSlice(gotEmpty)
	assert.Equal(t, binDir, envMap["PATH"])
	assert.Equal(t, filepath.Join(toolsDir, "r-libs"), envMap["R_LIBS_USER"])

	// Windows case-insensitive Path key update.
	winMgr := &Manager{OS: "windows"}
	winEnv := winMgr.BuildEnv(ws, cfgOn, []string{`Path=C:\Windows`})
	assert.True(t, strings.HasPrefix(winEnv[0], "PATH="+binDir))
}

// TestResolveEdgeCasesAndProbes verifies R fallback resolution, gopls/non-semver
// version probing, external binDir symlinks, prerequisite detection, and
// malformed version entries (Implements: ENV-01, ENV-02, ENV-04).
func TestResolveEdgeCasesAndProbes(t *testing.T) {
	t.Parallel()

	t.Run("R fallback and system probe branches", func(t *testing.T) {
		t.Parallel()
		ws := t.TempDir()
		cfg, toolsDir, _ := testSandboxConfig(t, boolPtr(true), map[string]string{"r-languageserver": "0.3.16"})

		// Versioned R dir without Version: line falls back to directory version name.
		writeWorkspaceFile(t, filepath.Join(toolsDir, "r-languageserver", "0.3.16"), "languageserver/DESCRIPTION", "Package: languageserver\n")

		rOnlyMgr := &Manager{
			OS: "linux",
			LookPath: func(file string) (string, error) {
				if file == "R" {
					return "/usr/bin/R", nil
				}
				return "", errors.New("missing")
			},
		}
		states, err := rOnlyMgr.CheckWorkspace(ws, cfg)
		require.NoError(t, err)
		rState := stateByID(t, states, ToolRLanguageServer)
		assert.Equal(t, SourceBlitzSandbox, rState.Source)
		assert.Equal(t, "0.3.16", rState.ActiveVersion)
		assert.Equal(t, StatusReady, rState.Status)

		// PreferSandbox false with missing system Rscript falls back to sandbox.
		cfg.Toolchain.PreferSandbox = boolPtr(false)
		states, err = rOnlyMgr.CheckWorkspace(ws, cfg)
		require.NoError(t, err)
		assert.Equal(t, SourceBlitzSandbox, stateByID(t, states, ToolRLanguageServer).Source)

		// PreferSandbox true with empty sandbox falls back to system Rscript.
		cfgEmpty, _, _ := testSandboxConfig(t, boolPtr(true), nil)
		sysRMgr := &Manager{
			OS: "linux",
			LookPath: func(file string) (string, error) {
				if file == "R" || file == "Rscript" {
					return "/usr/bin/" + file, nil
				}
				return "", errors.New("missing")
			},
			CommandRunner: func(_ context.Context, _ string, _ []string, _ []string, _ string) ([]byte, error) {
				return []byte("0.3.16\n"), nil
			},
		}
		states, err = sysRMgr.CheckWorkspace(ws, cfgEmpty)
		require.NoError(t, err)
		assert.Equal(t, SourceSystemPath, stateByID(t, states, ToolRLanguageServer).Source)

		// Rscript failure leaves r-languageserver missing.
		sysRMgr.CommandRunner = func(context.Context, string, []string, []string, string) ([]byte, error) {
			return nil, errors.New("not installed")
		}
		states, err = sysRMgr.CheckWorkspace(ws, cfgEmpty)
		require.NoError(t, err)
		assert.Equal(t, StatusMissing, stateByID(t, states, ToolRLanguageServer).Status)
	})

	t.Run("probeBinaryVersion gopls and error cases", func(t *testing.T) {
		t.Parallel()
		ws := t.TempDir()
		cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), map[string]string{
			"gopls":   "0.16.2",
			"starpls": "0.1.22",
			"pnpm":    "9.15.4",
		})
		// Non-symlink binary placed directly in binDir (extractVersionFromLink returns "").
		makeFakeBinary(t, filepath.Join(binDir, "pnpm"))
		// Invalid directory name and non-dir file under toolsDir/node are ignored.
		require.NoError(t, os.MkdirAll(filepath.Join(toolsDir, "node", "bad dir"), 0o755))
		writeWorkspaceFile(t, filepath.Join(toolsDir, "node"), "README.txt", "ignore")

		var gotGoplsArgs []string
		mgr := &Manager{
			OS: "linux",
			LookPath: func(file string) (string, error) {
				if file == "gopls" || file == "starpls" {
					return "/usr/bin/" + file, nil
				}
				return "", errors.New("missing")
			},
			CommandRunner: func(_ context.Context, name string, args []string, _ []string, _ string) ([]byte, error) {
				if name == "/usr/bin/gopls" {
					gotGoplsArgs = args
					return []byte("golang.org/x/tools/gopls v0.16.2\n"), nil
				}
				return nil, errors.New("probe failed")
			},
		}
		states, err := mgr.CheckWorkspace(ws, cfg)
		require.NoError(t, err)
		assert.Equal(t, []string{"version"}, gotGoplsArgs)
		assert.Equal(t, StatusReady, stateByID(t, states, ToolGopls).Status)
		assert.Equal(t, "0.16.2", stateByID(t, states, ToolGopls).ActiveVersion)
		// Unverifiable system version defaults ready; unversioned sandbox binary without matching version is mismatch.
		assert.Equal(t, StatusReady, stateByID(t, states, ToolStarpls).Status)
		assert.Equal(t, StatusVersionMismatch, stateByID(t, states, ToolPnpm).Status)
		assert.Equal(t, "node", stateByID(t, states, ToolTypeScriptLS).PrerequisiteMissing)
		assert.Equal(t, "node", stateByID(t, states, ToolTypeScript).PrerequisiteMissing)

		// Non-semver fallback output parsing and invalid version helpers.
		assert.Equal(t, "nightly", parseVersionOutput("nightly\ncommit abc"))
		assert.False(t, versionMatches("", "1.0.0"))
		assert.True(t, versionMatches("1.0.0", "latest"))
		assert.Empty(t, findSandboxRLangServerVersion(t.TempDir(), "../bad"))
		p, _ := mgr.findPinnedSandboxBinary(toolsDir, ToolSpec{ID: ToolNode, BinaryName: "node"}, "../bad")
		assert.Empty(t, p)
		assert.Equal(t, -1, findEnvIndex([]string{"NOEQUALS"}, "PATH", false))
	})
}

// TestExecutableCandidatesAndWindowsCmdResolution verifies Windows candidate
// extension discovery (.cmd, .exe, .bat, base) across sandbox binDir, pinned
// sandbox versions, and simulated Windows system PATH (Implements: ENV-01, ENV-02, ENV-04).
func TestExecutableCandidatesAndWindowsCmdResolution(t *testing.T) {
	t.Parallel()

	candCases := []struct {
		name string
		base string
		goos string
		want []string
	}{
		{name: "empty base", base: "", goos: "windows", want: nil},
		{name: "linux bare name", base: "pyright-langserver", goos: "linux", want: []string{"pyright-langserver"}},
		{name: "darwin bare name", base: "npm", goos: "darwin", want: []string{"npm"}},
		{name: "windows bare name", base: "pyright-langserver", goos: "windows", want: []string{"pyright-langserver.cmd", "pyright-langserver.exe", "pyright-langserver.bat", "pyright-langserver"}},
		{name: "windows already exe", base: "node.exe", goos: "windows", want: []string{"node.exe"}},
		{name: "windows already cmd uppercase", base: "NPM.CMD", goos: "windows", want: []string{"NPM.CMD"}},
		{name: "windows already bat", base: "tool.bat", goos: "windows", want: []string{"tool.bat"}},
	}
	for _, tc := range candCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, executableCandidates(tc.base, tc.goos))
		})
	}

	t.Run("sandbox pyright-langserver.cmd and system PATH precedence", func(t *testing.T) {
		t.Parallel()
		ws := t.TempDir()
		writeWorkspaceFile(t, ws, "pyproject.toml", "[project]\nname='demo'\n")

		cfg, toolsDir, binDir := testSandboxConfig(t, boolPtr(true), nil)

		// Install pyright 1.1.390 with Windows .cmd launcher in sandbox.
		pyrightCmd := filepath.Join(toolsDir, "pyright", "1.1.390", "bin", "pyright-langserver.cmd")
		makeFakeBinary(t, pyrightCmd)
		require.NoError(t, atomicSymlink(pyrightCmd, filepath.Join(binDir, "pyright-langserver.cmd")))

		// Install node.exe in sandbox to satisfy node prerequisite.
		nodeExe := filepath.Join(toolsDir, "node", "22.14.0", "bin", "node.exe")
		makeFakeBinary(t, nodeExe)
		require.NoError(t, atomicSymlink(nodeExe, filepath.Join(binDir, "node.exe")))

		sysBins := map[string]string{
			"pyright-langserver.cmd":         `C:\Users\dev\AppData\Roaming\npm\pyright-langserver.cmd`,
			"typescript-language-server.cmd": `C:\Users\dev\AppData\Roaming\npm\typescript-language-server.cmd`,
			"go.exe":                         `C:\Program Files\Go\bin\go.exe`,
		}
		mgr := &Manager{
			OS: "windows",
			LookPath: func(file string) (string, error) {
				if p, ok := sysBins[file]; ok {
					return p, nil
				}
				return "", errors.New("not found")
			},
		}

		// Sandbox binDir pyright-langserver.cmd wins when PreferSandbox is true.
		states, err := mgr.CheckWorkspace(ws, cfg)
		require.NoError(t, err)

		pyState := stateByID(t, states, ToolPyright)
		assert.True(t, pyState.Detected)
		assert.Equal(t, StatusReady, pyState.Status)
		assert.Equal(t, SourceBlitzSandbox, pyState.Source)
		assert.Equal(t, filepath.Join(binDir, "pyright-langserver.cmd"), pyState.BinaryPath)
		assert.Equal(t, "1.1.390", pyState.ActiveVersion)
		assert.Equal(t, []string{"1.1.390"}, pyState.InstalledVersions)
		assert.Empty(t, pyState.PrerequisiteMissing)

		// System PATH typescript-language-server.cmd resolves when absent from sandbox.
		tsState := stateByID(t, states, ToolTypeScriptLS)
		assert.Equal(t, StatusReady, tsState.Status)
		assert.Equal(t, SourceSystemPath, tsState.Source)
		assert.Equal(t, sysBins["typescript-language-server.cmd"], tsState.BinaryPath)

		// Prerequisite go.exe found via lookExecutable.
		goplsState := stateByID(t, states, ToolGopls)
		assert.Empty(t, goplsState.PrerequisiteMissing)

		// Pinned version resolves version directory's .cmd launcher directly.
		pyright391 := filepath.Join(toolsDir, "pyright", "1.1.391", "bin", "pyright-langserver.cmd")
		makeFakeBinary(t, pyright391)
		cfg.Toolchain.Versions = map[string]string{"pyright": "1.1.391"}
		pinnedPath, pinnedSrc := mgr.ResolvePath("pyright", ws, cfg)
		assert.Equal(t, pyright391, pinnedPath)
		assert.Equal(t, SourceBlitzSandbox, pinnedSrc)

		// PreferSandbox=false resolves system PATH pyright-langserver.cmd.
		cfg.Toolchain.PreferSandbox = boolPtr(false)
		cfg.Toolchain.Versions = nil
		sysPath, sysSrc := mgr.ResolvePath("pyright", ws, cfg)
		assert.Equal(t, sysBins["pyright-langserver.cmd"], sysPath)
		assert.Equal(t, SourceSystemPath, sysSrc)
	})
}

func parseEnvSlice(env []string) map[string]string {
	out := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			out[k] = v
		}
	}
	return out
}
