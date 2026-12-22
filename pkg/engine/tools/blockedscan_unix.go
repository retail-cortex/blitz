// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build unix

package tools

import (
	"io/fs"
	"syscall"
)

// inode is the file's inode number (0 when the system doesn't say).
func inode(info fs.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino) // a narrower type on some systems
	}
	return 0
}
