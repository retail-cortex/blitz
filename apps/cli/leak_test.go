// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package main

import (
	"testing"

	"go.uber.org/goleak"
)

// No test may leave a goroutine running.
// opencensus's stats worker runs for the process from its package's init
// (MCP Toolbox for Databases links it, spec_046_databases).
// No test counts as a day's use: nothing is sent to Retail Cortex
// (spec_054_active_installs).
func TestMain(m *testing.M) {
	activeUse.On = func() bool { return false }
	goleak.VerifyTestMain(m, goleak.IgnoreTopFunction("go.opencensus.io/stats/view.(*worker).start"))
}
