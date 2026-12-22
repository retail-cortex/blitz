// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package tray

import "syscall"

// detached is how a program the tray starts runs: in its own session, so
// it outlives the tray.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
