// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !unix && !windows

package terminal

// startPTY: this system has no pseudo-terminals Blitz can use.
func startPTY(string, []string, string, []string, uint16, uint16) (process, error) {
	return nil, ErrUnsupported
}

// windowsShell is Windows' default shell: not used here.
func windowsShell() string { return "" }
