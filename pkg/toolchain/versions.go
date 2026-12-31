// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/retail-cortex/blitz/pkg/config"
)

// Pin source identifiers returned by ResolvePins (Implements: ENV-04).
const (
	PinSourceWorkspaceSettings = "workspace_settings"
	PinSourceGlobalSettings    = "global_settings"
)

var validVersionRE = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,64}$`)

// Pin records a resolved tool or runtime version together with the file or
// settings scope that declared it (Implements: ENV-04).
type Pin struct {
	Version string
	Source  string
}

// ValidateVersion checks that v is a safe, well-formed version token matching
// ^[A-Za-z0-9._+-]{1,64}$ without path traversal sequences (Implements: ENV-04).
func ValidateVersion(v string) error {
	if v == "" {
		return errors.New("version must not be empty")
	}
	if v == "." || strings.Contains(v, "..") {
		return fmt.Errorf("invalid version %q: path traversal sequence is not allowed", v)
	}
	if !validVersionRE.MatchString(v) {
		return fmt.Errorf("invalid version %q: must match %s", v, validVersionRE.String())
	}
	return nil
}

// ResolvePins resolves version pins for dir using the precedence:
// workspace [toolchain.versions] > project version files > global [toolchain.versions]
// (Implements: ENV-04).
func ResolvePins(dir string, cfg *config.Config) map[string]Pin {
	pins := make(map[string]Pin)

	globalVers, wsVers := splitConfigVersions(dir, cfg)
	applyVersionMap(pins, globalVers, PinSourceGlobalSettings)

	if strings.TrimSpace(dir) != "" {
		applyProjectVersionFiles(dir, pins)
	}

	applyVersionMap(pins, wsVers, PinSourceWorkspaceSettings)
	return pins
}

func splitConfigVersions(dir string, cfg *config.Config) (globalVers, wsVers map[string]string) {
	if cfg == nil || len(cfg.Toolchain.Versions) == 0 {
		return nil, nil
	}
	if cfg.Dir == "" {
		return nil, cfg.Toolchain.Versions
	}

	globalFile := readTOMLToolchainVersions(filepath.Join(cfg.Dir, ".env.toml"))
	var wsFile map[string]string
	if wsDir := config.WorkspaceSettingsDir(cfg.Dir, dir); wsDir != "" {
		wsFile = readTOMLToolchainVersions(filepath.Join(wsDir, ".env.toml"))
	}

	globalVers = make(map[string]string)
	wsVers = make(map[string]string)
	for tool, ver := range cfg.Toolchain.Versions {
		if _, inWS := wsFile[tool]; inWS {
			wsVers[tool] = ver
			continue
		}
		if gVer, inGlobal := globalFile[tool]; inGlobal && gVer == ver {
			globalVers[tool] = ver
			continue
		}
		wsVers[tool] = ver
	}
	return globalVers, wsVers
}

func readTOMLToolchainVersions(path string) map[string]string {
	var doc struct {
		Toolchain struct {
			Versions map[string]string `toml:"versions"`
		} `toml:"toolchain"`
	}
	if _, err := toml.DecodeFile(path, &doc); err != nil {
		return nil
	}
	return doc.Toolchain.Versions
}

func applyVersionMap(pins map[string]Pin, versions map[string]string, source string) {
	for rawTool, rawVer := range versions {
		tool := normalizePinTool(rawTool)
		ver := normalizePinVersion(rawVer)
		if tool == "" || ValidateVersion(ver) != nil {
			continue
		}
		pins[tool] = Pin{Version: ver, Source: source}
	}
}

func applyProjectVersionFiles(dir string, pins map[string]Pin) {
	// Ordered from broadest multi-tool files to most specific single-tool files.
	readToolVersionsFile(filepath.Join(dir, ".tool-versions"), pins)
	readGoModVersion(filepath.Join(dir, "go.mod"), pins)
	readPackageJSONVersions(filepath.Join(dir, "package.json"), "package.json", pins)
	if pin, ok := pins[string(ToolTypeScript)]; !ok || pin.Source == PinSourceGlobalSettings {
		applyNestedPackageJSONTypeScript(dir, pins)
	}
	readRustToolchainTOML(filepath.Join(dir, "rust-toolchain.toml"), pins)
	readSingleLineVersionFile(filepath.Join(dir, ".python-version"), "python", ".python-version", pins)
	readSingleLineVersionFile(filepath.Join(dir, ".node-version"), "node", ".node-version", pins)
	readSingleLineVersionFile(filepath.Join(dir, ".nvmrc"), "node", ".nvmrc", pins)
}

type nestedPackageJSON struct {
	path   string
	source string
	depth  int
}

func applyNestedPackageJSONTypeScript(dir string, pins map[string]Pin) {
	candidates := collectNestedPackageJSONs(dir)
	for _, cand := range candidates {
		nested := make(map[string]Pin)
		readPackageJSONVersions(cand.path, cand.source, nested)
		pin, ok := nested[string(ToolTypeScript)]
		if !ok {
			continue
		}
		pins[string(ToolTypeScript)] = pin
		if tsls, hasTSLS := nested[string(ToolTypeScriptLS)]; hasTSLS {
			if existing, exists := pins[string(ToolTypeScriptLS)]; !exists || existing.Source == PinSourceGlobalSettings {
				pins[string(ToolTypeScriptLS)] = tsls
			}
		}
		return
	}
}

func collectNestedPackageJSONs(dir string) []nestedPackageJSON {
	cleanRoot := filepath.Clean(dir)
	visited := 0
	var candidates []nestedPackageJSON

	_ = filepath.WalkDir(cleanRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == cleanRoot {
			return nil
		}
		if d.IsDir() && (shouldSkipDetectDir(d.Name()) || relativeDepth(cleanRoot, path) >= detectMaxDepth) {
			return filepath.SkipDir
		}
		visited++
		if visited > detectMaxEntries {
			return errDetectLimitReached
		}
		if d.IsDir() || d.Name() != "package.json" || filepath.Dir(path) == cleanRoot {
			return nil
		}
		if rel, err := filepath.Rel(cleanRoot, path); err == nil {
			candidates = append(candidates, nestedPackageJSON{
				path:   path,
				source: filepath.ToSlash(rel),
				depth:  relativeDepth(cleanRoot, path),
			})
		}
		return nil
	})

	slices.SortFunc(candidates, func(a, b nestedPackageJSON) int {
		if c := cmp.Compare(a.depth, b.depth); c != 0 {
			return c
		}
		return cmp.Compare(a.source, b.source)
	})
	return candidates
}

func readSingleLineVersionFile(path, tool, source string, pins map[string]Pin) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ver := normalizePinVersion(line)
		if ValidateVersion(ver) == nil {
			pins[tool] = Pin{Version: ver, Source: source}
		}
		return
	}
}

func readToolVersionsFile(path string, pins map[string]Pin) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		tool := normalizePinTool(fields[0])
		ver := normalizePinVersion(fields[1])
		if tool == "" || ValidateVersion(ver) != nil {
			continue
		}
		pins[tool] = Pin{Version: ver, Source: ".tool-versions"}
	}
}

func readRustToolchainTOML(path string, pins map[string]Pin) {
	var doc struct {
		Toolchain struct {
			Channel string `toml:"channel"`
		} `toml:"toolchain"`
	}
	if _, err := toml.DecodeFile(path, &doc); err != nil {
		return
	}
	ver := normalizePinVersion(doc.Toolchain.Channel)
	if ValidateVersion(ver) == nil {
		pins["rust"] = Pin{Version: ver, Source: "rust-toolchain.toml"}
	}
}

func readPackageJSONVersions(path, source string, pins map[string]Pin) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var pkg struct {
		PackageManager   string            `json:"packageManager"`
		Engines          map[string]string `json:"engines"`
		Dependencies     map[string]string `json:"dependencies"`
		DevDependencies  map[string]string `json:"devDependencies"`
		PeerDependencies map[string]string `json:"peerDependencies"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return
	}

	if nodeVer := normalizePinVersion(pkg.Engines["node"]); ValidateVersion(nodeVer) == nil {
		pins["node"] = Pin{Version: nodeVer, Source: source}
	}
	if pm := strings.TrimSpace(pkg.PackageManager); pm != "" {
		name, verPart, ok := strings.Cut(pm, "@")
		if ok && strings.EqualFold(strings.TrimSpace(name), "pnpm") {
			if base, _, hasHash := strings.Cut(verPart, "+"); hasHash {
				verPart = base
			}
			ver := normalizePinVersion(verPart)
			if ValidateVersion(ver) == nil {
				pins["pnpm"] = Pin{Version: ver, Source: source}
			}
		}
	}
	if tsVer := resolvePackageDepVersion("typescript", pkg.DevDependencies, pkg.Dependencies, pkg.PeerDependencies); tsVer != "" {
		pins[string(ToolTypeScript)] = Pin{Version: tsVer, Source: source}
	}
	if tslsVer := resolvePackageDepVersion("typescript-language-server", pkg.DevDependencies, pkg.Dependencies, pkg.PeerDependencies); tslsVer != "" {
		pins[string(ToolTypeScriptLS)] = Pin{Version: tslsVer, Source: source}
	}
}

