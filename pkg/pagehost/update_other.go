// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
//go:build !windows

package pagehost

// inUse reports whether err is Windows refusing a file another process
// holds open; elsewhere a running program's file can be replaced.
func inUse(error) bool { return false }
