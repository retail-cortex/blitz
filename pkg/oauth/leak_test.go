// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package oauth

import (
	"testing"

	"go.uber.org/goleak"
)

// TestMain verifies that no OAuth callback server or TokenBroker goroutine leaks
// after tests finish (Implements: OAUTH-06, OAUTH-11).
func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}
