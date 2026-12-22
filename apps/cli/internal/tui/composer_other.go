// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !darwin && !linux

package tui

import "os"

func watchResize() (<-chan os.Signal, func()) {
	return nil, func() {}
}
