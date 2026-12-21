// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build unix

package terminal

import (
	"errors"
	"os"
	"os/exec"
	"syscall"

	"github.com/creack/pty"
)

// unixPTY is a shell in a pseudo-terminal from the system's /dev/ptmx.
type unixPTY struct {
	*os.File
	cmd *exec.Cmd
}

// startPTY starts shell in its own session, on a new pseudo-terminal.
func startPTY(shell string, args []string, dir string, env []string, cols, rows uint16) (process, error) {
	cmd := exec.Command(shell, args...)
	cmd.Dir = dir
	cmd.Env = env
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: cols, Rows: rows})
	if errors.Is(err, pty.ErrUnsupported) {
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	return &unixPTY{File: f, cmd: cmd}, nil
}

// Resize sets the pseudo-terminal's size.
func (p *unixPTY) Resize(cols, rows uint16) error {
	return pty.Setsize(p.File, &pty.Winsize{Cols: cols, Rows: rows})
}

// Wait waits for the shell, for its exit code.
func (p *unixPTY) Wait() (int, error) {
	err := p.cmd.Wait()
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		return ee.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

// HangUp sends the shell's process group SIGHUP, as closing a terminal
// window does.
func (p *unixPTY) HangUp() { p.signal(syscall.SIGHUP) }

// Kill ends the shell's process group.
func (p *unixPTY) Kill() { p.signal(syscall.SIGKILL) }

func (p *unixPTY) signal(sig syscall.Signal) {
	if p.cmd.Process == nil {
		return
	}
	// The shell leads its own session and group (pty's Setsid).
	if err := syscall.Kill(-p.cmd.Process.Pid, sig); err != nil {
		_ = p.cmd.Process.Signal(sig)
	}
}

// windowsShell is Windows' default shell: not used here.
func windowsShell() string { return "" }
