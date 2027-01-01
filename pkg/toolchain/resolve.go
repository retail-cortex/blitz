// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/config"
)

// ToolStatus describes whether a catalog tool is ready for use in a workspace
// (Implements: ENV-01, ENV-04).
type ToolStatus string

const (
	// StatusReady indicates the tool is available and satisfies any active pin.
	StatusReady ToolStatus = "ready"
	// StatusMissing indicates the tool was not found in the sandbox or PATH.
	StatusMissing ToolStatus = "missing"
	// StatusVersionMismatch indicates the tool is installed, but its active
	// version does not match the workspace's pinned version.
	StatusVersionMismatch ToolStatus = "version_mismatch"
)

// ToolSource identifies where a resolved tool binary or package originated
// (Implements: ENV-02).
type ToolSource string

const (
	// SourceBlitzSandbox indicates the tool resolved inside Blitz's ~/.blitz sandbox.
	SourceBlitzSandbox ToolSource = "blitz_sandbox"
	// SourceSystemPath indicates the tool resolved from the host system PATH.
	SourceSystemPath ToolSource = "system_path"
	// SourceNone indicates no matching tool installation was found.
	SourceNone ToolSource = "none"
)

// ToolState captures detection, installation status, version pin state, and
// prerequisite availability for a single catalog tool (Implements: ENV-01, ENV-02, ENV-04).
type ToolState struct {
	Spec                ToolSpec
	Detected            bool
	Status              ToolStatus
	Source              ToolSource
	BinaryPath          string
	ActiveVersion       string
	PinnedVersion       string
	PinSource           string
	InstalledVersions   []string
	PrerequisiteMissing string
}

const versionProbeTimeout = 5 * time.Second

var semverTokenRE = regexp.MustCompile(`\bv?\d+\.\d+(?:\.\d+)?(?:[-+][A-Za-z0-9._-]+)?\b`)

// CheckWorkspace inspects all catalog tools for dir against sandbox and system
// installations using a default Manager (Implements: ENV-01, ENV-02, ENV-04).
func CheckWorkspace(dir string, cfg *config.Config) ([]ToolState, error) {
	return NewManager().CheckWorkspace(dir, cfg)
}

// LookPath resolves the active executable path and origin for toolID in dir
// using a default Manager (Implements: ENV-02, ENV-04).
func LookPath(toolID, dir string, cfg *config.Config) (string, ToolSource) {
	return NewManager().ResolvePath(toolID, dir, cfg)
}

// BuildEnv returns a copy of baseEnv with pinned and sandbox bin directories
// prepended to PATH and ~/.blitz/tools/r-libs prepended to R_LIBS_USER when
// PreferSandboxEnabled is true (Implements: ENV-02, ENV-04).
func BuildEnv(dir string, cfg *config.Config, baseEnv []string) []string {
	return NewManager().BuildEnv(dir, cfg, baseEnv)
}

// CheckWorkspace inspects every catalog tool for dir, checking sandbox
// directories (~/.blitz/tools/<tool>/<ver>/bin and ~/.blitz/bin) and system
// PATH according to cfg.Toolchain.PreferSandboxEnabled() (Implements: ENV-01, ENV-02, ENV-04).
func (m *Manager) CheckWorkspace(dir string, cfg *config.Config) ([]ToolState, error) {
	detected := DetectWorkspace(dir)
	pins := ResolvePins(dir, cfg)
	toolsDir := config.ToolsDir(cfg)
	binDir := config.BinDir(cfg)
	preferSandbox := preferSandboxEnabled(cfg)

	specs := Catalog()
	states := make([]ToolState, 0, len(specs))
	for _, spec := range specs {
		states = append(states, m.inspectTool(spec, detected[string(spec.ID)], pins[string(spec.ID)], toolsDir, binDir, preferSandbox))
	}
	return states, nil
}

