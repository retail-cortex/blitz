// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import "syscall"

// detached starts a process in a group of its own, so it outlives this
// one, with a console that's never shown: without one (DETACHED_PROCESS),
// each console program the service runs (git, shells) got a window of its
// own, flashing open and shut (as the tray's, apps/tray).
func detached() *syscall.SysProcAttr {
	const createNoWindow = 0x08000000
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow, HideWindow: true}
}
