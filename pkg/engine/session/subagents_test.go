// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package session

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A session's sub-agent log holds one line per event, owner-only, and goes
// with the session when it's deleted.
func TestSubagentLog(t *testing.T) {
	s, dir := newStorage(t)
	rec, err := s.CreateSession("", "t", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.AddMessage("user", "check the build"))
	require.NoError(t, s.AppendSubagentEvent(rec.ID, map[string]any{"author": "sentinel", "n": 1}))
	require.NoError(t, s.AppendSubagentEvent(rec.ID, map[string]any{"author": "sentinel", "n": 2}))
	path := filepath.Join(dir, rec.ID+subagentsSuffix)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, 2, strings.Count(string(data), "\n"), "a line per event: %s", data)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm(), "owner-only")

	assert.ErrorIs(t, s.AppendSubagentEvent("../x", nil), ErrInvalidID, "no path outside the folder")
	assert.Error(t, s.AppendSubagentEvent(rec.ID, func() {}), "an event that can't be encoded")

	_, err = s.CreateSession("", "next", "conductor")
	require.NoError(t, err)
	require.NoError(t, s.Delete(rec.ID))
	_, err = os.Stat(path)
	assert.ErrorIs(t, err, os.ErrNotExist, "deleted with its session")
}