// ResolvePath locates the active executable for toolID in dir according to
// version pins and PreferSandboxEnabled (Implements: ENV-02, ENV-04).
func (m *Manager) ResolvePath(toolID, dir string, cfg *config.Config) (string, ToolSource) {
	spec, ok := LookupTool(toolID)
	if !ok {
		return "", SourceNone
	}
	pins := ResolvePins(dir, cfg)
	binPath, source, _ := m.resolveTool(spec, pins[string(spec.ID)].Version, config.ToolsDir(cfg), config.BinDir(cfg), preferSandboxEnabled(cfg))
	return binPath, source
}

// BuildEnv returns a copy of baseEnv with pinned sandbox bin directories and
// ~/.blitz/bin prepended to PATH, and ~/.blitz/tools/r-libs prepended to
// R_LIBS_USER when PreferSandboxEnabled is true (Implements: ENV-02, ENV-04).
func (m *Manager) BuildEnv(dir string, cfg *config.Config, baseEnv []string) []string {
	env := slices.Clone(baseEnv)
	if !preferSandboxEnabled(cfg) {
		return env
	}

	toolsDir := config.ToolsDir(cfg)
	binDir := config.BinDir(cfg)
	pins := ResolvePins(dir, cfg)
	isWindows := m.goos() == "windows"

	var pathPrefixes []string
	for _, spec := range Catalog() {
		if spec.ID == ToolRLanguageServer {
			continue
		}
		if pin := pins[string(spec.ID)]; pin.Version != "" {
			if p, _ := m.findPinnedSandboxBinary(toolsDir, spec, pin.Version); p != "" {
				pathPrefixes = append(pathPrefixes, filepath.Dir(p))
			}
		}
	}
	pathPrefixes = append(pathPrefixes, binDir)
	env = prependEnvPathList(env, "PATH", pathPrefixes, isWindows)

	var rLibPrefixes []string
	if pin := pins[string(ToolRLanguageServer)]; pin.Version != "" {
		if verDir, _ := findPinnedRLibDir(toolsDir, pin.Version); verDir != "" {
			rLibPrefixes = append(rLibPrefixes, verDir)
		}
	}
	rLibPrefixes = append(rLibPrefixes, filepath.Join(toolsDir, "r-libs"))
	return prependEnvPathList(env, "R_LIBS_USER", rLibPrefixes, isWindows)
}

func (m *Manager) inspectTool(spec ToolSpec, detected bool, pin Pin, toolsDir, binDir string, preferSandbox bool) ToolState {
	state := ToolState{
		Spec:                spec,
		Detected:            detected,
		Status:              StatusMissing,
		Source:              SourceNone,
		PinnedVersion:       pin.Version,
		PinSource:           pin.Source,
		InstalledVersions:   findInstalledVersions(toolsDir, spec, m.goos()),
		PrerequisiteMissing: m.checkPrerequisite(spec, toolsDir, binDir, preferSandbox),
	}

	binPath, source, activeVer := m.resolveTool(spec, pin.Version, toolsDir, binDir, preferSandbox)
	state.BinaryPath = binPath
	state.Source = source
	state.ActiveVersion = activeVer

	if source == SourceNone {
		return state
	}
	if pin.Version == "" {
		state.Status = StatusReady
		return state
	}
	if state.ActiveVersion == "" && source == SourceSystemPath {
		state.ActiveVersion = m.probeBinaryVersion(spec, binPath)
	}
	if state.ActiveVersion != "" {
		if versionMatches(state.ActiveVersion, pin.Version) {
			state.Status = StatusReady
		} else {
			state.Status = StatusVersionMismatch
		}
		return state
	}
	if source == SourceBlitzSandbox && !hasMatchingVersion(state.InstalledVersions, pin.Version) {
		state.Status = StatusVersionMismatch
		return state
	}
	state.Status = StatusReady
	return state
}

