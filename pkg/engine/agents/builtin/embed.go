// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package builtin holds the agents Blitz ships with, as Markdown files
// embedded in the binary.
package builtin

import "embed"

// FS holds the built-in agents, a Markdown file each.
//
//go:embed *.md
var FS embed.FS
