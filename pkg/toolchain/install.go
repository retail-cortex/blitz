// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/netutil"
)

const defaultHTTPTimeout = 5 * time.Minute

// InstallPhase identifies the current stage of a sandboxed tool installation
// (Implements: ENV-02, ENV-03).
type InstallPhase string

const (
	// PhaseDownloading indicates an archive or binary is being fetched.
	PhaseDownloading InstallPhase = "downloading"
	// PhaseVerifying indicates checksum verification is in progress.
	PhaseVerifying InstallPhase = "verifying"
	// PhaseInstalling indicates extraction, package install, or symlink promotion.
	PhaseInstalling InstallPhase = "installing"
	// PhaseRestartingLSP indicates dependent language servers are being restarted.
	PhaseRestartingLSP InstallPhase = "restarting_lsp"
	// PhaseDone indicates the installation completed successfully.
	PhaseDone InstallPhase = "done"
	// PhaseFailed indicates the installation terminated with an error.
	PhaseFailed InstallPhase = "failed"
)

// InstallEvent reports structured progress for a running sandbox installation
// (Implements: ENV-02, ENV-03).
type InstallEvent struct {
	ToolID          ToolID
	Version         string
	Phase           InstallPhase
	Message         string
	BytesDownloaded int64
	TotalBytes      int64
	Err             error
}

// Manager coordinates workspace tool inspection, environment construction, and
// isolated ~/.blitz sandbox installation with injectable testability seams
// (Implements: ENV-01, ENV-02, ENV-03, ENV-04).
type Manager struct {
	// HTTPClient overrides the HTTP client used for archive/binary downloads.
	HTTPClient *http.Client
	// CommandRunner overrides subprocess execution (go, npm, Rscript, version probes).
	CommandRunner func(ctx context.Context, name string, args []string, env []string, dir string) ([]byte, error)
	// LookPath overrides system PATH executable lookup.
	LookPath func(file string) (string, error)
	// OS overrides runtime.GOOS for platform asset selection and binary naming.
	OS string
	// Arch overrides runtime.GOARCH for platform asset selection.
	Arch string
	// Now overrides time.Now for manifest installation timestamps.
	Now func() time.Time
	// DownloadURLFunc overrides release download and checksum URL construction.
	DownloadURLFunc func(spec ToolSpec, version, goos, goarch string) (archiveURL, checksumURL string, err error)

	mu         sync.Mutex
	toolLocks  map[ToolID]*sync.Mutex
	manifestMu sync.Mutex
}

// NewManager creates a Manager configured with production defaults
// (Implements: ENV-02, ENV-03).
func NewManager() *Manager {
	return &Manager{toolLocks: make(map[ToolID]*sync.Mutex)}
}

func (m *Manager) goos() string {
	if m != nil && m.OS != "" {
		return m.OS
	}
	return runtime.GOOS
}

func (m *Manager) goarch() string {
	if m != nil && m.Arch != "" {
		return m.Arch
	}
	return runtime.GOARCH
}

func (m *Manager) now() time.Time {
	if m != nil && m.Now != nil {
		return m.Now()
	}
	return time.Now().UTC()
}

func (m *Manager) binaryName(base string) string { return binaryNameForOS(base, m.goos()) }

func (m *Manager) httpClient() *http.Client {
	if m != nil && m.HTTPClient != nil {
		return m.HTTPClient
	}
	return netutil.NewClient(defaultHTTPTimeout)
}

func (m *Manager) lookPath(file string) (string, error) {
	if m != nil && m.LookPath != nil {
		return m.LookPath(file)
	}
	return exec.LookPath(file)
}

func (m *Manager) runCommand(ctx context.Context, name string, args []string, env []string, dir string) ([]byte, error) {
	if m != nil && m.CommandRunner != nil {
		return m.CommandRunner(ctx, name, args, env, dir)
	}
	execName, execArgs := resolveCommandInvocation(name, args, m.goos())
	cmd := exec.CommandContext(ctx, execName, execArgs...)
	if len(env) > 0 {
		cmd.Env = env
	}
	if dir != "" {
		cmd.Dir = dir
	}
	return cmd.CombinedOutput()
}

func isWindowsBatchFile(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")
}

func windowsComSpec() string {
	if comspec := os.Getenv("ComSpec"); comspec != "" {
		return comspec
	}
	if comspec := os.Getenv("COMSPEC"); comspec != "" {
		return comspec
	}
	return "cmd.exe"
}

