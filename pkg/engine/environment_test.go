// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	erunt "github.com/retail-cortex/blitz/pkg/engine/runtime"
	"github.com/retail-cortex/blitz/pkg/toolchain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func envBoolPtr(v bool) *bool { return &v }

func openEnvironmentWorkspace(t *testing.T, tcMgr *toolchain.Manager, mutate func(*config.Config)) (*Workspace, string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("MODENV_PREFIX", "")

	cfgDir := filepath.Join(home, ".blitz")
	toolsDir := filepath.Join(cfgDir, "tools")
	binDir := filepath.Join(cfgDir, "bin")
	wsDir := t.TempDir()

	cfg := config.DefaultConfig()
	cfg.Dir = cfgDir
	cfg.Tools.WorkspaceDir = wsDir
	cfg.Session.StorageDir = t.TempDir()
	cfg.Tools.ApprovalsFile = filepath.Join(t.TempDir(), "approvals.json")
	cfg.Blitz.PermissionMode = "default"
	cfg.Sandbox.Shell = "off"
	cfg.Toolchain = config.ToolchainConfig{
		PreferSandbox: envBoolPtr(true),
		ToolsDir:      toolsDir,
		BinDir:        binDir,
	}
	if mutate != nil {
		mutate(cfg)
	}

	w, err := Open(context.Background(), cfg, Options{
		Model:     erunt.NewMockLLM("gemini-3.8-flash"),
		NewModel:  mockModels,
		Toolchain: tcMgr,
	})
	require.NoError(t, err)
	t.Cleanup(func() { w.Close() })
	return w, toolsDir, binDir
}

func findToolState(t *testing.T, states []toolchain.ToolState, id toolchain.ToolID) toolchain.ToolState {
	t.Helper()
	for _, st := range states {
		if st.Spec.ID == id {
			return st
		}
	}
	t.Fatalf("tool %q not found in CheckEnvironment result", id)
	return toolchain.ToolState{}
}

func findServerStatus(t *testing.T, statuses []LanguageServerStatus, lang string) LanguageServerStatus {
	t.Helper()
	for _, st := range statuses {
		if st.Language == lang {
			return st
		}
	}
	t.Fatalf("language server %q not found in LanguageStatus", lang)
	return LanguageServerStatus{}
}

