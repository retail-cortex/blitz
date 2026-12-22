// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build darwin || linux

package tui

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// A read a signal interrupted is tried again, not taken as the end of input.
func TestTTYKeysReadRetriesEINTR(t *testing.T) {
	saved := sysRead
	t.Cleanup(func() { sysRead = saved })
	calls := 0
	sysRead = func(_ int, p []byte) (int, error) {
		calls++
		if calls == 1 {
			return 0, unix.EINTR
		}
		return copy(p, "x"), nil
	}
	buf := make([]byte, 4)
	n, err := (&ttyKeys{}).read(buf)
	require.NoError(t, err)
	assert.Equal(t, "x", string(buf[:n]))
	assert.Equal(t, 2, calls)
}
