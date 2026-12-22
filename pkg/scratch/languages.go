// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package scratch

import (
	"path/filepath"
	"strings"
)

// extensionLanguages maps normalized lowercase file extensions (without leading
// dot) to canonical editor language IDs. Implements: SCR-01, SCR-06.
var extensionLanguages = map[string]string{
	"go":         "go",
	"json":       "json",
	"jsonc":      "json",
	"jsonl":      "json",
	"yaml":       "yaml",
	"yml":        "yaml",
	"toml":       "toml",
	"md":         "markdown",
	"markdown":   "markdown",
	"mdx":        "markdown",
	"sql":        "sql",
	"sh":         "shell",
	"bash":       "shell",
	"zsh":        "shell",
	"ts":         "typescript",
	"mts":        "typescript",
	"cts":        "typescript",
	"tsx":        "tsx",
	"js":         "javascript",
	"mjs":        "javascript",
	"cjs":        "javascript",
	"jsx":        "jsx",
	"py":         "python",
	"pyi":        "python",
	"rs":         "rust",
	"txt":        "plaintext",
	"text":       "plaintext",
	"log":        "plaintext",
	"html":       "html",
	"htm":        "html",
	"css":        "css",
	"scss":       "scss",
	"less":       "less",
	"xml":        "xml",
	"svg":        "xml",
	"http":       "http",
	"rest":       "http",
	"rb":         "ruby",
	"java":       "java",
	"kt":         "kotlin",
	"kts":        "kotlin",
	"c":          "c",
	"h":          "c",
	"cpp":        "cpp",
	"cc":         "cpp",
	"cxx":        "cpp",
	"hpp":        "cpp",
	"hh":         "cpp",
	"hxx":        "cpp",
	"cs":         "csharp",
	"swift":      "swift",
	"php":        "php",
	"proto":      "protobuf",
	"csv":        "csv",
	"tsv":        "csv",
	"ini":        "ini",
	"cfg":        "ini",
	"conf":       "ini",
	"env":        "dotenv",
	"diff":       "diff",
	"patch":      "diff",
	"graphql":    "graphql",
	"gql":        "graphql",
	"lua":        "lua",
	"r":          "r",
	"tf":         "hcl",
	"hcl":        "hcl",
	"dockerfile": "dockerfile",
	"makefile":   "makefile",
	"mk":         "makefile",
	"tex":        "latex",
	"latex":      "latex",
	"ps1":        "powershell",
	"bat":        "batch",
	"cmd":        "batch",
}

// LanguageForExtension returns the canonical language ID for ext (with or
// without a leading dot, case-insensitive), defaulting to "plaintext".
// Implements: SCR-01, SCR-06.
func LanguageForExtension(ext string) string {
	norm := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if lang, ok := extensionLanguages[norm]; ok {
		return lang
	}
	return "plaintext"
}

// extensionOf returns the lowercase extension of a filename without its leading
// dot, or "" when the file has no extension (including dotfiles like ".env").
func extensionOf(name string) string {
	ext := filepath.Ext(name)
	if ext == "" || ext == name {
		return ""
	}
	return strings.ToLower(strings.TrimPrefix(ext, "."))
}