// TestWorkspaceCheckEnvironment verifies CheckEnvironment detects workspace
// languages, resolves pins, and respects context cancellation
// (Implements: ENV-02, ENV-04).
func TestWorkspaceCheckEnvironment(t *testing.T) {
	tcMgr := &toolchain.Manager{
		OS: "linux",
		LookPath: func(file string) (string, error) {
			if file == "go" {
				return "/usr/bin/go", nil
			}
			return "", errors.New("not found")
		},
	}
	w, toolsDir, binDir := openEnvironmentWorkspace(t, tcMgr, nil)
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "go.mod"), []byte("module demo\n\ngo 1.23\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), ".nvmrc"), []byte("22.14.0\n"), 0o644))

	nodeBin := filepath.Join(toolsDir, "node", "22.14.0", "bin", "node")
	require.NoError(t, os.MkdirAll(filepath.Dir(nodeBin), 0o755))
	require.NoError(t, os.WriteFile(nodeBin, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Symlink(nodeBin, filepath.Join(binDir, "node")))

	states, err := w.CheckEnvironment(context.Background())
	require.NoError(t, err)
	require.Len(t, states, len(toolchain.Catalog()))
	preferSandbox, gotToolsDir, gotBinDir := w.EnvironmentPaths()
	assert.True(t, preferSandbox)
	assert.Equal(t, toolsDir, gotToolsDir)
	assert.Equal(t, binDir, gotBinDir)

	gopls := findToolState(t, states, toolchain.ToolGopls)
	assert.True(t, gopls.Detected)
	assert.Equal(t, toolchain.StatusMissing, gopls.Status)
	assert.Empty(t, gopls.PrerequisiteMissing)

	node := findToolState(t, states, toolchain.ToolNode)
	assert.Equal(t, toolchain.StatusReady, node.Status)
	assert.Equal(t, toolchain.SourceBlitzSandbox, node.Source)
	assert.Equal(t, "22.14.0", node.ActiveVersion)
	assert.Equal(t, "22.14.0", node.PinnedVersion)
	assert.Equal(t, ".nvmrc", node.PinSource)

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = w.CheckEnvironment(canceledCtx)
	assert.ErrorIs(t, err, context.Canceled)
}

// TestWorkspaceInstallToolTransitionsLSPMissingToReady verifies that
// installing a fake gopls tool via Workspace.InstallTool transitions the Go
// language server from MISSING to READY and enables F12 / DocumentDefinition
// immediately without restarting Blitz, and that UninstallTool clears it
// (Implements: ENV-02, ENV-04).
func TestWorkspaceInstallToolTransitionsLSPMissingToReady(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake LSP uses POSIX sh")
	}

	// Restrict PATH to a clean directory containing only sh/bash (no gopls)
	// so gopls is guaranteed MISSING while process-group guarding works.
	cleanPath := t.TempDir()
	for _, bin := range []string{"sh", "bash"} {
		if target, err := exec.LookPath(bin); err == nil {
			require.NoError(t, os.Symlink(target, filepath.Join(cleanPath, bin)))
		}
	}
	t.Setenv("PATH", cleanPath)

	testBinary := os.Args[0]
	tcMgr := &toolchain.Manager{
		LookPath: func(file string) (string, error) {
			if file == "go" {
				return "/usr/bin/go", nil
			}
			return "", errors.New("not found")
		},
		CommandRunner: func(_ context.Context, name string, args []string, env []string, _ string) ([]byte, error) {
			if name != "/usr/bin/go" || len(args) < 2 || args[0] != "install" {
				return nil, fmt.Errorf("unexpected command %s %v", name, args)
			}
			var gobin string
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "GOBIN="); ok {
					gobin = v
					break
				}
			}
			if gobin == "" {
				return nil, errors.New("missing GOBIN in go install env")
			}
			script := fmt.Sprintf("#!/bin/sh\nBLITZ_FAKE_LSP=1 exec %q\n", testBinary)
			if err := os.WriteFile(filepath.Join(gobin, "gopls"), []byte(script), 0o755); err != nil {
				return nil, err
			}
			return []byte("installed"), nil
		},
	}

	w, _, binDir := openEnvironmentWorkspace(t, tcMgr, nil)
	goSrc := "package main\nfunc Foo() {}\n\nvar _ = Foo\n"
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "go.mod"), []byte("module example.com/demo\n\ngo 1.23\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "main.go"), []byte(goSrc), 0o644))

	ctx := context.Background()

	// Before install: proactive status reports MISSING without daemon restart or prior failure.
	goStatus := findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, LanguageMissing, goStatus.State)
	assert.Equal(t, "none", goStatus.Source)
	assert.Empty(t, goStatus.ResolvedPath)

	docInfo, err := w.OpenDocument(ctx, "editor-1", "main.go", goSrc, 1, nil)
	require.NoError(t, err)
	require.NotEmpty(t, docInfo.ID)
	assert.Equal(t, LanguageMissing, docInfo.State)

	// Install fake gopls into ~/.blitz sandbox via InstallTool.
	var mu sync.Mutex
	var phases []toolchain.InstallPhase
	state, err := w.InstallTool(ctx, string(toolchain.ToolGopls), "0.16.2", func(ev toolchain.InstallEvent) {
		mu.Lock()
		phases = append(phases, ev.Phase)
		mu.Unlock()
	})
	require.NoError(t, err)
	assert.Equal(t, toolchain.StatusReady, state.Status)
	assert.Equal(t, toolchain.SourceBlitzSandbox, state.Source)
	assert.Equal(t, "0.16.2", state.ActiveVersion)
	assert.True(t, state.Detected)
	assert.Contains(t, phases, toolchain.PhaseInstalling)
	assert.Contains(t, phases, toolchain.PhaseRestartingLSP)
	require.NotEmpty(t, phases)
	assert.Equal(t, toolchain.PhaseDone, phases[len(phases)-1])

	// Immediately invoke F12 go-to-definition without restarting Blitz.
	defs, err := w.DocumentDefinition(ctx, docInfo.ID, 1, 4, 9)
	require.NoError(t, err)
	require.Len(t, defs, 1)
	assert.Equal(t, 2, defs[0].Line)

	// Status now reports READY with ResolvedPath in ~/.blitz/bin and Source blitz_sandbox.
	goStatus = findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, LanguageReady, goStatus.State)
	assert.Equal(t, "blitz_sandbox", goStatus.Source)
	assert.Equal(t, filepath.Join(binDir, "gopls"), goStatus.ResolvedPath)

	// Uninstall removes the sandbox binary and transitions status back to MISSING.
	require.NoError(t, w.UninstallTool(ctx, string(toolchain.ToolGopls), "0.16.2"))
	goStatus = findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, LanguageMissing, goStatus.State)
	assert.Equal(t, "none", goStatus.Source)
}