func (m *Manager) resolveTool(spec ToolSpec, pinnedVersion, toolsDir, binDir string, preferSandbox bool) (string, ToolSource, string) {
	if spec.ID == ToolRLanguageServer {
		return m.resolveRLanguageServer(toolsDir, pinnedVersion, preferSandbox)
	}
	sandboxPath, sandboxVer := m.resolveSandboxBinary(toolsDir, binDir, spec, pinnedVersion)
	sysPath, sysErr := m.lookExecutable(spec.BinaryName)
	hasSys := sysErr == nil && sysPath != ""

	if preferSandbox {
		if sandboxPath != "" {
			return sandboxPath, SourceBlitzSandbox, sandboxVer
		}
		if hasSys {
			return sysPath, SourceSystemPath, ""
		}
		return "", SourceNone, ""
	}
	if hasSys {
		return sysPath, SourceSystemPath, ""
	}
	if sandboxPath != "" {
		return sandboxPath, SourceBlitzSandbox, sandboxVer
	}
	return "", SourceNone, ""
}

func (m *Manager) resolveSandboxBinary(toolsDir, binDir string, spec ToolSpec, pinnedVersion string) (string, string) {
	goos := m.goos()
	if pinnedVersion != "" {
		if p, ver := m.findPinnedSandboxBinary(toolsDir, spec, pinnedVersion); p != "" {
			return p, ver
		}
	}
	if binName := findExecutableInDir(binDir, spec.BinaryName, goos); binName != "" {
		candidate := filepath.Join(binDir, binName)
		return candidate, extractVersionFromLink(candidate, toolsDir, spec.ID)
	}
	installed := findInstalledVersions(toolsDir, spec, goos)
	if len(installed) > 0 {
		latest := installed[len(installed)-1]
		if p := findBinaryInVersionDir(filepath.Join(toolsDir, string(spec.ID), latest), spec.BinaryName, goos); p != "" {
			return p, latest
		}
	}
	return "", ""
}

func (m *Manager) findPinnedSandboxBinary(toolsDir string, spec ToolSpec, pinnedVersion string) (string, string) {
	if ValidateVersion(pinnedVersion) != nil {
		return "", ""
	}
	goos := m.goos()
	if p := findBinaryInVersionDir(filepath.Join(toolsDir, string(spec.ID), pinnedVersion), spec.BinaryName, goos); p != "" {
		return p, pinnedVersion
	}
	installed := findInstalledVersions(toolsDir, spec, goos)
	for i := len(installed) - 1; i >= 0; i-- {
		if versionMatches(installed[i], pinnedVersion) {
			if p := findBinaryInVersionDir(filepath.Join(toolsDir, string(spec.ID), installed[i]), spec.BinaryName, goos); p != "" {
				return p, installed[i]
			}
		}
	}
	return "", ""
}

func (m *Manager) resolveRLanguageServer(toolsDir, pinnedVersion string, preferSandbox bool) (string, ToolSource, string) {
	rPath, err := m.lookExecutable("R")
	if err != nil || rPath == "" {
		return "", SourceNone, ""
	}
	sandboxVer := findSandboxRLangServerVersion(toolsDir, pinnedVersion)
	if preferSandbox && sandboxVer != "" {
		return rPath, SourceBlitzSandbox, sandboxVer
	}
	sysVer := m.probeSystemRLangServer()
	if !preferSandbox && sysVer != "" {
		return rPath, SourceSystemPath, sysVer
	}
	if sandboxVer != "" {
		return rPath, SourceBlitzSandbox, sandboxVer
	}
	if sysVer != "" {
		return rPath, SourceSystemPath, sysVer
	}
	return "", SourceNone, ""
}

func findSandboxRLangServerVersion(toolsDir, pinnedVersion string) string {
	if pinnedVersion != "" {
		if verDir, ver := findPinnedRLibDir(toolsDir, pinnedVersion); verDir != "" {
			if descVer := readRDescriptionVersion(filepath.Join(verDir, "languageserver", "DESCRIPTION")); descVer != "" {
				return descVer
			}
			return ver
		}
	}
	descPath := filepath.Join(toolsDir, "r-libs", "languageserver", "DESCRIPTION")
	if ver := readRDescriptionVersion(descPath); ver != "" {
		return ver
	}
	installed := findInstalledVersions(toolsDir, ToolSpec{ID: ToolRLanguageServer}, "")
	if len(installed) > 0 {
		return installed[len(installed)-1]
	}
	return ""
}

