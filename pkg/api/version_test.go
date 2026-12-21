// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestShownVersion(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"0.6.2", "v0.6.2"},
		{"0.7.0-rc.1", "v0.7.0-rc.1"},
		{"0.6.2-3-gabc1234", "v0.6.2-3-gabc1234"},
		{"dev", "dev"},
		{"abc1234-dirty.5f3e2a1", "abc1234-dirty.5f3e2a1"},
		{"", ""},
	} {
		t.Run(tc.in, func(t *testing.T) {
			assert.Equal(t, tc.want, ShownVersion(tc.in))
		})
	}
}
