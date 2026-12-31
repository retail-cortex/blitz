// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows && !unix

package service

import (
	"context"
	"time"
)

func acquireDaemonLock(_ context.Context, _ string, _ time.Duration) (func(), error) {
	return func() {}, nil
}