// TestWorkspaceSetWorkspaceVersions verifies persisting prefer_sandbox and
// per-workspace version pins to the workspace .env.toml, reloading config,
// resolving the pinned sandbox binary, and restarting affected LSPs
// (Implements: ENV-02, ENV-04).
func TestWorkspaceSetWorkspaceVersions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake LSP uses POSIX sh")
	}

	sysBin := t.TempDir()
	t.Setenv("PATH", sysBin)

	w, toolsDir, binDir := openEnvironmentWorkspace(t, toolchain.NewManager(), nil)
	ctx := context.Background()

	// Create two sandbox versions of gopls (0.15.0 linked in binDir, 0.16.2 pinned target)
	// and a system gopls in sysBin.
	gopls15 := filepath.Join(toolsDir, "gopls", "0.15.0", "bin", "gopls")
	gopls16 := filepath.Join(toolsDir, "gopls", "0.16.2", "bin", "gopls")
	goplsSys := filepath.Join(sysBin, "gopls")
	for _, p := range []string{gopls15, gopls16, goplsSys} {
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	}
	require.NoError(t, os.MkdirAll(binDir, 0o755))
	require.NoError(t, os.Symlink(gopls15, filepath.Join(binDir, "gopls")))

	heard := make(chan struct{}, 4)
	stop := w.OnSettingsChanged(func() { heard <- struct{}{} })
	defer stop()

	// Before pin: resolves binDir symlink (0.15.0).
	goStatus := findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, LanguageIdle, goStatus.State)
	assert.Equal(t, filepath.Join(binDir, "gopls"), goStatus.ResolvedPath)
	assert.Equal(t, "blitz_sandbox", goStatus.Source)

	// Pin gopls = 0.16.2 in workspace .env.toml.
	require.NoError(t, w.SetWorkspaceVersions(ctx, nil, map[string]string{"gopls": "0.16.2"}))
	select {
	case <-heard:
	default:
		t.Fatal("expected settings change notification after SetWorkspaceVersions")
	}

	wsEnvPath := filepath.Join(config.WorkspaceSettingsDir(w.settings().Dir, w.Dir()), ".env.toml")
	raw, err := os.ReadFile(wsEnvPath)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `gopls = "0.16.2"`)
	assert.Equal(t, "0.16.2", w.settings().Toolchain.Versions["gopls"])

	// Live LSP resolver immediately picks the pinned 0.16.2 binary.
	goStatus = findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, gopls16, goStatus.ResolvedPath)
	assert.Equal(t, "blitz_sandbox", goStatus.Source)

	// Flip prefer_sandbox = false: system PATH wins.
	require.NoError(t, w.SetWorkspaceVersions(ctx, envBoolPtr(false), nil))
	assert.False(t, w.settings().Toolchain.PreferSandboxEnabled())
	goStatus = findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, goplsSys, goStatus.ResolvedPath)
	assert.Equal(t, "system_path", goStatus.Source)

	// Flip prefer_sandbox = true and remove gopls pin (""): falls back to binDir symlink.
	require.NoError(t, w.SetWorkspaceVersions(ctx, envBoolPtr(true), map[string]string{"gopls": ""}))
	assert.True(t, w.settings().Toolchain.PreferSandboxEnabled())
	assert.NotContains(t, w.settings().Toolchain.Versions, "gopls")
	goStatus = findServerStatus(t, w.LanguageStatus(), "go")
	assert.Equal(t, filepath.Join(binDir, "gopls"), goStatus.ResolvedPath)

	// RecheckLanguageServer clears cached failures cleanly.
	w.RecheckLanguageServer("go")
	w.RecheckLanguageServer("")

	// Validation errors and canceled context.
	assert.ErrorContains(t, w.SetWorkspaceVersions(ctx, nil, map[string]string{"": "1.0.0"}), "non-empty tool name")
	assert.ErrorContains(t, w.SetWorkspaceVersions(ctx, nil, map[string]string{"gopls": "../bad"}), "invalid version")

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	assert.ErrorIs(t, w.SetWorkspaceVersions(canceledCtx, nil, map[string]string{"gopls": "0.16.2"}), context.Canceled)
}

