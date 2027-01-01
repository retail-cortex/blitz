// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import "github.com/retail-cortex/blitz/pkg/atomicfile"

// GuardTestWrite refuses writes to the user's real startup ~/.blitz directory
// during go test unless BLITZ_ALLOW_REAL_CONFIG_WRITE_IN_TESTS=1 is set.
func GuardTestWrite(path string) error {
	return atomicfile.GuardTestWrite(path)
}

func guardTestWrite(path string) error {
	return atomicfile.GuardTestWrite(path)
}