func findPinnedRLibDir(toolsDir, pinnedVersion string) (string, string) {
	if ValidateVersion(pinnedVersion) != nil {
		return "", ""
	}
	exact := filepath.Join(toolsDir, string(ToolRLanguageServer), pinnedVersion)
	if _, err := os.Stat(filepath.Join(exact, "languageserver", "DESCRIPTION")); err == nil {
		return exact, pinnedVersion
	}
	installed := findInstalledVersions(toolsDir, ToolSpec{ID: ToolRLanguageServer}, "")
	for i := len(installed) - 1; i >= 0; i-- {
		if versionMatches(installed[i], pinnedVersion) {
			return filepath.Join(toolsDir, string(ToolRLanguageServer), installed[i]), installed[i]
		}
	}
	return "", ""
}

func readRDescriptionVersion(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "Version:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Version:"))
		}
	}
	return ""
}

func (m *Manager) probeSystemRLangServer() string {
	rscript, err := m.lookExecutable("Rscript")
	if err != nil || rscript == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	out, err := m.runCommand(ctx, rscript, []string{"-e", `cat(as.character(packageVersion("languageserver")))`}, nil, "")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (m *Manager) probeBinaryVersion(spec ToolSpec, binPath string) string {
	// A global Windows npm install has a package.json version, whereas the .cmd
	// shim may not be directly executable or (for Pyright) doesn't accept --version.
	if m.goos() == "windows" && (spec.ID == ToolPyright || spec.ID == ToolTypeScriptLS || spec.ID == ToolTypeScript) &&
		strings.EqualFold(filepath.Ext(binPath), ".cmd") {
		dir := filepath.Dir(binPath)
		modules := filepath.Join(dir, "node_modules")
		if filepath.Base(dir) == ".bin" {
			modules = filepath.Dir(dir)
		}
		if data, err := os.ReadFile(filepath.Join(modules, string(spec.ID), "package.json")); err == nil {
			var pkg struct{ Version string }
			if json.Unmarshal(data, &pkg) == nil && pkg.Version != "" {
				return pkg.Version
			}
		}
	}
	args := []string{"--version"}
	if spec.ID == ToolGopls {
		args = []string{"version"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionProbeTimeout)
	defer cancel()
	out, err := m.runCommand(ctx, binPath, args, nil, "")
	if err != nil {
		return ""
	}
	return parseVersionOutput(string(out))
}

func parseVersionOutput(out string) string {
	if tok := semverTokenRE.FindString(out); tok != "" {
		return normalizePinVersion(tok)
	}
	firstLine, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	return normalizePinVersion(firstLine)
}

func (m *Manager) checkPrerequisite(spec ToolSpec, toolsDir, binDir string, preferSandbox bool) string {
	if spec.Prerequisite == "" {
		return ""
	}
	if prereqSpec, ok := LookupTool(spec.Prerequisite); ok {
		if p, _, _ := m.resolveTool(prereqSpec, "", toolsDir, binDir, preferSandbox); p != "" {
			return ""
		}
		return spec.Prerequisite
	}
	if p, err := m.lookExecutable(spec.Prerequisite); err == nil && p != "" {
		return ""
	}
	return spec.Prerequisite
}

func findInstalledVersions(toolsDir string, spec ToolSpec, goos string) []string {
	toolRoot := filepath.Join(toolsDir, string(spec.ID))
	entries, err := os.ReadDir(toolRoot)
	if err != nil {
		return nil
	}
	var versions []string
	for _, entry := range entries {
		ver := entry.Name()
		if !entry.IsDir() || ValidateVersion(ver) != nil {
			continue
		}
		verDir := filepath.Join(toolRoot, ver)
		if spec.ID == ToolRLanguageServer {
			if _, err := os.Stat(filepath.Join(verDir, "languageserver", "DESCRIPTION")); err == nil {
				versions = append(versions, ver)
			}
			continue
		}
		if findBinaryInVersionDir(verDir, spec.BinaryName, goos) != "" {
			versions = append(versions, ver)
		}
	}
	slices.Sort(versions)
	return versions
}

func findBinaryInVersionDir(verDir, binBase, goos string) string {
	for _, dir := range []string{filepath.Join(verDir, "bin"), verDir} {
		if name := findExecutableInDir(dir, binBase, goos); name != "" {
			return filepath.Join(dir, name)
		}
	}
	return ""
}

func isExecutableFile(path, goos string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if goos == "windows" {
		return true
	}
	return info.Mode()&0o111 != 0
}

func extractVersionFromLink(linkPath, toolsDir string, id ToolID) string {
	target, err := filepath.EvalSymlinks(linkPath)
	if err != nil {
		return ""
	}
	toolRoot := filepath.Join(toolsDir, string(id))
	if realRoot, err := filepath.EvalSymlinks(toolRoot); err == nil {
		toolRoot = realRoot
	}
	rel, err := filepath.Rel(toolRoot, target)
	if err != nil || strings.HasPrefix(rel, "..") {
		return ""
	}
	ver, _, _ := strings.Cut(rel, string(filepath.Separator))
	if ValidateVersion(ver) == nil {
		return ver
	}
	return ""
}

func preferSandboxEnabled(cfg *config.Config) bool {
	return cfg == nil || cfg.Toolchain.PreferSandboxEnabled()
}

func versionMatches(active, pinned string) bool {
	a := normalizePinVersion(active)
	p := normalizePinVersion(pinned)
	if a == "" || p == "" {
		return false
	}
	return p == "latest" || a == p || strings.HasPrefix(a, p+".")
}

func hasMatchingVersion(versions []string, pinned string) bool {
	return slices.ContainsFunc(versions, func(v string) bool {
		return versionMatches(v, pinned)
	})
}

func prependEnvPathList(env []string, key string, prefixes []string, caseInsensitive bool) []string {
	sep := string(os.PathListSeparator)
	idx := findEnvIndex(env, key, caseInsensitive)

	var existing []string
	if idx >= 0 {
		_, val, _ := strings.Cut(env[idx], "=")
		if val != "" {
			existing = strings.Split(val, sep)
		}
	}

	merged := make([]string, 0, len(prefixes)+len(existing))
	seen := make(map[string]bool, len(prefixes)+len(existing))
	for _, entry := range append(slices.Clone(prefixes), existing...) {
		if entry == "" || seen[entry] {
			continue
		}
		seen[entry] = true
		merged = append(merged, entry)
	}
	line := key + "=" + strings.Join(merged, sep)
	if idx >= 0 {
		env[idx] = line
		return env
	}
	return append(env, line)
}

func findEnvIndex(env []string, key string, caseInsensitive bool) int {
	for i, entry := range env {
		k, _, ok := strings.Cut(entry, "=")
		if ok && (k == key || (caseInsensitive && strings.EqualFold(k, key))) {
			return i
		}
	}
	return -1
}

func binaryNameForOS(base, goos string) string {
	if goos == "windows" && !strings.HasSuffix(strings.ToLower(base), ".exe") {
		return base + ".exe"
	}
	return base
}

func executableCandidates(base, goos string) []string {
	if base == "" {
		return nil
	}
	if goos != "windows" {
		return []string{base}
	}
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") {
		return []string{base}
	}
	return []string{base + ".cmd", base + ".exe", base + ".bat", base}
}

func findExecutableInDir(dir, base, goos string) string {
	for _, name := range executableCandidates(base, goos) {
		if isExecutableFile(filepath.Join(dir, name), goos) {
			return name
		}
	}
	return ""
}

func (m *Manager) lookExecutable(base string) (string, error) {
	var lastErr error
	for _, candidate := range executableCandidates(base, m.goos()) {
		p, err := m.lookPath(candidate)
		if err == nil && p != "" {
			return p, nil
		}
		if err != nil {
			lastErr = err
		}
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("%s not found", base)
}
