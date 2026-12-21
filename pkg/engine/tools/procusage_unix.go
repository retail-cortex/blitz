// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build unix

package tools

import (
	"context"
	"os/exec"
	"time"
)

// sampleGroups is every process group's usage, from one ps: each
// background process leads a group of its own (configureProcessGroup), so
// its group is it and its children.
func sampleGroups() (map[int]groupUsage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pgid=,time=,rss=").Output()
	if err != nil {
		return nil, err
	}
	return parseGroups(out), nil
}
