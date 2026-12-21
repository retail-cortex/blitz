// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package client

import (
	"testing"

	"go.uber.org/goleak"
)

// No test may leave a goroutine running.
// opencensus's stats worker runs for the process from its package's init
// (MCP Toolbox for Databases links it, spec_046_databases).
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, goleak.IgnoreTopFunction("go.opencensus.io/stats/view.(*worker).start"))
}