// TestWorkspaceEnvironmentErrorsAndHelpers verifies InstallTool/UninstallTool
// error paths and tool-to-LSP language mapping (Implements: ENV-02, ENV-04).
func TestWorkspaceEnvironmentErrorsAndHelpers(t *testing.T) {
	w, _, _ := openEnvironmentWorkspace(t, toolchain.NewManager(), nil)
	ctx := context.Background()

	_, err := w.InstallTool(ctx, "no-such-tool", "", nil)
	assert.ErrorContains(t, err, "unknown tool")

	err = w.UninstallTool(ctx, "no-such-tool", "")
	assert.ErrorContains(t, err, "unknown tool")

	for _, tc := range []struct {
		name     string
		versions map[string]string
		want     []string
	}{
		{"catalog lsp", map[string]string{"gopls": "0.16.2", "starpls": "0.1.22"}, []string{"go", "starlark"}},
		{"runtime node affects ts and python", map[string]string{"node": "22.14.0"}, []string{"python", "typescript"}},
		{"runtime typescript affects ts", map[string]string{"typescript": "5.8.3"}, []string{"typescript"}},
		{"language aliases", map[string]string{"golang": "1.23", "nodejs": "22", "ts": "5", "py": "3.12", "rust": "1.80", "r": "4.4", "starlark": "0.1"}, []string{"go", "python", "r", "rust", "starlark", "typescript"}},
		{"unknown key", map[string]string{"unknown": "1.0"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, affectedLSPLanguages(tc.versions))
		})
	}

	tsSpec, ok := toolchain.LookupTool(string(toolchain.ToolTypeScript))
	require.True(t, ok)
	assert.Equal(t, []string{"typescript"}, lspLanguagesForTool(tsSpec))
}

// TestEffectiveInstallConfigTypeScriptPin verifies effectiveInstallConfig
// injects the workspace package.json TypeScript version pin when installing
// typescript-language-server without an explicit [toolchain.versions] pin
// (Implements: ENV-02, ENV-04).
func TestEffectiveInstallConfigTypeScriptPin(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		toolID      string
		pkgRel      string
		pkgBody     string
		explicitPin map[string]string
		wantPin     string
	}{
		{
			name:    "root package.json suggests typescript pin",
			toolID:  string(toolchain.ToolTypeScriptLS),
			pkgRel:  "package.json",
			pkgBody: `{"devDependencies":{"typescript":"^5.8.3"}}`,
			wantPin: "5.8.3",
		},
		{
			name:    "nested monorepo package.json suggests typescript pin",
			toolID:  string(toolchain.ToolTypeScriptLS),
			pkgRel:  "apps/desktop/web/package.json",
			pkgBody: `{"devDependencies":{"typescript":"~5.9.1"}}`,
			wantPin: "5.9.1",
		},
		{
			name:        "explicit typescript pin preserved",
			toolID:      string(toolchain.ToolTypeScriptLS),
			pkgRel:      "package.json",
			pkgBody:     `{"devDependencies":{"typescript":"^5.8.3"}}`,
			explicitPin: map[string]string{"typescript": "5.7.2"},
			wantPin:     "5.7.2",
		},
		{
			name:        "explicit ts alias pin prevents override",
			toolID:      string(toolchain.ToolTypeScriptLS),
			pkgRel:      "package.json",
			pkgBody:     `{"devDependencies":{"typescript":"^5.8.3"}}`,
			explicitPin: map[string]string{"ts": "5.7.2"},
			wantPin:     "",
		},
		{
			name:    "other tools do not inject typescript pin",
			toolID:  string(toolchain.ToolPyright),
			pkgRel:  "package.json",
			pkgBody: `{"devDependencies":{"typescript":"^5.8.3"}}`,
			wantPin: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ws := t.TempDir()
			if tc.pkgRel != "" {
				p := filepath.Join(ws, filepath.FromSlash(tc.pkgRel))
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
				require.NoError(t, os.WriteFile(p, []byte(tc.pkgBody), 0o644))
			}
			cfg := &config.Config{
				Toolchain: config.ToolchainConfig{Versions: tc.explicitPin},
			}
			got := effectiveInstallConfig(ws, tc.toolID, cfg)
			assert.Equal(t, tc.wantPin, got.Toolchain.Versions["typescript"])
			// Original cfg must not be mutated.
			if _, had := tc.explicitPin["typescript"]; !had {
				assert.Empty(t, cfg.Toolchain.Versions["typescript"])
			}
		})
	}
}