func resolveCommandInvocation(name string, args []string, goos string) (string, []string) {
	if goos != "windows" || !isWindowsBatchFile(name) {
		return name, args
	}
	target := name
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, err := filepath.EvalSymlinks(target); err == nil && resolved != "" {
			target = resolved
		}
	}
	wrapped := make([]string, 0, len(args)+3)
	wrapped = append(wrapped, "/d", "/c", target)
	wrapped = append(wrapped, args...)
	return windowsComSpec(), wrapped
}

func (m *Manager) lockTool(id ToolID) func() {
	m.mu.Lock()
	if m.toolLocks == nil {
		m.toolLocks = make(map[ToolID]*sync.Mutex)
	}
	lock, ok := m.toolLocks[id]
	if !ok {
		lock = &sync.Mutex{}
		m.toolLocks[id] = lock
	}
	m.mu.Unlock()

	lock.Lock()
	return lock.Unlock
}

// Install downloads or builds toolID at version into ~/.blitz/tools/<tool>/<ver>/
// using atomic staging, updates symlinks in ~/.blitz/bin, and records the
// installation in ~/.blitz/tools/manifest.json (Implements: ENV-02, ENV-03, ENV-04).
func (m *Manager) Install(ctx context.Context, cfg *config.Config, toolID, version string, onProgress func(InstallEvent)) (ToolState, error) {
	emit := func(ev InstallEvent) {
		if onProgress != nil {
			onProgress(ev)
		}
	}
	fail := func(id ToolID, ver string, err error) (ToolState, error) {
		emit(InstallEvent{ToolID: id, Version: ver, Phase: PhaseFailed, Message: err.Error(), Err: err})
		return ToolState{}, err
	}

	spec, ver, err := validateInstallRequest(ctx, toolID, version)
	if err != nil {
		return fail(ToolID(toolID), ver, err)
	}

	unlock := m.lockTool(spec.ID)
	defer unlock()

	toolsDir := config.ToolsDir(cfg)
	binDir := config.BinDir(cfg)
	stageDir, err := createStageDir(toolsDir, spec.ID, ver)
	if err != nil {
		return fail(spec.ID, ver, err)
	}
	defer os.RemoveAll(stageDir)

	sha, err := m.installIntoStage(ctx, cfg, spec, ver, stageDir, toolsDir, binDir, emit)
	if err != nil {
		return fail(spec.ID, ver, err)
	}

	destDir := filepath.Join(toolsDir, string(spec.ID), ver)
	if err := atomicPromoteDir(stageDir, destDir); err != nil {
		return fail(spec.ID, ver, fmt.Errorf("promoting %s %s: %w", spec.ID, ver, err))
	}
	if err := m.linkInstalledTool(spec, destDir, toolsDir, binDir); err != nil {
		return fail(spec.ID, ver, fmt.Errorf("linking %s %s: %w", spec.ID, ver, err))
	}
	if err := m.recordManifestInstall(toolsDir, spec.ID, ver, destDir, sha); err != nil {
		return fail(spec.ID, ver, fmt.Errorf("updating manifest: %w", err))
	}

	state := m.inspectTool(spec, true, Pin{Version: ver}, toolsDir, binDir, true)
	emit(InstallEvent{
		ToolID:  spec.ID,
		Version: ver,
		Phase:   PhaseDone,
		Message: fmt.Sprintf("Installed %s %s", spec.DisplayName, ver),
	})
	return state, nil
}

func validateInstallRequest(ctx context.Context, toolID, version string) (ToolSpec, string, error) {
	spec, ok := LookupTool(toolID)
	if !ok {
		return ToolSpec{}, version, fmt.Errorf("unknown tool %q", toolID)
	}
	ver := normalizePinVersion(version)
	if ver == "" {
		ver = defaultInstallVersion(spec.ID)
	}
	if err := ValidateVersion(ver); err != nil {
		return spec, ver, err
	}
	if err := ctx.Err(); err != nil {
		return spec, ver, err
	}
	return spec, ver, nil
}

func createStageDir(toolsDir string, id ToolID, ver string) (string, error) {
	tmpRoot := filepath.Join(toolsDir, ".tmp")
	if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
		return "", fmt.Errorf("creating staging root: %w", err)
	}
	return os.MkdirTemp(tmpRoot, fmt.Sprintf("%s-%s-*", id, ver))
}

