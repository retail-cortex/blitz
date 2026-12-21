// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tui

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestChosenOptions(t *testing.T) {
	opts := []string{"lint", "unit", "e2e"}
	for _, tt := range []struct {
		in   string
		want []string
	}{
		{"1, 3", []string{"lint", "e2e"}},
		{"UNIT,lint", []string{"unit", "lint"}},
		{"2, 2, unit", []string{"unit"}},
		{"9, fuzz", []string{"9", "fuzz"}},
		{" , ", nil},
	} {
		t.Run(tt.in, func(t *testing.T) {
			assert.Equal(t, tt.want, chosenOptions(tt.in, opts))
		})
	}
}
