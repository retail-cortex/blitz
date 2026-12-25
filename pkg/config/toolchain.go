// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// ToolchainConfig configures isolated ~/.blitz sandbox toolchain installation
// and per-workspace version pinning ([toolchain]; Implements: ENV-02, ENV-04).
type ToolchainConfig struct {
	// PreferSandbox controls whether Blitz installs language servers and
	// managed runtimes into the isolated ~/.blitz sandbox by default
	// (default: true when unset; Implements: ENV-02).
	PreferSandbox *bool `toml:"prefer_sandbox"`
	// ToolsDir overrides the directory where Blitz installs versioned
	// runtimes and toolchains (default: ~/.blitz/tools; Implements: ENV-02).
	ToolsDir string `toml:"tools_dir"`
	// BinDir overrides the directory where Blitz installs or links
	// sandboxed executables and language servers (default: ~/.blitz/bin;
	// Implements: ENV-02).
	BinDir string `toml:"bin_dir"`
	// Versions pins tool or runtime names to specific versions, e.g.
	// go = "1.23.4" or node = "22.11.0" (Implements: ENV-04).
	Versions map[string]string `toml:"versions"`
}

// PreferSandboxEnabled reports whether isolated ~/.blitz sandbox installation
// is preferred, returning true when PreferSandbox is nil or true
// (Implements: ENV-02).
func (c ToolchainConfig) PreferSandboxEnabled() bool {
	return c.PreferSandbox == nil || *c.PreferSandbox
}

// Merge overlays over onto c without mutating either input: non-nil
// PreferSandbox and non-empty ToolsDir/BinDir replace c's values, and
// over.Versions entries merge over c.Versions (Implements: ENV-02, ENV-04).
func (c ToolchainConfig) Merge(over ToolchainConfig) ToolchainConfig {
	out := ToolchainConfig{
		ToolsDir: c.ToolsDir,
		BinDir:   c.BinDir,
	}
	if c.PreferSandbox != nil {
		v := *c.PreferSandbox
		out.PreferSandbox = &v
	}
	if over.PreferSandbox != nil {
		v := *over.PreferSandbox
		out.PreferSandbox = &v
	}
	if over.ToolsDir != "" {
		out.ToolsDir = over.ToolsDir
	}
	if over.BinDir != "" {
		out.BinDir = over.BinDir
	}
	if len(c.Versions) > 0 || len(over.Versions) > 0 {
		out.Versions = make(map[string]string, len(c.Versions)+len(over.Versions))
		maps.Copy(out.Versions, c.Versions)
		maps.Copy(out.Versions, over.Versions)
	}
	return out
}

// SaveToolchainSettings updates [toolchain] prefer_sandbox and
// [toolchain.versions] entries in path (a global or workspace .env.toml file)
// in place without clobbering unrelated settings or comments (Implements: ENV-02, ENV-04).
//
// Passing nil for preferSandbox leaves prefer_sandbox untouched. Passing nil
// for versions leaves [toolchain.versions] untouched; an empty string value in
// versions removes that tool's pin and drops [toolchain.versions] if empty.
func SaveToolchainSettings(path string, preferSandbox *bool, versions map[string]string) error {
	cleaned, keys, err := normalizeToolchainVersions(versions)
	if err != nil {
		return err
	}
	return editTOMLFile(path,
		func(doc string) string {
			return applyToolchainEdits(doc, preferSandbox, cleaned, keys)
		},
		func(check map[string]any) error {
			return verifyToolchainEdits(check, preferSandbox, cleaned, keys)
		})
}

func normalizeToolchainVersions(versions map[string]string) (map[string]string, []string, error) {
	if len(versions) == 0 {
		return nil, nil, nil
	}
	cleaned := make(map[string]string, len(versions))
	for rawTool, rawVer := range versions {
		tool := strings.TrimSpace(rawTool)
		if tool == "" {
			return nil, nil, errors.New("toolchain version pin requires a non-empty tool name")
		}
		cleaned[tool] = strings.TrimSpace(rawVer)
	}
	keys := slices.Sorted(maps.Keys(cleaned))
	return cleaned, keys, nil
}

func applyToolchainEdits(doc string, preferSandbox *bool, versions map[string]string, keys []string) string {
	if preferSandbox != nil {
		doc = setTOMLKey(doc, "toolchain", "prefer_sandbox", strconv.FormatBool(*preferSandbox))
	}
	for _, tool := range keys {
		key := tomlKey(tool)
		if ver := versions[tool]; ver == "" {
			doc = removeTOMLKey(doc, "toolchain.versions", key)
		} else {
			doc = setTOMLKey(doc, "toolchain.versions", key, strconv.Quote(ver))
		}
	}
	if len(keys) > 0 {
		doc = removeEmptyTable(doc, "toolchain.versions")
	}
	return doc
}

func verifyToolchainEdits(check map[string]any, preferSandbox *bool, versions map[string]string, keys []string) error {
	if preferSandbox != nil {
		if got := lookup(check, "toolchain", "prefer_sandbox"); got != *preferSandbox {
			return errors.New("could not update [toolchain] prefer_sandbox")
		}
	}
	vers, _ := lookup(check, "toolchain", "versions").(map[string]any)
	for _, tool := range keys {
		want := versions[tool]
		got, present := vers[tool].(string)
		if want == "" {
			if present {
				return fmt.Errorf("could not remove [toolchain.versions] %s", tool)
			}
			continue
		}
		if !present || got != want {
			return fmt.Errorf("could not update [toolchain.versions] %s", tool)
		}
	}
	return nil
}
