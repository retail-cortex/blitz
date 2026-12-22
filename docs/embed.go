// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package docs carries the user docs in the programs, so help works offline
// and matches the release (spec_067_cli_parity CLP-21): the home page,
// getting started, tutorials, guide, products and releases, as the desktop
// app carries them (spec_024_desktop DSK-103). The pictures stay on the site.
package docs

import "embed"

// User is the user docs' Markdown, at its path under content/
// (content/guide/mcp.md).
//
//go:embed content/_index.md all:content/getting-started all:content/tutorials all:content/guide all:content/products all:content/releases
var User embed.FS
