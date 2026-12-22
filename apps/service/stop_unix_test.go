// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build unix

package main

import (
	"context"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Asked to stop (SIGTERM: a cloud runner's stop, a service manager's), the
// service and a job's run get a cancelled context rather than being
// killed, so they can save what they did.
func TestUntilStopped(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, stop := untilStopped(context.Background())
			defer stop()
			require.NoError(t, syscall.Kill(os.Getpid(), sig))
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second):
				t.Fatal("not cancelled")
			}
		})
	}
}
