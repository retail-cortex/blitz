// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build !windows

package loginitem

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The registry's Run key is Windows's alone.
func TestRunKeyElsewhere(t *testing.T) {
	assert.Empty(t, runPath())
	assert.False(t, runInstalled())
	assert.Empty(t, runProgram())
	assert.ErrorIs(t, installRun("/b/blitz-tray"), ErrUnsupported)
	assert.ErrorIs(t, uninstallRun(), ErrUnsupported)
}
