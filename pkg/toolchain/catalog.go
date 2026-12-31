// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package toolchain provides workspace language detection, per-workspace
// version pin resolution, isolated ~/.blitz sandbox installation, and
// executable/environment resolution for Blitz-supported language servers
// and runtimes (Implements: ENV-01, ENV-02, ENV-03, ENV-04).
package toolchain

import (
	"runtime"
	"slices"
)

// ToolID uniquely identifies a Blitz-managed language server or runtime
// (Implements: ENV-01, ENV-03).
type ToolID string

// Canonical tool identifiers supported by the Blitz toolchain manager
// (Implements: ENV-03).
const (
	ToolGopls           ToolID = "gopls"
	ToolNode            ToolID = "node"
	ToolPnpm            ToolID = "pnpm"
	ToolTypeScriptLS    ToolID = "typescript-language-server"
	ToolTypeScript      ToolID = "typescript"
	ToolPyright         ToolID = "pyright"
	ToolRustAnalyzer    ToolID = "rust-analyzer"
	ToolRLanguageServer ToolID = "r-languageserver"
	ToolStarpls         ToolID = "starpls"
)

// ToolKind categorizes a managed tool as a language server or runtime
// (Implements: ENV-01, ENV-03).
type ToolKind string

const (
	// KindLSP identifies a Language Server Protocol server.
	KindLSP ToolKind = "lsp"
	// KindRuntime identifies a language runtime or package manager.
	KindRuntime ToolKind = "runtime"
)

// ToolSpec describes a supported language server or runtime in Blitz's
// toolchain catalog (Implements: ENV-01, ENV-02, ENV-03).
type ToolSpec struct {
	ID                 ToolID
	DisplayName        string
	Kind               ToolKind
	Language           string
	BinaryName         string
	DefaultInstallHint string
	Prerequisite       string
	SandboxInstallable bool
}

var catalogSpecs = []ToolSpec{
	{
		ID:                 ToolGopls,
		DisplayName:        "gopls (Go)",
		Kind:               KindLSP,
		Language:           "go",
		BinaryName:         "gopls",
		DefaultInstallHint: "go install golang.org/x/tools/gopls@latest",
		Prerequisite:       "go",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolNode,
		DisplayName:        "Node.js",
		Kind:               KindRuntime,
		Language:           "node",
		BinaryName:         "node",
		DefaultInstallHint: "Install Node.js from https://nodejs.org",
		Prerequisite:       "",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolPnpm,
		DisplayName:        "pnpm",
		Kind:               KindRuntime,
		Language:           "node",
		BinaryName:         "pnpm",
		DefaultInstallHint: "npm install -g pnpm",
		Prerequisite:       "",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolTypeScriptLS,
		DisplayName:        "TypeScript Language Server",
		Kind:               KindLSP,
		Language:           "typescript",
		BinaryName:         "typescript-language-server",
		DefaultInstallHint: "npm install -g typescript-language-server typescript",
		Prerequisite:       "node",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolTypeScript,
		DisplayName:        "TypeScript",
		Kind:               KindRuntime,
		Language:           "typescript",
		BinaryName:         "tsc",
		DefaultInstallHint: "npm install -g typescript",
		Prerequisite:       "node",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolPyright,
		DisplayName:        "Pyright (Python)",
		Kind:               KindLSP,
		Language:           "python",
		BinaryName:         "pyright-langserver",
		DefaultInstallHint: "npm install -g pyright",
		Prerequisite:       "node",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolRustAnalyzer,
		DisplayName:        "rust-analyzer (Rust)",
		Kind:               KindLSP,
		Language:           "rust",
		BinaryName:         "rust-analyzer",
		DefaultInstallHint: "rustup component add rust-analyzer",
		Prerequisite:       "",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolRLanguageServer,
		DisplayName:        "R languageserver",
		Kind:               KindLSP,
		Language:           "r",
		BinaryName:         "R",
		DefaultInstallHint: `Rscript -e 'install.packages("languageserver", repos="https://cloud.r-project.org")'`,
		Prerequisite:       "R",
		SandboxInstallable: true,
	},
	{
		ID:                 ToolStarpls,
		DisplayName:        "starpls (Starlark)",
		Kind:               KindLSP,
		Language:           "starlark",
		BinaryName:         "starpls",
		DefaultInstallHint: "Download starpls from https://github.com/withered-magic/starpls/releases",
		Prerequisite:       "",
		SandboxInstallable: true,
	},
}

// Catalog returns a copy of all Blitz-supported language servers and runtimes
// in canonical display order (Implements: ENV-01, ENV-03).
func Catalog() []ToolSpec {
	return slices.Clone(catalogSpecs)
}

// InstallHint returns a platform-appropriate installation command for s on
// goos, defaulting to runtime.GOOS when goos is empty (Implements: ENV-01, ENV-03).
func (s ToolSpec) InstallHint(goos string) string {
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "windows" {
		switch s.ID {
		case ToolRLanguageServer:
			return `Rscript -e "install.packages(\"languageserver\", repos=\"https://cloud.r-project.org\")"`
		case ToolNode:
			return "blitz env install node (or winget install OpenJS.NodeJS)"
		case ToolPyright:
			return "blitz env install pyright (or npm install -g pyright / winget install Microsoft.Pyright)"
		case ToolTypeScriptLS:
			return "blitz env install typescript-language-server (or npm install -g typescript-language-server typescript)"
		case ToolTypeScript:
			return "blitz env install typescript (or npm install -g typescript)"
		case ToolPnpm:
			return "blitz env install pnpm (or npm install -g pnpm / winget install pnpm.pnpm)"
		case ToolStarpls:
			return "blitz env install starpls"
		}
	}
	return s.DefaultInstallHint
}

// LookupTool returns the ToolSpec for id and whether it exists in the catalog
// (Implements: ENV-01, ENV-03).
func LookupTool(id string) (ToolSpec, bool) {
	target := ToolID(id)
	for _, spec := range catalogSpecs {
		if spec.ID == target {
			return spec, true
		}
	}
	return ToolSpec{}, false
}
