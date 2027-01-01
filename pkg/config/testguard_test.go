// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/retail-cortex/blitz/pkg/atomicfile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGuardTestWrite(t *testing.T) {
	realBlitz := atomicfile.RealHomeBlitzDir()
	if realBlitz == "" {
		t.Skip("no startup home directory")
	}
	realHome := filepath.Dir(realBlitz)
	tempDir := t.TempDir()

	cases := []struct {
		name    string
		path    string
		wantErr string
	}{
		{
			name:    "real env toml blocked",
			path:    filepath.Join(realBlitz, ".env.toml"),
			wantErr: "refusing to write real user config",
		},
		{
			name:    "real blitz root blocked",
			path:    realBlitz,
			wantErr: "refusing to write real user config",
		},
		{
			name:    "real workspace overlay blocked",
			path:    filepath.Join(realBlitz, "workspaces", "demo-12345678", ".env.toml"),
			wantErr: "refusing to write real user config",
		},
		{
			name:    "real trust json blocked",
			path:    filepath.Join(realBlitz, "trust.json"),
			wantErr: "refusing to write real user config",
		},
		{
			name: "sibling blitz-other allowed",
			path: filepath.Join(realHome, ".blitz-other", ".env.toml"),
		},
		{
			name: "temp dir allowed",
			path: filepath.Join(tempDir, ".env.toml"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := GuardTestWrite(tc.path)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}

	if runtime.GOOS == "windows" {
		t.Run("windows case differences blocked", func(t *testing.T) {
			upper := filepath.Join(strings.ToUpper(realBlitz), ".ENV.TOML")
			require.ErrorContains(t, GuardTestWrite(upper), "refusing to write real user config")
		})
	}

	t.Run("symlink to real blitz blocked", func(t *testing.T) {
		link := filepath.Join(t.TempDir(), "blitz-link")
		if err := os.Symlink(realBlitz, link); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
		require.ErrorContains(t, GuardTestWrite(filepath.Join(link, ".env.toml")), "refusing to write real user config")
	})

	t.Run("opt-in env var permits guard check", func(t *testing.T) {
		t.Setenv(atomicfile.AllowRealConfigWriteEnv, "1")
		require.NoError(t, GuardTestWrite(filepath.Join(realBlitz, ".env.toml")))
	})
}

func TestConfigWriteEntryPointsRefuseRealBlitzDir(t *testing.T) {
	realBlitz := atomicfile.RealHomeBlitzDir()
	if realBlitz == "" {
		t.Skip("no startup home directory")
	}

	realEnvPath := filepath.Join(realBlitz, ".env.toml")
	beforeBytes, beforeErr := os.ReadFile(realEnvPath)
	hadBefore := beforeErr == nil

	ws := t.TempDir()
	probeProfile := "zztestguardprobe"

	cases := []struct {
		name string
		fn   func() error
	}{
		{"SaveUILocale", func() error { _, err := SaveUILocale(realBlitz, "es"); return err }},
		{"WriteSettingsFile", func() error { _, _, err := WriteSettingsFile(realBlitz, "", "[ui]\nlocale = \"fr\"\n"); return err }},
		{"SetValue", func() error { _, err := SetValue(realBlitz, "", "ui.locale", "de"); return err }},
		{"SetAPIKey", func() error { _, err := SetAPIKey(realBlitz, "", "gemini", "AIza-never-written"); return err }},
		{"SetProvider", func() error {
			_, err := SetProvider(realBlitz, "", ProviderChoice{Provider: "gemini", Key: "AIza-never-written"})
			return err
		}},
		{"TrustStore.Set", func() error { return OpenTrustStore(realBlitz).Set(ws, "deadbeef", true) }},
		{"HashTrust.Trust", func() error { return OpenSkillTrust(realBlitz).Trust(ws, "deadbeef") }},
		{"BrowserProfiles.Create", func() error { _, err := OpenBrowserProfiles(realBlitz).Create(probeProfile, time.Now()); return err }},
		{"ConnectorScope.Set", func() error { return OpenConnectorScope(realBlitz).Set(ws, "global/db/shop", false) }},
		{"EnsureHomeWorkspace", func() error { _, err := EnsureHomeWorkspace(realBlitz); return err }},
		{"EnsureScratchWorkspace", func() error { _, err := EnsureScratchWorkspace(realBlitz); return err }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.fn()
			require.ErrorContains(t, err, "refusing to write real user config")
		})
	}

	assert.NoDirExists(t, filepath.Join(realBlitz, "browser", "profiles", probeProfile))

	afterBytes, afterErr := os.ReadFile(realEnvPath)
	if hadBefore {
		require.NoError(t, afterErr)
		assert.Equal(t, beforeBytes, afterBytes, "real ~/.blitz/.env.toml must remain untouched")
		return
	}
	assert.True(t, errors.Is(afterErr, os.ErrNotExist), "real ~/.blitz/.env.toml must not be created")
}
