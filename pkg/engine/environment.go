// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/toolchain"
)

// toolchainManager returns the workspace's toolchain manager, falling back to
// a default production instance if none was injected at Open.
func (w *Workspace) toolchainManager() *toolchain.Manager {
	if w.toolchain != nil {
		return w.toolchain
	}
	return toolchain.NewManager()
}

// CheckEnvironment inspects the workspace's detected languages, version pins,
// ~/.blitz sandbox installations, and system PATH availability for every
// Blitz-supported tool (Implements: ENV-02, ENV-04).
func (w *Workspace) CheckEnvironment(ctx context.Context) ([]toolchain.ToolState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return w.toolchainManager().CheckWorkspace(w.Dir(), w.settings())
}

// EnvironmentPaths returns whether isolated ~/.blitz sandbox resolution is
// preferred together with the workspace's resolved tools and bin directories
// (Implements: ENV-02, ENV-04).
func (w *Workspace) EnvironmentPaths() (preferSandbox bool, toolsDir, binDir string) {
	cfg := w.settings()
	return cfg.Toolchain.PreferSandboxEnabled(), config.ToolsDir(cfg), config.BinDir(cfg)
}

// InstallTool installs toolID at version (or the catalog default when empty)
// into the isolated ~/.blitz sandbox, then rechecks and restarts any matching
// LSP server so editor intelligence (F12 / ⌘-click) works immediately without
// restarting Blitz (Implements: ENV-02, ENV-04).
func (w *Workspace) InstallTool(ctx context.Context, toolID, version string, onProgress func(toolchain.InstallEvent)) (toolchain.ToolState, error) {
	mgr := w.toolchainManager()
	cfg := w.settings()
	installCfg := effectiveInstallConfig(w.Dir(), toolID, cfg)

	var doneEvent *toolchain.InstallEvent
	wrappedProgress := func(ev toolchain.InstallEvent) {
		if ev.Phase == toolchain.PhaseDone {
			copied := ev
			doneEvent = &copied
			return
		}
		if onProgress != nil {
			onProgress(ev)
		}
	}

	state, err := mgr.Install(ctx, installCfg, toolID, version, wrappedProgress)
	if err != nil {
		return toolchain.ToolState{}, err
	}

	if spec, ok := toolchain.LookupTool(toolID); ok {
		w.refreshLSPsAfterInstall(spec, state.ActiveVersion, onProgress)
		if states, checkErr := mgr.CheckWorkspace(w.Dir(), cfg); checkErr == nil {
			for _, st := range states {
				if st.Spec.ID == spec.ID {
					state = st
					break
				}
			}
		}
	}

	if onProgress != nil && doneEvent != nil {
		onProgress(*doneEvent)
	}
	return state, nil
}

// UninstallTool removes an installed tool version (or all sandbox versions when
// version is empty) from ~/.blitz/tools and refreshes any matching LSP server
// (Implements: ENV-02, ENV-04).
func (w *Workspace) UninstallTool(ctx context.Context, toolID, version string) error {
	mgr := w.toolchainManager()
	cfg := w.settings()
	if err := mgr.Uninstall(ctx, cfg, toolID, version); err != nil {
		return err
	}
	if spec, ok := toolchain.LookupTool(toolID); ok {
		w.refreshLSPsForLanguages(lspLanguagesForTool(spec))
	}
	return nil
}

// SetWorkspaceVersions persists [toolchain] prefer_sandbox and
// [toolchain.versions] overrides into the workspace's .env.toml, reloads the
// workspace configuration, and restarts affected language servers
// (Implements: ENV-02, ENV-04).
func (w *Workspace) SetWorkspaceVersions(ctx context.Context, preferSandbox *bool, versions map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateVersionPinMap(versions); err != nil {
		return err
	}

	cur := w.settings()
	wsSettingsDir := config.WorkspaceSettingsDir(cur.Dir, w.Dir())
	if wsSettingsDir == "" {
		return errors.New("cannot resolve workspace settings directory")
	}
	wsEnvPath := filepath.Join(wsSettingsDir, ".env.toml")
	if err := config.SaveToolchainSettings(wsEnvPath, preferSandbox, versions); err != nil {
		return err
	}

	reloaded, err := config.LoadWorkspace(cur.Dir, w.Dir())
	if err != nil {
		return fmt.Errorf("reloading workspace config: %w", err)
	}
	tc := reloaded.Toolchain.Merge(config.ToolchainConfig{})
	if tc.ToolsDir == "" {
		tc.ToolsDir = cur.Toolchain.ToolsDir
	}
	if tc.BinDir == "" {
		tc.BinDir = cur.Toolchain.BinDir
	}
	w.setSettings(func(c *config.Config) {
		c.Toolchain = tc
	})

	updated := w.settings()
	if w.tools != nil {
		_ = w.tools.ReloadLSP(updated)
		w.restartAffectedLSPs(preferSandbox != nil, versions)
	}
	w.notifySettingsChanged()
	return nil
}

