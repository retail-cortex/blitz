// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package lsp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// rootMarkers are the files that make a folder a language's project root
// (FS-61a), in tiers: the nearest folder holding one of a tier's files,
// from the file's folder up to the workspace's, is the root, and a later
// tier is looked for only when no earlier one is found. Go's go.work comes
// first, since a module in a workspace is served from the workspace. A
// language without markers, or a file with none above it, is served from
// the workspace's root.
var rootMarkers = map[string][][]string{
	"go":         {{"go.work"}, {"go.mod"}},
	"typescript": {{"tsconfig.json", "jsconfig.json", "package.json"}},
	"python":     {{"pyrightconfig.json", "pyproject.toml", "setup.py", "setup.cfg", "requirements.txt", "Pipfile", ".venv", "venv"}},
	"rust":       {{"Cargo.toml"}},
	"r":          {{"*.Rproj", "DESCRIPTION", "renv.lock", "packrat.lock", "_quarto.yml", "_quarto.yaml", ".Rprofile"}},
	"starlark":   {{"MODULE.bazel", "WORKSPACE.bazel", "WORKSPACE", "REPO.bazel"}},
}

// hasMarker reports whether dir holds a file or folder matching marker
// (an exact name, or a glob pattern such as "*.Rproj").
func hasMarker(dir, marker string) bool {
	if strings.ContainsAny(marker, "*?[") {
		matches, err := filepath.Glob(filepath.Join(dir, marker))
		return err == nil && len(matches) > 0
	}
	_, err := os.Stat(filepath.Join(dir, marker))
	return err == nil
}

// projectRoot is the folder language's server for path runs in: the
// nearest project root at or above path's folder inside the workspace,
// else the workspace's root (and for a path outside the workspace, such as
// a code block's scratch folder).
func (m *Manager) projectRoot(language, path string) string {
	dir := filepath.Dir(filepath.Clean(path))
	if !within(m.root, dir) {
		return m.root
	}
	tiers := rootMarkers[language]
	if language == "python" && m.bazel().rulesPython {
		tiers = pythonBazelMarkers
	}
	for _, tier := range tiers {
		for d := dir; ; d = filepath.Dir(d) {
			for _, f := range tier {
				if hasMarker(d, f) {
					return d
				}
			}
			if d == m.root || filepath.Dir(d) == d {
				break
			}
		}
	}
	return m.root
}

// within reports whether dir is root or inside it.
func within(root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// shown is dir as messages give it: relative to the workspace.
func (m *Manager) shown(dir string) string {
	if rel, err := filepath.Rel(m.root, dir); err == nil {
		return filepath.ToSlash(rel)
	}
	return dir
}

// tsLookPath finds tsc on PATH (a variable, for tests).
var tsLookPath = exec.LookPath

// tsserverLibFor resolves tsserver.path for host-native TypeScript servers,
// skipping Windows-host lookup when wslMode is true so a WSL-hosted
// typescript-language-server resolves its own Linux TypeScript cleanly
// (Implements: ENV-02, ENV-04).
func (m *Manager) tsserverLibFor(root, command string, wslMode bool) string {
	if wslMode {
		return ""
	}
	return m.tsserverLib(root, command)
}

// tsserverLib is the TypeScript the typescript server is given for root
// (its initializationOptions' tsserver.path): the project's own, in
// node_modules at root or a folder above it in the workspace, or in
// Bazel's output (rules_js); else the one installed beside tsc on PATH,
// or beside the server's command (a global npm install of both). "" for none: the server looks for itself,
// and says when it can't find one.
func (m *Manager) tsserverLib(root, command string) string {
	for d := root; within(m.root, d); d = filepath.Dir(d) {
		if lib := filepath.Join(d, "node_modules", "typescript", "lib"); isTSLib(lib) {
			return lib
		}
		if d == m.root || filepath.Dir(d) == d {
			break
		}
	}
	if lib := m.bazelTSLib(root); lib != "" {
		return lib
	}
	// A global install: <prefix>/bin/tsc links to
	// <prefix>/lib/node_modules/typescript/bin/tsc, and the server's
	// command to its own package beside typescript's.
	if tsc, err := tsLookPath("tsc"); err == nil {
		if real, err := filepath.EvalSymlinks(tsc); err == nil {
			if lib := filepath.Join(filepath.Dir(filepath.Dir(real)), "lib"); isTSLib(lib) {
				return lib
			}
		}
		if lib := tsLibBeside(tsc); lib != "" {
			return lib
		}
	}
	home, homeErr := os.UserHomeDir()
	if homeErr == nil && home != "" {
		binDir := filepath.Join(home, ".blitz", "bin")
		for _, name := range []string{"tsc", "tsc.cmd", "tsc.exe"} {
			if lib := tsLibBeside(filepath.Join(binDir, name)); lib != "" {
				return lib
			}
		}
	}
	if bin, err := tsLookPath(command); err == nil {
		if lib := tsLibBeside(bin); lib != "" {
			return lib
		}
	}
	if homeErr == nil && home != "" {
		binDir := filepath.Join(home, ".blitz", "bin")
		for _, name := range []string{command, command + ".cmd", command + ".exe"} {
			if lib := tsLibBeside(filepath.Join(binDir, name)); lib != "" {
				return lib
			}
		}
	}
	return ""
}

func tsLibBeside(bin string) string {
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return ""
	}
	for d := filepath.Dir(real); filepath.Dir(d) != d; d = filepath.Dir(d) {
		for _, lib := range []string{filepath.Join(d, "typescript", "lib"), filepath.Join(d, "node_modules", "typescript", "lib")} {
			if isTSLib(lib) {
				return lib
			}
		}
	}
	return ""
}

