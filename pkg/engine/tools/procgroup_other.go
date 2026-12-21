// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !unix && !windows

package tools

import (
	"os"
	"os/exec"
)

// configureProcessGroup is a no-op on platforms without POSIX process groups;
// cancellation falls back to killing the direct child.
func configureProcessGroup(cmd *exec.Cmd) {}

func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

// guardArgv is not available without POSIX shells; commands run unguarded.
func guardArgv(argv []string) ([]string, *os.File, func(), error) {
	return argv, nil, func() {}, nil
}

// inGroup does nothing here: there is nothing to hold the command's
// processes together.
func inGroup(*exec.Cmd) func() { return func() {} }
