// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !unix

package tools

import "io/fs"

// inode is 0: the system has no inode numbers to compare.
func inode(fs.FileInfo) uint64 { return 0 }
