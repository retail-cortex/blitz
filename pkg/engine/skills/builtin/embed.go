// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package builtin holds the skills Blitz ships with (a SKILL.md each),
// embedded in the binary.
package builtin

import "embed"

// FS holds the built-in skills, a folder with a SKILL.md and optional
// references/*.md files each.
//
//go:embed */SKILL.md */references/*.md
var FS embed.FS