// TestWorkspaceInstallTypeScriptLSUsesPackageJSONPin verifies that InstallTool
// for typescript-language-server resolves the companion typescript version from
// workspace package.json when unpinned, while preserving an explicit
// [toolchain.versions] typescript pin (Implements: ENV-02, ENV-04).
func TestWorkspaceInstallTypeScriptLSUsesPackageJSONPin(t *testing.T) {
	cases := []struct {
		name            string
		pkgJSONRel      string
		pkgJSONBody     string
		explicitPin     map[string]string
		wantTSCompanion string
	}{
		{
			name:            "root package.json suggests typescript pin",
			pkgJSONRel:      "package.json",
			pkgJSONBody:     `{"devDependencies":{"typescript":"^5.8.3"}}`,
			wantTSCompanion: "typescript@5.8.3",
		},
		{
			name:            "nested monorepo package.json suggests typescript pin",
			pkgJSONRel:      "apps/web/package.json",
			pkgJSONBody:     `{"devDependencies":{"typescript":"~5.9.1"}}`,
			wantTSCompanion: "typescript@5.9.1",
		},
		{
			name:            "explicit toolchain.versions typescript pin overrides package.json",
			pkgJSONRel:      "package.json",
			pkgJSONBody:     `{"devDependencies":{"typescript":"^5.8.3"}}`,
			explicitPin:     map[string]string{"typescript": "5.7.2"},
			wantTSCompanion: "typescript@5.7.2",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var npmArgs []string
			tcMgr := &toolchain.Manager{
				OS:       "linux",
				LookPath: func(string) (string, error) { return "", errors.New("not found") },
				CommandRunner: func(_ context.Context, _ string, args []string, _ []string, _ string) ([]byte, error) {
					npmArgs = append([]string(nil), args...)
					for i, a := range args {
						if a == "--prefix" && i+1 < len(args) {
							bin := filepath.Join(args[i+1], "node_modules", ".bin", "typescript-language-server")
							if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
								return nil, err
							}
							if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
								return nil, err
							}
							break
						}
					}
					return []byte("added 2 packages"), nil
				},
			}

			w, toolsDir, binDir := openEnvironmentWorkspace(t, tcMgr, func(cfg *config.Config) {
				if len(tc.explicitPin) > 0 {
					cfg.Toolchain.Versions = tc.explicitPin
				}
			})

			// Install fake sandbox npm.
			npmBin := filepath.Join(toolsDir, "node", "22.14.0", "bin", "npm")
			require.NoError(t, os.MkdirAll(filepath.Dir(npmBin), 0o755))
			require.NoError(t, os.WriteFile(npmBin, []byte("#!/bin/sh\nexit 0\n"), 0o755))
			require.NoError(t, os.MkdirAll(binDir, 0o755))
			require.NoError(t, os.Symlink(npmBin, filepath.Join(binDir, "npm")))

			pkgPath := filepath.Join(w.Dir(), filepath.FromSlash(tc.pkgJSONRel))
			require.NoError(t, os.MkdirAll(filepath.Dir(pkgPath), 0o755))
			require.NoError(t, os.WriteFile(pkgPath, []byte(tc.pkgJSONBody), 0o644))

			state, err := w.InstallTool(context.Background(), string(toolchain.ToolTypeScriptLS), "4.3.3", nil)
			require.NoError(t, err)
			assert.Equal(t, toolchain.StatusReady, state.Status)
			assert.Contains(t, npmArgs, "typescript-language-server@4.3.3")
			assert.Contains(t, npmArgs, tc.wantTSCompanion)
			assert.NotContains(t, npmArgs, "typescript@5")
		})
	}
}