// venvDirs are the virtual environments' folders pythonPath looks for.
var venvDirs = []string{".venv", "venv"}

// pythonPath is the interpreter the python server is given for root (its
// python.pythonPath setting): a virtual environment's, in .venv or venv
// at root or a folder above it in the workspace (one shared by several
// projects). "" for none: pyright uses the python on PATH, and a
// project's pyrightconfig.json venv settings win over it either way.
func (m *Manager) pythonPath(root string) string {
	for d := root; within(m.root, d); d = filepath.Dir(d) {
		for _, v := range venvDirs {
			for _, bin := range []string{filepath.Join("bin", "python"), filepath.Join("Scripts", "python.exe")} {
				if py := filepath.Join(d, v, bin); isFile(py) {
					return py
				}
			}
		}
		if d == m.root || filepath.Dir(d) == d {
			break
		}
	}
	return ""
}

// isFile reports whether path is a file (or a link to one).
func isFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// isDir reports whether path is a directory (or a link to one).
func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// hasSubdir reports whether dir contains at least one subdirectory (following
// symlinks, since renv links packages from its cache).
func hasSubdir(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.IsDir() || isDir(filepath.Join(dir, e.Name())) {
			return true
		}
	}
	return false
}

// rLibPaths returns project-local R library directories found walking from
// root up to m.root: renv 0.x (renv/library/R-*/<platform>) and renv 1.x
// (renv/library/<os>/R-*/<platform>) directories containing package subdirs,
// plus packrat libraries (packrat/lib/<platform>/<R-version>).
func (m *Manager) rLibPaths(root string) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for d := root; within(m.root, d); d = filepath.Dir(d) {
		for _, pattern := range []string{
			filepath.Join(d, "renv", "library", "R-*", "*"),
			filepath.Join(d, "renv", "library", "*", "R-*", "*"),
		} {
			matches, _ := filepath.Glob(pattern)
			for _, p := range matches {
				if isDir(p) && hasSubdir(p) {
					add(p)
				}
			}
		}
		packrat, _ := filepath.Glob(filepath.Join(d, "packrat", "lib", "*", "*"))
		for _, p := range packrat {
			if isDir(p) {
				add(p)
			}
		}
		if d == m.root || filepath.Dir(d) == d {
			break
		}
	}
	return paths
}

// rRepoCode lists workspace files that R runs automatically on startup
// (.Rprofile, renv/activate.R), for repo-code trust prompts (VE-43a).
func (m *Manager) rRepoCode() []string {
	var out []string
	for _, rel := range []string{".Rprofile", filepath.Join("renv", "activate.R")} {
		if isFile(filepath.Join(m.root, rel)) {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	return out
}

// isTSLib reports whether lib is a TypeScript install's lib folder.
func isTSLib(lib string) bool {
	return isFile(filepath.Join(lib, "tsserver.js"))
}
