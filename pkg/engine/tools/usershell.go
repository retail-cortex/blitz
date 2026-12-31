// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"os/exec"
	goruntime "runtime"
)

// UserCommand is a command the user typed after "!", as their own shell
// would run it (bash, else sh; PowerShell on Windows) in dir: not an
// agent action, so neither the sandbox nor the command policy applies. It
// runs in its own process group, which ctx's end kills whole.
func UserCommand(ctx context.Context, dir, command string) *exec.Cmd {
	var sh CommandShell
	if goruntime.GOOS == "windows" {
		sh, _ = ResolveCommandShell("")
	}
	return UserCommandIn(ctx, sh, dir, command)
}

// UserCommandIn is UserCommand in the shell sh (the workspace's command
// shell); with none, UserCommand's.
func UserCommandIn(ctx context.Context, sh CommandShell, dir, command string) *exec.Cmd {
	var cmd *exec.Cmd
	switch {
	case sh.Kind != "" && sh != bashShell: // chosen: bash by name keeps the fallback to sh
		argv := sh.argvInDir(dir, command)
		cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
		if sh.Kind == ShellCmd {
			setCmdLine(cmd, sh.cmdLine(command))
		}
	default:
		sh := "sh"
		if _, err := exec.LookPath("bash"); err == nil {
			sh = "bash"
		}
		cmd = exec.CommandContext(ctx, sh, "-c", command)
	}
	if sh.Kind != ShellWSL || !isUNCPath(dir) {
		cmd.Dir = dir
	}
	configureProcessGroup(cmd)
	return cmd
}
