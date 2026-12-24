// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginSettingsLayeringAndUnknowns(t *testing.T) {
	keysEnv(t)

	globalTOML := `
[plugins]
enable = ["alpha"]

[plugins.alpha]
limit = 10
mode = "fast"
tags = ["base"]

[plugins."my.dotted"]
enabled_flag = true
`
	writeSettings(t, globalTOML)

	ws := t.TempDir()
	wsDir := WorkspaceSettingsDir("", ws)
	require.NoError(t, os.MkdirAll(wsDir, 0o700))
	wsTOML := `
[plugins.alpha]
limit = 25

[plugins.beta]
endpoint = "https://beta.local"
`
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, ".env.toml"), []byte(wsTOML), 0o600))

	// Project file adds a tier B plugin setting override.
	projDir := filepath.Join(ws, ".blitz")
	require.NoError(t, os.MkdirAll(projDir, 0o755))
	projTOML := `
[plugins.alpha]
mode = "thorough"
`
	require.NoError(t, os.WriteFile(filepath.Join(projDir, "settings.toml"), []byte(projTOML), 0o644))

	// CheckSettings must not warn on [plugins.<name>] tables, but must still warn on scalar typos.
	assert.Empty(t, CheckSettings(globalTOML))
	assert.Empty(t, CheckSettings(wsTOML))
	typoProblems := CheckSettings("[plugins]\nenabel = [\"x\"]\n")
	require.Len(t, typoProblems, 1)
	assert.Contains(t, typoProblems[0].Message, "unknown setting plugins.enabel")

	// LoadWorkspace layers Global -> Workspace (project setting stays pending until trusted).
	cfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.Empty(t, cfg.Warnings)

	alpha := cfg.Plugins.PluginSettings("alpha")
	assert.Equal(t, map[string]any{
		"limit": int64(25),
		"mode":  "fast",
		"tags":  []any{"base"},
	}, alpha)
	assert.Equal(t, map[string]any{"enabled_flag": true}, cfg.Plugins.PluginSettings("my.dotted"))
	assert.Equal(t, map[string]any{"endpoint": "https://beta.local"}, cfg.Plugins.PluginSettings("beta"))
	assert.Nil(t, cfg.Plugins.PluginSettings("missing"))

	// Defensive copy check.
	alpha["limit"] = int64(999)
	alpha["tags"].([]any)[0] = "mutated"
	assert.Equal(t, int64(25), cfg.Plugins.PluginSettings("alpha")["limit"])
	assert.Equal(t, []any{"base"}, cfg.Plugins.PluginSettings("alpha")["tags"])

	// Project setting is pending and hashed, then applied on ApplyTrusted.
	require.NotNil(t, cfg.Project)
	assert.NotEmpty(t, cfg.Project.Hash())
	assert.Empty(t, cfg.Project.Ignored)
	require.Len(t, cfg.Project.Pending, 1)
	assert.Equal(t, ProjectPluginSetting, cfg.Project.Pending[0].Kind)
	assert.Equal(t, "alpha.mode", cfg.Project.Pending[0].Key)

	cfg.Project.ApplyTrusted(cfg)
	assert.Equal(t, map[string]any{
		"limit": int64(25),
		"mode":  "thorough",
		"tags":  []any{"base"},
	}, cfg.Plugins.PluginSettings("alpha"))
}

