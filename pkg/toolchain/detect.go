// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	detectMaxDepth   = 3
	detectMaxEntries = 500
)

var errDetectLimitReached = errors.New("workspace detection entry limit reached")

var detectSkipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	".blitz":       true,
}

var rootManifestTools = map[string]ToolID{
	"go.mod":           ToolGopls,
	"go.work":          ToolGopls,
	"pnpm-lock.yaml":   ToolPnpm,
	"tsconfig.json":    ToolTypeScriptLS,
	"pyproject.toml":   ToolPyright,
	"requirements.txt": ToolPyright,
	"Cargo.toml":       ToolRustAnalyzer,
	"DESCRIPTION":      ToolRLanguageServer,
	"renv.lock":        ToolRLanguageServer,
	"MODULE.bazel":     ToolStarpls,
	"WORKSPACE":        ToolStarpls,
	"WORKSPACE.bazel":  ToolStarpls,
	"BUILD":            ToolStarpls,
	"BUILD.bazel":      ToolStarpls,
}

var extensionTools = map[string]ToolID{
	".go":    ToolGopls,
	".ts":    ToolTypeScriptLS,
	".tsx":   ToolTypeScriptLS,
	".py":    ToolPyright,
	".rs":    ToolRustAnalyzer,
	".r":     ToolRLanguageServer,
	".rmd":   ToolRLanguageServer,
	".rproj": ToolRLanguageServer,
	".bzl":   ToolStarpls,
	".star":  ToolStarpls,
	".bazel": ToolStarpls,
}

var starlarkBaseNames = map[string]bool{
	"MODULE.bazel":    true,
	"WORKSPACE":       true,
	"WORKSPACE.bazel": true,
	"BUILD":           true,
	"BUILD.bazel":     true,
}

// DetectWorkspace inspects project manifests and performs a bounded shallow
// walk (max depth 3, max 500 entries) of dir to return the set of Blitz tool
// IDs relevant to the workspace (Implements: ENV-01, ENV-03).
func DetectWorkspace(dir string) map[string]bool {
	detected := make(map[string]bool)
	if strings.TrimSpace(dir) == "" {
		return detected
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return detected
	}

	detectRootManifests(dir, detected)
	detectByShallowWalk(dir, detected)
	return detected
}

func detectRootManifests(dir string, detected map[string]bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if toolID, ok := rootManifestTools[name]; ok {
			markDetected(detected, toolID)
		}
		if name == "package.json" {
			detected[string(ToolNode)] = true
			detectPackageJSON(filepath.Join(dir, name), detected)
		}
		if strings.EqualFold(filepath.Ext(name), ".rproj") {
			detected[string(ToolRLanguageServer)] = true
		}
	}
}

func detectPackageJSON(path string, detected map[string]bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var pkg struct {
		PackageManager   string            `json:"packageManager"`
		Dependencies     map[string]string `json:"dependencies"`
		DevDependencies  map[string]string `json:"devDependencies"`
		PeerDependencies map[string]string `json:"peerDependencies"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return
	}
	if strings.Contains(strings.ToLower(pkg.PackageManager), "pnpm") {
		detected[string(ToolPnpm)] = true
	}
	if packageDeclaresDep(pkg.DevDependencies, "typescript") ||
		packageDeclaresDep(pkg.Dependencies, "typescript") ||
		packageDeclaresDep(pkg.PeerDependencies, "typescript") {
		markDetected(detected, ToolTypeScript)
	}
}

func packageDeclaresDep(deps map[string]string, name string) bool {
	v, ok := deps[name]
	return ok && strings.TrimSpace(v) != ""
}

func markDetected(detected map[string]bool, toolID ToolID) {
	detected[string(toolID)] = true
	if toolID == ToolTypeScriptLS || toolID == ToolTypeScript {
		detected[string(ToolTypeScriptLS)] = true
		detected[string(ToolTypeScript)] = true
	}
}

func detectByShallowWalk(root string, detected map[string]bool) {
	cleanRoot := filepath.Clean(root)
	visited := 0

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

		name := d.Name()
		if d.IsDir() {
			if shouldSkipDetectDir(name) || relativeDepth(cleanRoot, path) >= detectMaxDepth {
				return filepath.SkipDir
			}
		}

		visited++
		if visited > detectMaxEntries {
			return errDetectLimitReached
		}
		if d.IsDir() {
			return nil
		}

		if name == "package.json" && filepath.Dir(path) != cleanRoot {
			detectPackageJSON(path, detected)
		}
		detectFileName(name, detected)
		return nil
	})
}

func shouldSkipDetectDir(name string) bool {
	return detectSkipDirs[name] || strings.HasPrefix(name, "bazel-")
}

func relativeDepth(root, path string) int {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." {
		return 0
	}
	return strings.Count(rel, string(filepath.Separator))
}

func detectFileName(name string, detected map[string]bool) {
	if starlarkBaseNames[name] {
		detected[string(ToolStarpls)] = true
		return
	}
	if name == "tsconfig.json" {
		markDetected(detected, ToolTypeScriptLS)
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	if toolID, ok := extensionTools[ext]; ok {
		markDetected(detected, toolID)
	}
}
