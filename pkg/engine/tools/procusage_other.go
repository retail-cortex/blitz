// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !unix

package tools

import "errors"

// errNotSampled: CPU and memory aren't sampled here (Windows); only
// processes left running are flagged.
var errNotSampled = errors.New("process usage isn't sampled on this system")

// sampleGroups isn't available here.
func sampleGroups() (map[int]groupUsage, error) { return nil, errNotSampled }
