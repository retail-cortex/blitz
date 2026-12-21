// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Device management's machine-wide settings (spec_053 EN-10): its
// organization and workspaces folder over the person's, which they can't
// change while it's set; a file that doesn't parse keeps it managed; the
// machine's own place on each system.
func TestManagedSettings(t *testing.T) {
	keysEnv(t)
	managed := filepath.Join(t.TempDir(), "managed.toml")
	t.Setenv(ManagedEnv, managed)
	assert.False(t, Managed(), "no file")
	_, err := SetEnterpriseURL("", "https://mine.example")
	require.NoError(t, err)

	require.NoError(t, os.WriteFile(managed, []byte("[enterprise]\nurl = \"https://blitz.acme.com\"\nworkspaces_dir = \"/Users/Shared/Acme\"\n"), 0o644))
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, "https://blitz.acme.com", cfg.Enterprise.URL)
	assert.Equal(t, "/Users/Shared/Acme", cfg.Enterprise.WorkspacesDir)
	assert.True(t, cfg.Enterprise.Managed)
	_, err = SetEnterpriseURL("", "")
	assert.ErrorIs(t, err, ErrManaged)

	require.NoError(t, os.WriteFile(managed, []byte("[enterprise\nurl ="), 0o644))
	cfg, err = Load("")
	require.NoError(t, err)
	assert.Equal(t, "https://mine.example", cfg.Enterprise.URL, "a broken file sets no service")
	assert.True(t, cfg.Enterprise.Managed, "but stays managed (N26 api-client-config#16)")
	assert.True(t, Managed())
	_, err = SetEnterpriseURL("", "")
	assert.ErrorIs(t, err, ErrManaged)
	require.NotEmpty(t, cfg.Warnings)
	assert.Contains(t, cfg.Warnings[0], "device management's settings can't be read")

	t.Setenv(ManagedEnv, "")
	assert.Equal(t, filepath.Base(ManagedSettingsPath()), "managed.toml")
	assert.True(t, filepath.IsAbs(ManagedSettingsPath()))
}