func TestSetAndUnsetPluginParam(t *testing.T) {
	cases := []struct {
		name       string
		pluginName string
		key        string
		val        any
		wantHeader string
		wantErr    string
	}{
		{name: "bare plugin int", pluginName: "lint-kit", key: "timeout", val: 30, wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin float", pluginName: "lint-kit", key: "ratio", val: 0.75, wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin whole float", pluginName: "lint-kit", key: "retries", val: float64(3), wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin bool", pluginName: "lint-kit", key: "strict", val: true, wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin string", pluginName: "lint-kit", key: "mode", val: "deep", wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin string_array", pluginName: "lint-kit", key: "tags", val: []string{"go", "ts"}, wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin []any", pluginName: "lint-kit", key: "globs", val: []any{"*.go"}, wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin empty array", pluginName: "lint-kit", key: "empty", val: []string{}, wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin json.Number", pluginName: "lint-kit", key: "budget", val: json.Number("42"), wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin json.Number float", pluginName: "lint-kit", key: "rate", val: json.Number("1.25"), wantHeader: "[plugins.lint-kit]"},
		{name: "bare plugin uint", pluginName: "lint-kit", key: "count", val: uint(9), wantHeader: "[plugins.lint-kit]"},
		{name: "dotted plugin quoted header", pluginName: "acme.lint", key: "mode", val: "fast", wantHeader: `[plugins."acme.lint"]`},
		{name: "bad json.Number", pluginName: "lint-kit", key: "badnum", val: json.Number("nope"), wantErr: "invalid number"},
		{name: "empty plugin name", pluginName: "", key: "k", val: "v", wantErr: "plugin name is required"},
		{name: "reserved enable", pluginName: "enable", key: "k", val: "v", wantErr: "reserved"},
		{name: "reserved disable", pluginName: "disable", key: "k", val: "v", wantErr: "reserved"},
		{name: "reserved dirs", pluginName: "dirs", key: "k", val: "v", wantErr: "reserved"},
		{name: "empty key", pluginName: "lint-kit", key: "", val: "v", wantErr: "parameter key is required"},
		{name: "NaN rejected", pluginName: "lint-kit", key: "n", val: math.NaN(), wantErr: "finite"},
		{name: "Inf rejected", pluginName: "lint-kit", key: "n", val: math.Inf(1), wantErr: "finite"},
		{name: "bad array elem", pluginName: "lint-kit", key: "a", val: []any{"ok", 1}, wantErr: "must be string"},
		{name: "unsupported type", pluginName: "lint-kit", key: "o", val: map[string]string{"a": "b"}, wantErr: "unsupported value type"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), ".env.toml")
			require.NoError(t, os.WriteFile(path, []byte("# header comment\n[ui]\ntheme = \"dark\"\n"), 0o600))

			err := SetPluginParam(path, tc.pluginName, tc.key, tc.val)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)

			rawBytes, err := os.ReadFile(path)
			require.NoError(t, err)
			text := string(rawBytes)
			assert.Contains(t, text, "# header comment")
			assert.Contains(t, text, tc.wantHeader)

			// Verify unset removes key and drops empty table.
			require.NoError(t, UnsetPluginParam(path, tc.pluginName, tc.key))
			afterBytes, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.NotContains(t, string(afterBytes), tc.wantHeader)
			assert.Contains(t, string(afterBytes), `theme = "dark"`)
		})
	}

	t.Run("unset on missing file is no-op", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.toml")
		require.NoError(t, UnsetPluginParam(missing, "lint-kit", "timeout"))
		_, err := os.Stat(missing)
		assert.True(t, os.IsNotExist(err))
	})

	t.Run("update existing key preserves sibling keys", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env.toml")
		require.NoError(t, SetPluginParam(path, "my.plug", "a", "one"))
		require.NoError(t, SetPluginParam(path, "my.plug", "b", 2))
		require.NoError(t, SetPluginParam(path, "my.plug", "a", "updated"))

		raw, err := readTOML(path)
		require.NoError(t, err)
		assert.Equal(t, "updated", lookup(raw, "plugins", "my.plug", "a"))
		assert.Equal(t, int64(2), lookup(raw, "plugins", "my.plug", "b"))

		require.NoError(t, UnsetPluginParam(path, "my.plug", "a"))
		raw, err = readTOML(path)
		require.NoError(t, err)
		assert.Nil(t, lookup(raw, "plugins", "my.plug", "a"))
		assert.Equal(t, int64(2), lookup(raw, "plugins", "my.plug", "b"))
	})
}

