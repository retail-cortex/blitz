// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !unix

package ostrash

// sameDevice is false where there's no freedesktop trash (Windows).
func sameDevice(a, b string) bool { return false }
