// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !darwin && !linux && !windows

package tools

import (
	"fmt"
	"runtime"
)

// nativeSandbox fails on this OS: only macOS (Seatbelt) and Linux
// (bubblewrap) are supported.
func nativeSandbox(spec OSSandboxSpec) (sandboxWrapper, error) {
	return nil, fmt.Errorf("no OS sandbox implementation for %s", runtime.GOOS)
}

// sandboxHint says how to do without the sandbox when it's required and
// unavailable.
const sandboxHint = "Set sandbox.shell = \"auto\" in the settings to run commands unsandboxed"
