// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A stopped watcher never takes the next signal: the prompt's watcher is
// stopped as a turn starts, and the Ctrl+C that follows is the turn's.
func TestCancelOnSignalStoppedWatcherLetsGo(t *testing.T) {
	sigs := make(chan os.Signal, 1)
	for i := range 1000 {
		_, stopIdle := cancelOnSignal(context.Background(), sigs)
		stopIdle()
		turnCtx, stopTurn := cancelOnSignal(context.Background(), sigs)
		sigs <- os.Interrupt
		select {
		case <-turnCtx.Done():
		case <-time.After(5 * time.Second):
			t.Fatalf("round %d: the turn never saw the interrupt: a stopped watcher took it", i)
		}
		stopTurn()
		require.Empty(t, sigs, "round %d: the signal is still queued", i)
	}
}