func TestSetPluginWorkspaceEnabledAndState(t *testing.T) {
	t.Run("state transitions preserve sibling plugins", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env.toml")
		require.NoError(t, SetPluginWorkspaceEnabled(path, "alpha", PluginWorkspaceInherit))
		_, err := os.Stat(path)
		assert.True(t, os.IsNotExist(err), "inherit on missing file should not create file")

		require.NoError(t, SetPluginWorkspaceEnabled(path, "alpha", PluginWorkspaceEnable))
		require.NoError(t, SetPluginWorkspaceEnabled(path, "beta", PluginWorkspaceDisable))
		raw, err := readTOML(path)
		require.NoError(t, err)
		assert.Equal(t, []string{"alpha"}, strs(lookup(raw, "plugins", "enable")))
		assert.Equal(t, []string{"beta"}, strs(lookup(raw, "plugins", "disable")))

		// Move alpha from enable -> disable.
		require.NoError(t, SetPluginWorkspaceEnabled(path, "alpha", PluginWorkspaceDisable))
		raw, err = readTOML(path)
		require.NoError(t, err)
		assert.Empty(t, strs(lookup(raw, "plugins", "enable")))
		assert.Equal(t, []string{"beta", "alpha"}, strs(lookup(raw, "plugins", "disable")))

		// Revert both to inherit -> cleans up [plugins] table.
		require.NoError(t, SetPluginWorkspaceEnabled(path, "alpha", PluginWorkspaceInherit))
		require.NoError(t, SetPluginWorkspaceEnabled(path, "beta", PluginWorkspaceInherit))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "[plugins]")
	})

	t.Run("invalid inputs", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), ".env.toml")
		for _, tc := range []struct {
			name, plugin, state, wantErr string
		}{
			{"empty name", "", PluginWorkspaceEnable, "plugin name is required"},
			{"reserved name", "enable", PluginWorkspaceEnable, "reserved"},
			{"bad state", "alpha", "maybe", "invalid workspace_enabled state"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err := SetPluginWorkspaceEnabled(path, tc.plugin, tc.state)
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
			})
		}
	})

	t.Run("PluginWorkspaceState precedence", func(t *testing.T) {
		cases := []struct {
			name string
			cfg  *Config
			want string
		}{
			{"nil cfg", nil, PluginWorkspaceInherit},
			{"neither", &Config{}, PluginWorkspaceInherit},
			{"enabled", &Config{Plugins: PluginsConfig{Enable: []string{"p"}}}, PluginWorkspaceEnable},
			{"disabled", &Config{Plugins: PluginsConfig{Disable: []string{"p"}}}, PluginWorkspaceDisable},
			{"disable wins over enable", &Config{Plugins: PluginsConfig{Enable: []string{"p"}, Disable: []string{"p"}}}, PluginWorkspaceDisable},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, PluginWorkspaceState(tc.cfg, "p"))
			})
		}
	})

	t.Run("ReadScopePluginSettings and ReadScopePluginWorkspaceState", func(t *testing.T) {
		cfgDir := t.TempDir()
		ws := t.TempDir()

		gPath := ScopeConfigPath(cfgDir, "")
		wPath := ScopeConfigPath(cfgDir, ws)
		require.NoError(t, SetPluginParam(gPath, "kit", "limit", 10))
		require.NoError(t, SetPluginParam(wPath, "kit", "mode", "deep"))
		require.NoError(t, SetPluginWorkspaceEnabled(wPath, "kit", PluginWorkspaceDisable))

		gSettings, err := ReadScopePluginSettings(cfgDir, "", "kit")
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"limit": int64(10)}, gSettings)

		wSettings, err := ReadScopePluginSettings(cfgDir, ws, "kit")
		require.NoError(t, err)
		assert.Equal(t, map[string]any{"mode": "deep"}, wSettings)

		wState, err := ReadScopePluginWorkspaceState(cfgDir, ws, "kit")
		require.NoError(t, err)
		assert.Equal(t, PluginWorkspaceDisable, wState)

		gState, err := ReadScopePluginWorkspaceState(cfgDir, "", "kit")
		require.NoError(t, err)
		assert.Equal(t, PluginWorkspaceInherit, gState)

		require.NoError(t, SetPluginWorkspaceEnabled(wPath, "kit", PluginWorkspaceEnable))
		wState, err = ReadScopePluginWorkspaceState(cfgDir, ws, "kit")
		require.NoError(t, err)
		assert.Equal(t, PluginWorkspaceEnable, wState)

		// Corrupt TOML surfaces errors from ReadScopePluginSettings and ReadScopePluginWorkspaceState.
		badDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(badDir, ".env.toml"), []byte("[plugins\n"), 0o600))
		_, err = ReadScopePluginSettings(badDir, "", "kit")
		assert.Error(t, err)
		_, err = ReadScopePluginWorkspaceState(badDir, "", "kit")
		assert.Error(t, err)
	})
}
