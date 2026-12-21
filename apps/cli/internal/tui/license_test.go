// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// /license shows the NOTICE, the full license, or the third-party
// notices; anything else is refused.
func TestLicenseCommand(t *testing.T) {
	app := newFullApp(t)
	ctx := context.Background()
	for arg, want := range map[string]string{
		"":             "Copyright 2026 Retail Cortex",
		" full":        "TERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION",
		" third-party": "THIRD-PARTY NOTICES",
		" bogus":       "unknown license text",
	} {
		t.Run(arg, func(t *testing.T) {
			out := captureStdout(t, func() {
				handled, err := HandleCommand(ctx, "/license"+arg, app)
				assert.True(t, handled, "/license%s: handled %v, %v", arg, handled, err)
				assert.NoError(t, err, "/license%s: handled %v,", arg, handled)
			})
			assert.Contains(t, out, want, "/license%s: no %q in\n%.300s", arg, want, out)
		})
	}
}
