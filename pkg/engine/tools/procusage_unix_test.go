// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

//go:build unix

package tools

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The real sampler finds a background process's group, and the monitor
// measures it.
func TestSampleGroups(t *testing.T) {
	pm := NewProcessManager(0, 0)
	t.Cleanup(pm.Shutdown)
	pm.SetLimits(ProcessLimits{SampleEvery: 20 * time.Millisecond})
	bp, err := pm.Start("s", "sleep 30", t.TempDir())
	require.NoError(t, err)
	groups, err := sampleGroups()
	require.NoError(t, err)
	assert.Contains(t, groups, bp.pid, "its group is sampled")
	assert.Eventually(t, func() bool {
		_, info, err := pm.Output(bp.ID)
		return err == nil && info.Measured && info.MemoryBytes > 0
	}, 5*time.Second, 20*time.Millisecond)
}