// Uninstall removes an installed tool version (or all versions when version is
// empty) from ~/.blitz/tools, cleans up or updates symlinks in ~/.blitz/bin,
// and updates ~/.blitz/tools/manifest.json (Implements: ENV-02, ENV-04).
func (m *Manager) Uninstall(ctx context.Context, cfg *config.Config, toolID, version string) error {
	spec, ok := LookupTool(toolID)
	if !ok {
		return fmt.Errorf("unknown tool %q", toolID)
	}
	ver := normalizePinVersion(version)
	if ver != "" {
		if err := ValidateVersion(ver); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	unlock := m.lockTool(spec.ID)
	defer unlock()

	toolsDir := config.ToolsDir(cfg)
	binDir := config.BinDir(cfg)
	toolRoot := filepath.Join(toolsDir, string(spec.ID))

	if err := removeToolDir(spec.ID, toolRoot, ver); err != nil {
		return err
	}

	remaining := findInstalledVersions(toolsDir, spec, m.goos())
	if len(remaining) > 0 {
		nextVer := remaining[len(remaining)-1]
		if err := m.linkInstalledTool(spec, filepath.Join(toolRoot, nextVer), toolsDir, binDir); err != nil {
			return fmt.Errorf("updating %s links: %w", spec.ID, err)
		}
		return m.recordManifestUninstall(toolsDir, spec.ID, ver, nextVer)
	}

	m.removeToolLinks(spec, toolsDir, binDir)
	_ = os.Remove(toolRoot)
	return m.recordManifestUninstall(toolsDir, spec.ID, ver, "")
}

func removeToolDir(id ToolID, toolRoot, ver string) error {
	if ver == "" {
		return os.RemoveAll(toolRoot)
	}
	verDir := filepath.Join(toolRoot, ver)
	if _, err := os.Stat(verDir); err != nil {
		return fmt.Errorf("%s version %s is not installed: %w", id, ver, err)
	}
	return os.RemoveAll(verDir)
}

func defaultInstallVersion(id ToolID) string {
	switch id {
	case ToolNode:
		return "22.14.0"
	case ToolPnpm:
		return "9.15.4"
	default:
		return "latest"
	}
}

func (m *Manager) installIntoStage(
	ctx context.Context,
	cfg *config.Config,
	spec ToolSpec,
	ver, stageDir, toolsDir, binDir string,
	emit func(InstallEvent),
) (string, error) {
	switch spec.ID {
	case ToolNode, ToolPnpm, ToolRustAnalyzer, ToolStarpls:
		return m.installDirectArtifact(ctx, spec, ver, stageDir, emit)
	case ToolGopls:
		return "", m.installGopls(ctx, spec, ver, stageDir, emit)
	case ToolTypeScriptLS:
		return "", m.installNPMPackage(ctx, cfg, spec, ver, stageDir, toolsDir, binDir,
			[]string{"typescript-language-server@" + ver, companionTypeScriptPackage(cfg, toolsDir)}, emit)
	case ToolTypeScript:
		return "", m.installNPMPackage(ctx, cfg, spec, ver, stageDir, toolsDir, binDir,
			[]string{"typescript@" + ver}, emit)
	case ToolPyright:
		return "", m.installNPMPackage(ctx, cfg, spec, ver, stageDir, toolsDir, binDir,
			[]string{"pyright@" + ver}, emit)
	case ToolRLanguageServer:
		return "", m.installRLanguageServer(ctx, spec, ver, stageDir, emit)
	default:
		return "", fmt.Errorf("unsupported install strategy for %q", spec.ID)
	}
}

func companionTypeScriptPackage(cfg *config.Config, toolsDir string) string {
	if cfg != nil && len(cfg.Toolchain.Versions) > 0 {
		for _, key := range []string{string(ToolTypeScript), "ts"} {
			if raw, ok := cfg.Toolchain.Versions[key]; ok {
				if v := normalizePinVersion(raw); ValidateVersion(v) == nil {
					return "typescript@" + v
				}
			}
		}
		for rawKey, rawVer := range cfg.Toolchain.Versions {
			if normalizePinTool(rawKey) == string(ToolTypeScript) {
				if v := normalizePinVersion(rawVer); ValidateVersion(v) == nil {
					return "typescript@" + v
				}
			}
		}
	}
	if toolsDir != "" {
		if active := normalizePinVersion(readManifest(toolsDir).Tools[string(ToolTypeScript)].ActiveVersion); ValidateVersion(active) == nil {
			return "typescript@" + active
		}
	}
	return "typescript"
}

func (m *Manager) installGopls(ctx context.Context, spec ToolSpec, ver, stageDir string, emit func(InstallEvent)) error {
	goBin, err := m.lookExecutable("go")
	if err != nil {
		return fmt.Errorf("go prerequisite not found on PATH: %w", err)
	}
	emit(InstallEvent{
		ToolID:  spec.ID,
		Version: ver,
		Phase:   PhaseInstalling,
		Message: fmt.Sprintf("Installing gopls@%s via go install", ver),
	})

	gobinDir := filepath.Join(stageDir, "bin")
	if err := os.MkdirAll(gobinDir, 0o755); err != nil {
		return err
	}
	modVer := ver
	if modVer != "latest" && !strings.HasPrefix(modVer, "v") {
		modVer = "v" + modVer
	}

	env := setEnvVar(os.Environ(), "GOBIN", gobinDir)
	out, err := m.runCommand(ctx, goBin, []string{"install", "golang.org/x/tools/gopls@" + modVer}, env, "")
	if err != nil {
		return fmt.Errorf("go install gopls@%s failed: %w (%s)", modVer, err, strings.TrimSpace(string(out)))
	}
	if findExecutableInDir(gobinDir, spec.BinaryName, m.goos()) == "" {
		return fmt.Errorf("go install completed without producing %s", spec.BinaryName)
	}
	return nil
}

func (m *Manager) installNPMPackage(
	ctx context.Context,
	cfg *config.Config,
	spec ToolSpec,
	ver, stageDir, toolsDir, binDir string,
	packages []string,
	emit func(InstallEvent),
) error {
	npmBin, err := m.findNPM(toolsDir, binDir, preferSandboxEnabled(cfg))
	if err != nil {
		return fmt.Errorf("npm prerequisite not found (install Node.js first): %w", err)
	}
	emit(InstallEvent{
		ToolID:  spec.ID,
		Version: ver,
		Phase:   PhaseInstalling,
		Message: fmt.Sprintf("Installing %s via npm", spec.DisplayName),
	})

	args := append([]string{"install", "--prefix", stageDir, "--no-audit", "--no-fund"}, packages...)
	env := m.BuildEnv("", cfg, os.Environ())
	out, err := m.runCommand(ctx, npmBin, args, env, "")
	if err != nil {
		return fmt.Errorf("npm install %s failed: %w (%s)", spec.ID, err, strings.TrimSpace(string(out)))
	}

	npmBinDir := filepath.Join(stageDir, "node_modules", ".bin")
	actualLauncher := findExecutableInDir(npmBinDir, spec.BinaryName, m.goos())
	if actualLauncher == "" {
		return fmt.Errorf("npm install completed without producing %s", spec.BinaryName)
	}
	return atomicSymlink(
		filepath.Join("..", "node_modules", ".bin", actualLauncher),
		filepath.Join(stageDir, "bin", actualLauncher),
	)
}

func (m *Manager) findNPM(toolsDir, binDir string, preferSandbox bool) (string, error) {
	nodeSpec, _ := LookupTool(string(ToolNode))
	nodeSpec.BinaryName = "npm"

	if preferSandbox {
		if p, _ := m.resolveSandboxBinary(toolsDir, binDir, nodeSpec, ""); p != "" {
			return p, nil
		}
	}
	if p, err := m.lookExecutable("npm"); err == nil && p != "" {
		return p, nil
	}
	if !preferSandbox {
		if p, _ := m.resolveSandboxBinary(toolsDir, binDir, nodeSpec, ""); p != "" {
			return p, nil
		}
	}
	return "", fmt.Errorf("npm not found")
}

func (m *Manager) installRLanguageServer(ctx context.Context, spec ToolSpec, ver, stageDir string, emit func(InstallEvent)) error {
	rscript, err := m.lookExecutable("Rscript")
	if err != nil {
		return fmt.Errorf("missing Rscript prerequisite on PATH: %w", err)
	}
	emit(InstallEvent{
		ToolID:  spec.ID,
		Version: ver,
		Phase:   PhaseInstalling,
		Message: "Installing R languageserver package into sandbox library",
	})

	env := setEnvVar(os.Environ(), "R_LIBS_USER", stageDir)
	expr := `install.packages("languageserver", lib=Sys.getenv("R_LIBS_USER"), repos="https://cloud.r-project.org")`
	out, err := m.runCommand(ctx, rscript, []string{"-e", expr}, env, "")
	if err != nil {
		return fmt.Errorf("running Rscript install.packages(languageserver) failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	if _, err := os.Stat(filepath.Join(stageDir, "languageserver", "DESCRIPTION")); err != nil {
		return fmt.Errorf("missing R languageserver package in %s: %w", stageDir, err)
	}
	return nil
}

func (m *Manager) linkInstalledTool(spec ToolSpec, destDir, toolsDir, binDir string) error {
	if spec.ID == ToolRLanguageServer {
		return linkRLibs(destDir, filepath.Join(toolsDir, "r-libs"))
	}

	destBinDir := filepath.Join(destDir, "bin")
	binNames := toolBinNames(spec)
	for i, base := range binNames {
		actualName := findExecutableInDir(destBinDir, base, m.goos())
		if actualName == "" {
			if i == 0 {
				return fmt.Errorf("installed binary missing in %s for %s", destBinDir, base)
			}
			continue
		}
		target := filepath.Join(destBinDir, actualName)
		if err := atomicSymlink(target, filepath.Join(binDir, actualName)); err != nil {
			return err
		}
	}
	return nil
}

func toolBinNames(spec ToolSpec) []string {
	if spec.ID == ToolNode {
		return []string{spec.BinaryName, "npm", "npx"}
	}
	return []string{spec.BinaryName}
}

func linkRLibs(verDir, rLibsDir string) error {
	if err := os.MkdirAll(rLibsDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(verDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if err := atomicSymlink(filepath.Join(verDir, entry.Name()), filepath.Join(rLibsDir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) removeToolLinks(spec ToolSpec, toolsDir, binDir string) {
	toolRoot := filepath.Join(toolsDir, string(spec.ID))
	if spec.ID == ToolRLanguageServer {
		rLibsDir := filepath.Join(toolsDir, "r-libs")
		entries, err := os.ReadDir(rLibsDir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			if linkPath := filepath.Join(rLibsDir, entry.Name()); pointsInside(linkPath, toolRoot) {
				_ = os.Remove(linkPath)
			}
		}
		return
	}

	for _, base := range toolBinNames(spec) {
		for _, name := range executableCandidates(base, m.goos()) {
			if linkPath := filepath.Join(binDir, name); pointsInside(linkPath, toolRoot) {
				_ = os.Remove(linkPath)
			}
		}
	}
}

func pointsInside(linkPath, dir string) bool {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	cleanTarget := filepath.Clean(target)
	cleanDir := filepath.Clean(dir)
	return cleanTarget == cleanDir || strings.HasPrefix(cleanTarget, cleanDir+string(filepath.Separator))
}

func (m *Manager) recordManifestInstall(toolsDir string, id ToolID, ver, destDir, sha string) error {
	m.manifestMu.Lock()
	defer m.manifestMu.Unlock()

	manifest := readManifest(toolsDir)
	entry := manifest.Tools[string(id)]
	if entry.Versions == nil {
		entry.Versions = make(map[string]ManifestVersion)
	}
	entry.ActiveVersion = ver
	entry.Versions[ver] = ManifestVersion{
		Path:        destDir,
		SHA256:      sha,
		InstalledAt: m.now(),
	}
	manifest.Tools[string(id)] = entry
	return writeManifest(toolsDir, manifest)
}

func (m *Manager) recordManifestUninstall(toolsDir string, id ToolID, removedVer, nextActive string) error {
	m.manifestMu.Lock()
	defer m.manifestMu.Unlock()

	manifest := readManifest(toolsDir)
	if removedVer == "" || nextActive == "" {
		delete(manifest.Tools, string(id))
		return writeManifest(toolsDir, manifest)
	}
	entry := manifest.Tools[string(id)]
	delete(entry.Versions, removedVer)
	entry.ActiveVersion = nextActive
	manifest.Tools[string(id)] = entry
	return writeManifest(toolsDir, manifest)
}

func atomicPromoteDir(stageDir, destDir string) error {
	if err := os.MkdirAll(filepath.Dir(destDir), 0o755); err != nil {
		return err
	}

	var backupDir string
	if _, err := os.Stat(destDir); err == nil {
		backupDir = fmt.Sprintf("%s.bak-%d", destDir, time.Now().UnixNano())
		if err := os.Rename(destDir, backupDir); err != nil {
			return err
		}
	}

	if err := os.Rename(stageDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		return err
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

func setEnvVar(env []string, key, value string) []string {
	out := slices.Clone(env)
	line := key + "=" + value
	if idx := findEnvIndex(out, key, false); idx >= 0 {
		out[idx] = line
		return out
	}
	return append(out, line)
}
