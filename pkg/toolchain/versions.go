// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	readPackageJSONVersions(filepath.Join(dir, "package.json"), pins)
	readRustToolchainTOML(filepath.Join(dir, "rust-toolchain.toml"), pins)
	readSingleLineVersionFile(filepath.Join(dir, ".python-version"), "python", ".python-version", pins)
	readSingleLineVersionFile(filepath.Join(dir, ".node-version"), "node", ".node-version", pins)
	readSingleLineVersionFile(filepath.Join(dir, ".nvmrc"), "node", ".nvmrc", pins)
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

func readPackageJSONVersions(path string, pins map[string]Pin) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var pkg struct {
		PackageManager string            `json:"packageManager"`
		Engines        map[string]string `json:"engines"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return
	}

	if nodeVer := normalizePinVersion(pkg.Engines["node"]); ValidateVersion(nodeVer) == nil {
		pins["node"] = Pin{Version: nodeVer, Source: "package.json"}
	}
	if pm := strings.TrimSpace(pkg.PackageManager); pm != "" {
		name, verPart, ok := strings.Cut(pm, "@")
		if ok && strings.EqualFold(strings.TrimSpace(name), "pnpm") {
			if base, _, hasHash := strings.Cut(verPart, "+"); hasHash {
				verPart = base
			}
			ver := normalizePinVersion(verPart)
			if ValidateVersion(ver) == nil {
				pins["pnpm"] = Pin{Version: ver, Source: "package.json"}
			}
		}
	}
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
