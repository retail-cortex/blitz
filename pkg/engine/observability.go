// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package engine

import (
	"context"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/observability"
)

// StartObservability opens the diagnostic log and, when enabled,
// OpenTelemetry export (observability.StartProcess).
func StartObservability(ctx context.Context, cfg *config.Config, version string, warn func(string)) func() {
	return observability.StartProcess(ctx, cfg, version, warn)
}
