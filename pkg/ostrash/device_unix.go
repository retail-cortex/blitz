// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build unix

package ostrash

import (
	"os"
	"syscall"
)

// sameDevice reports whether a and b are on one device (a rename between
// them works).
func sameDevice(a, b string) bool {
	ia, errA := os.Lstat(a)
	ib, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false
	}
	sa, okA := ia.Sys().(*syscall.Stat_t)
	sb, okB := ib.Sys().(*syscall.Stat_t)
	return okA && okB && sa.Dev == sb.Dev
}