func resolvePackageDepVersion(pkgName string, depMaps ...map[string]string) string {
	for _, deps := range depMaps {
		if ver := normalizeNPMPinVersion(deps[pkgName]); ver != "" {
			return ver
		}
	}
	return ""
}

func readGoModVersion(path string, pins map[string]Pin) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var goVer, toolchainVer string
	for _, line := range strings.Split(string(raw), "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		switch fields[0] {
		case "go":
			goVer = fields[1]
		case "toolchain":
			toolchainVer = strings.TrimPrefix(fields[1], "go")
		}
	}
	ver := normalizePinVersion(toolchainVer)
	if ver == "" {
		ver = normalizePinVersion(goVer)
	}
	if ValidateVersion(ver) == nil {
		pins["go"] = Pin{Version: ver, Source: "go.mod"}
	}
}

func normalizePinTool(raw string) string {
	tool := strings.ToLower(strings.TrimSpace(raw))
	switch tool {
	case "nodejs":
		return "node"
	case "golang":
		return "go"
	case "ts":
		return "typescript"
	default:
		return tool
	}
}

func normalizePinVersion(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) >= 2 && (v[0] == 'v' || v[0] == 'V') && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}

func normalizeNPMPinVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, ":/") {
		return ""
	}
	if before, _, ok := strings.Cut(s, "||"); ok {
		s = strings.TrimSpace(before)
	}
	fields := strings.Fields(stripNPMComparators(s))
	if len(fields) == 0 {
		return ""
	}
	s = stripNPMWildcardSuffix(normalizePinVersion(fields[0]))
	if s == "" || s[0] < '0' || s[0] > '9' || ValidateVersion(s) != nil {
		return ""
	}
	return s
}

func stripNPMComparators(s string) string {
	for {
		prev := s
		for _, prefix := range []string{">=", "<=", "^", "~", ">", "<", "="} {
			s = strings.TrimPrefix(s, prefix)
		}
		s = strings.TrimSpace(s)
		if s == prev {
			return s
		}
	}
}

func stripNPMWildcardSuffix(s string) string {
	for {
		trimmed := strings.TrimSuffix(s, ".x")
		trimmed = strings.TrimSuffix(trimmed, ".X")
		trimmed = strings.TrimSuffix(trimmed, ".*")
		if trimmed == s {
			return s
		}
		s = trimmed
	}
}
