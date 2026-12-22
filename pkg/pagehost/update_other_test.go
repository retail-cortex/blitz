// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0
//go:build !windows

package pagehost

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Only Windows keeps a running program's file.
func TestInUse(t *testing.T) {
	for name, err := range map[string]error{"the English text": errors.New("used by another process"), "nil": nil} {
		t.Run(name, func(t *testing.T) {
			assert.False(t, inUse(err))
		})
	}
}
