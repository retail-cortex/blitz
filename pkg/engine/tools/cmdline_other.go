// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package tools

import "os/exec"

// setCmdLine does nothing: only Windows has a command line apart from the
// arguments.
func setCmdLine(*exec.Cmd, string) {}
