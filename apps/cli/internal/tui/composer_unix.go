// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build darwin || linux

package tui

import (
	"os"
	"os/signal"

	"golang.org/x/sys/unix"
)

// watchResize subscribes to SIGWINCH and returns a channel notified on
// terminal resize together with a synchronous stop function that unsubscribes
// and closes the channel without spawning any goroutines.
func watchResize() (<-chan os.Signal, func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, unix.SIGWINCH)
	return ch, func() {
		signal.Stop(ch)
		close(ch)
	}
}