func (w *Workspace) restartAffectedLSPs(restartAll bool, versions map[string]string) {
	m := w.tools.LSP()
	if m == nil {
		return
	}
	if restartAll {
		m.RecheckAll()
		for _, st := range m.Status() {
			_ = m.Restart(st.Language)
		}
		return
	}
	for _, lang := range affectedLSPLanguages(versions) {
		m.Recheck(lang)
		_ = m.Restart(lang)
	}
}

func (w *Workspace) refreshLSPsAfterInstall(spec toolchain.ToolSpec, activeVersion string, onProgress func(toolchain.InstallEvent)) {
	langs := lspLanguagesForTool(spec)
	if len(langs) == 0 || w.tools == nil {
		return
	}
	m := w.tools.LSP()
	if m == nil {
		return
	}
	if onProgress != nil {
		onProgress(toolchain.InstallEvent{
			ToolID:  spec.ID,
			Version: activeVersion,
			Phase:   toolchain.PhaseRestartingLSP,
			Message: fmt.Sprintf("Restarting language server for %s", strings.Join(langs, ", ")),
		})
	}
	for _, lang := range langs {
		m.Recheck(lang)
		_ = m.Restart(lang)
	}
}

func (w *Workspace) refreshLSPsForLanguages(langs []string) {
	if len(langs) == 0 || w.tools == nil {
		return
	}
	m := w.tools.LSP()
	if m == nil {
		return
	}
	for _, lang := range langs {
		m.Recheck(lang)
		_ = m.Restart(lang)
	}
}

func validateVersionPinMap(versions map[string]string) error {
	for rawTool, rawVer := range versions {
		tool := strings.TrimSpace(rawTool)
		if tool == "" {
			return errors.New("toolchain version pin requires a non-empty tool name")
		}
		ver := strings.TrimSpace(rawVer)
		if ver == "" {
			continue // empty removes an existing pin
		}
		if err := toolchain.ValidateVersion(ver); err != nil {
			return fmt.Errorf("invalid version for %s: %w", tool, err)
		}
	}
	return nil
}

func effectiveInstallConfig(dir, toolID string, cfg *config.Config) *config.Config {
	if toolID != string(toolchain.ToolTypeScriptLS) || hasExplicitTypeScriptPin(cfg) {
		return cfg
	}
	pin, ok := toolchain.ResolvePins(dir, cfg)[string(toolchain.ToolTypeScript)]
	if !ok || pin.Version == "" {
		return cfg
	}
	var cloned config.Config
	if cfg != nil {
		cloned = *cfg
	}
	cloned.Toolchain = cloned.Toolchain.Merge(config.ToolchainConfig{
		Versions: map[string]string{string(toolchain.ToolTypeScript): pin.Version},
	})
	return &cloned
}

func hasExplicitTypeScriptPin(cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	for k, v := range cfg.Toolchain.Versions {
		key := strings.ToLower(strings.TrimSpace(k))
		if (key == string(toolchain.ToolTypeScript) || key == "ts") && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func lspLanguagesForTool(spec toolchain.ToolSpec) []string {
	if spec.Kind == toolchain.KindLSP && spec.Language != "" {
		return []string{spec.Language}
	}
	switch spec.ID {
	case toolchain.ToolNode:
		return []string{"python", "typescript"}
	case toolchain.ToolTypeScript:
		return []string{"typescript"}
	}
	return nil
}

var aliasLSPLanguages = map[string][]string{
	"go":         {"go"},
	"golang":     {"go"},
	"node":       {"python", "typescript"},
	"nodejs":     {"python", "typescript"},
	"typescript": {"typescript"},
	"ts":         {"typescript"},
	"python":     {"python"},
	"py":         {"python"},
	"rust":       {"rust"},
	"r":          {"r"},
	"starlark":   {"starlark"},
}

func affectedLSPLanguages(versions map[string]string) []string {
	seen := make(map[string]bool)
	var langs []string
	add := func(lang string) {
		if lang != "" && !seen[lang] {
			seen[lang] = true
			langs = append(langs, lang)
		}
	}
	for rawKey := range versions {
		key := strings.ToLower(strings.TrimSpace(rawKey))
		if spec, ok := toolchain.LookupTool(key); ok {
			for _, l := range lspLanguagesForTool(spec) {
				add(l)
			}
			continue
		}
		for _, l := range aliasLSPLanguages[key] {
			add(l)
		}
	}
	slices.Sort(langs)
	return langs
}
