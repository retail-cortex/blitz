// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package bridge

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain verifies that no ACP bridge test leaks goroutines
// (Implements: ACP-08).
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, goleak.IgnoreTopFunction("go.opencensus.io/stats/view.(*worker).start"))
}
