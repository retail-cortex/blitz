// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package tools

import "os/exec"

// nativePrepare has nothing to do to a command: the sandbox wraps its argv
// (nativeSandbox).
func nativePrepare(OSSandboxSpec) func(*exec.Cmd) (func(), error) { return nil }

// platformWritableDirs is nil: DefaultShellWritableDirs' list holds here.
func platformWritableDirs() []string { return nil }

// sandboxLimits says what the sandbox doesn't confine here: nothing it
// says it does.
const sandboxLimits = ""
