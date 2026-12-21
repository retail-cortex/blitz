// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package builtin holds the connector descriptors Blitz ships with
// (spec_047_connectors): categories/<id>.yaml and kinds/<id>.yaml,
// embedded in the binary.
package builtin

import "embed"

// FS holds the built-in descriptors.
//
//go:embed categories/*.yaml kinds/*.yaml
var FS embed.FS
