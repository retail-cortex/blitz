// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package session

import (
	"testing"

	"go.uber.org/goleak"
)

// No test may leave a goroutine running.
func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }
