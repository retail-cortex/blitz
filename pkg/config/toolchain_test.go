// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolPtr(v bool) *bool { return &v }

func decodeToolchainFile(t *testing.T, path string) (Config, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var cfg Config
	_, err = toml.Decode(string(raw), &cfg)
	require.NoError(t, err, "invalid TOML:\n%s", raw)
	return cfg, string(raw)
}

// TestToolchainPreferSandboxEnabled verifies default-true semantics for
// ToolchainConfig.PreferSandboxEnabled (Implements: ENV-02).
func TestToolchainPreferSandboxEnabled(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  ToolchainConfig
		want bool
	}{
		{name: "unset nil defaults true", cfg: ToolchainConfig{}, want: true},
		{name: "explicit true", cfg: ToolchainConfig{PreferSandbox: boolPtr(true)}, want: true},
		{name: "explicit false", cfg: ToolchainConfig{PreferSandbox: boolPtr(false)}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.cfg.PreferSandboxEnabled())
		})
	}
}

// TestToolchainMerge verifies global + workspace merging for PreferSandbox,
// ToolsDir, BinDir, and Versions without mutating inputs (Implements: ENV-02, ENV-04).
func TestToolchainMerge(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		global ToolchainConfig
		over   ToolchainConfig
		want   ToolchainConfig
	}{
		{
			name: "empty global and workspace",
			want: ToolchainConfig{},
		},
		{
			name: "workspace empty preserves global",
			global: ToolchainConfig{
				PreferSandbox: boolPtr(false),
				ToolsDir:      "/global/tools",
				BinDir:        "/global/bin",
				Versions:      map[string]string{"go": "1.23.4", "node": "20.11.0"},
			},
			want: ToolchainConfig{
				PreferSandbox: boolPtr(false),
				ToolsDir:      "/global/tools",
				BinDir:        "/global/bin",
				Versions:      map[string]string{"go": "1.23.4", "node": "20.11.0"},
			},
		},
		{
			name: "workspace overrides fields and merges versions",
			global: ToolchainConfig{
				PreferSandbox: boolPtr(false),
				ToolsDir:      "/global/tools",
				BinDir:        "/global/bin",
				Versions:      map[string]string{"go": "1.23.4", "node": "20.11.0"},
			},
			over: ToolchainConfig{
				PreferSandbox: boolPtr(true),
				BinDir:        "~/ws/bin",
				Versions:      map[string]string{"node": "22.11.0", "python": "3.12.7"},
			},
			want: ToolchainConfig{
				PreferSandbox: boolPtr(true),
				ToolsDir:      "/global/tools",
				BinDir:        "~/ws/bin",
				Versions:      map[string]string{"go": "1.23.4", "node": "22.11.0", "python": "3.12.7"},
			},
		},
		{
			name: "workspace populates empty global",
			over: ToolchainConfig{
				PreferSandbox: boolPtr(false),
				ToolsDir:      "~/custom/tools",
				BinDir:        "~/custom/bin",
				Versions:      map[string]string{"rust": "1.82.0"},
			},
			want: ToolchainConfig{
				PreferSandbox: boolPtr(false),
				ToolsDir:      "~/custom/tools",
				BinDir:        "~/custom/bin",
				Versions:      map[string]string{"rust": "1.82.0"},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, tc.global.Merge(tc.over))
		})
	}
}

// TestToolchainMergeImmutability verifies Merge never aliases caller pointers
// or version maps (Implements: ENV-02, ENV-04).
func TestToolchainMergeImmutability(t *testing.T) {
	t.Parallel()
	global := ToolchainConfig{
		PreferSandbox: boolPtr(false),
		Versions:      map[string]string{"go": "1.23.0"},
	}
	over := ToolchainConfig{
		Versions: map[string]string{"node": "22.0.0"},
	}
	merged := global.Merge(over)
	*merged.PreferSandbox = true
	merged.Versions["go"] = "1.24.0"
	merged.Versions["python"] = "3.13.0"

	assert.False(t, *global.PreferSandbox)
	assert.Equal(t, map[string]string{"go": "1.23.0"}, global.Versions)
	assert.Equal(t, map[string]string{"node": "22.0.0"}, over.Versions)
}

// TestToolchainPaths verifies ToolsDir and BinDir defaults and ~ expansion
// (Implements: ENV-02).
func TestToolchainPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	cases := []struct {
		name      string
		cfg       *Config
		wantTools string
		wantBin   string
	}{
		{
			name:      "nil config defaults under ~/.blitz",
			cfg:       nil,
			wantTools: filepath.Join(home, ".blitz", "tools"),
			wantBin:   filepath.Join(home, ".blitz", "bin"),
		},
		{
			name:      "empty toolchain config defaults under ~/.blitz",
			cfg:       &Config{},
			wantTools: filepath.Join(home, ".blitz", "tools"),
			wantBin:   filepath.Join(home, ".blitz", "bin"),
		},
		{
			name: "tilde paths expand against home",
			cfg: &Config{
				Toolchain: ToolchainConfig{
					ToolsDir: "~/custom/tools",
					BinDir:   "~/custom/bin",
				},
			},
			wantTools: filepath.Join(home, "custom", "tools"),
			wantBin:   filepath.Join(home, "custom", "bin"),
		},
		{
			name: "absolute paths preserved and whitespace trimmed",
			cfg: &Config{
				Toolchain: ToolchainConfig{
					ToolsDir: "  /opt/blitz/tools  ",
					BinDir:   "  /opt/blitz/bin  ",
				},
			},
			wantTools: "/opt/blitz/tools",
			wantBin:   "/opt/blitz/bin",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantTools, ToolsDir(tc.cfg))
			assert.Equal(t, tc.wantBin, BinDir(tc.cfg))
		})
	}
}

// TestToolchainWorkspaceOverlay verifies Load and LoadWorkspace merge global
// and workspace [toolchain] tables cleanly (Implements: ENV-02, ENV-04).
func TestToolchainWorkspaceOverlay(t *testing.T) {
	root := t.TempDir()
	ws := t.TempDir()
	wsDir := WorkspaceSettingsDir(root, ws)
	require.NoError(t, os.MkdirAll(wsDir, 0o700))

	globalTOML := `
[toolchain]
prefer_sandbox = false
tools_dir = "~/global-tools"
bin_dir = "~/global-bin"

[toolchain.versions]
go = "1.23.4"
node = "20.11.0"
`
	require.NoError(t, os.WriteFile(filepath.Join(root, ".env.toml"), []byte(globalTOML), 0o600))

	wsTOML := `
[toolchain]
prefer_sandbox = true
bin_dir = "/ws/bin"

[toolchain.versions]
node = "22.11.0"
python = "3.12.7"
`
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, ".env.toml"), []byte(wsTOML), 0o600))

	globalCfg, err := Load(root)
	require.NoError(t, err)
	assert.False(t, globalCfg.Toolchain.PreferSandboxEnabled())
	assert.Equal(t, "~/global-tools", globalCfg.Toolchain.ToolsDir)
	assert.Equal(t, "~/global-bin", globalCfg.Toolchain.BinDir)
	assert.Equal(t, map[string]string{"go": "1.23.4", "node": "20.11.0"}, globalCfg.Toolchain.Versions)

	wsCfg, err := LoadWorkspace(root, ws)
	require.NoError(t, err)
	assert.True(t, wsCfg.Toolchain.PreferSandboxEnabled())
	assert.Equal(t, "~/global-tools", wsCfg.Toolchain.ToolsDir)
	assert.Equal(t, "/ws/bin", wsCfg.Toolchain.BinDir)
	assert.Equal(t, map[string]string{
		"go":     "1.23.4",
		"node":   "22.11.0",
		"python": "3.12.7",
	}, wsCfg.Toolchain.Versions)
	assert.Empty(t, wsCfg.Warnings)
}

// TestSaveToolchainSettings verifies in-place TOML persistence preserves
// comments and unrelated settings, updates prefer_sandbox and versions, and
// validates inputs (Implements: ENV-02, ENV-04).
func TestSaveToolchainSettings(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		initial       string
		preferSandbox *bool
		versions      map[string]string
		wantErr       string
		check         func(t *testing.T, cfg Config, raw string)
	}{
		{
			name:          "creates missing file with prefer_sandbox and versions",
			preferSandbox: boolPtr(false),
			versions:      map[string]string{"go": "1.23.4", "node": "22.11.0"},
			check: func(t *testing.T, cfg Config, _ string) {
				t.Helper()
				assert.False(t, cfg.Toolchain.PreferSandboxEnabled())
				assert.Equal(t, map[string]string{"go": "1.23.4", "node": "22.11.0"}, cfg.Toolchain.Versions)
			},
		},
		{
			name:          "preserves unrelated settings and comments",
			initial:       "# top comment\n[llm]\nprovider = \"gemini\"  # keep\n\n[toolchain]\ntools_dir = \"~/tools\"\n",
			preferSandbox: boolPtr(true),
			versions:      map[string]string{"rust-analyzer": "2026-01-01", "my.tool": "1.0.0"},
			check: func(t *testing.T, cfg Config, raw string) {
				t.Helper()
				assert.Contains(t, raw, "# top comment")
				assert.Contains(t, raw, "# keep")
				assert.Equal(t, "gemini", cfg.LLM.Provider)
				assert.Equal(t, "~/tools", cfg.Toolchain.ToolsDir)
				assert.True(t, cfg.Toolchain.PreferSandboxEnabled())
				assert.Equal(t, map[string]string{"rust-analyzer": "2026-01-01", "my.tool": "1.0.0"}, cfg.Toolchain.Versions)
			},
		},
		{
			name:     "nil preferSandbox leaves existing prefer_sandbox intact",
			initial:  "[toolchain]\nprefer_sandbox = false\n",
			versions: map[string]string{"python": "3.12.7"},
			check: func(t *testing.T, cfg Config, _ string) {
				t.Helper()
				assert.False(t, cfg.Toolchain.PreferSandboxEnabled())
				assert.Equal(t, map[string]string{"python": "3.12.7"}, cfg.Toolchain.Versions)
			},
		},
		{
			name:          "nil versions leaves existing versions intact",
			initial:       "[toolchain]\nprefer_sandbox = true\n\n[toolchain.versions]\ngo = \"1.23.4\"\n",
			preferSandbox: boolPtr(false),
			check: func(t *testing.T, cfg Config, _ string) {
				t.Helper()
				assert.False(t, cfg.Toolchain.PreferSandboxEnabled())
				assert.Equal(t, map[string]string{"go": "1.23.4"}, cfg.Toolchain.Versions)
			},
		},
		{
			name:     "empty version string removes pin and drops empty table",
			initial:  "[llm]\nprovider = \"gemini\"\n\n[toolchain.versions]\ngo = \"1.23.4\"\n",
			versions: map[string]string{"go": ""},
			check: func(t *testing.T, cfg Config, raw string) {
				t.Helper()
				assert.Equal(t, "gemini", cfg.LLM.Provider)
				assert.Empty(t, cfg.Toolchain.Versions)
				assert.NotContains(t, raw, "[toolchain.versions]")
			},
		},
		{
			name:     "rejects empty tool name",
			versions: map[string]string{"   ": "1.0.0"},
			wantErr:  "non-empty tool name",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), ".env.toml")
			if tc.initial != "" {
				require.NoError(t, os.WriteFile(path, []byte(tc.initial), 0o600))
			}
			err := SaveToolchainSettings(path, tc.preferSandbox, tc.versions)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			info, err := os.Stat(path)
			require.NoError(t, err)
			assert.Equal(t, fs.FileMode(0o600), info.Mode().Perm())
			cfg, raw := decodeToolchainFile(t, path)
			tc.check(t, cfg, raw)
		})
	}
}

// TestSaveToolchainSettingsErrorsAndConcurrency verifies path validation,
// verification failure detection, and concurrent lock-safe updates
// (Implements: ENV-02, ENV-04).
func TestSaveToolchainSettingsErrorsAndConcurrency(t *testing.T) {
	t.Parallel()
	t.Run("rejects empty file path", func(t *testing.T) {
		t.Parallel()
		err := SaveToolchainSettings("", boolPtr(true), nil)
		require.ErrorContains(t, err, "no configuration file path")
	})

	t.Run("verifyToolchainEdits catches mismatched decoded state", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name    string
			check   map[string]any
			prefer  *bool
			vers    map[string]string
			keys    []string
			wantErr string
		}{
			{
				name:    "prefer_sandbox mismatch",
				check:   map[string]any{"toolchain": map[string]any{"prefer_sandbox": false}},
				prefer:  boolPtr(true),
				wantErr: "prefer_sandbox",
			},
			{
				name:    "version not removed",
				check:   map[string]any{"toolchain": map[string]any{"versions": map[string]any{"go": "1.23"}}},
				vers:    map[string]string{"go": ""},
				keys:    []string{"go"},
				wantErr: "could not remove",
			},
			{
				name:    "version not updated",
				check:   map[string]any{"toolchain": map[string]any{"versions": map[string]any{"go": "1.22"}}},
				vers:    map[string]string{"go": "1.23"},
				keys:    []string{"go"},
				wantErr: "could not update",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				err := verifyToolchainEdits(tc.check, tc.prefer, tc.vers, tc.keys)
				require.ErrorContains(t, err, tc.wantErr)
			})
		}
	})

	t.Run("concurrent saves do not lose updates", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), ".env.toml")
		const workers = 8
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				errs <- SaveToolchainSettings(path, nil, map[string]string{
					fmt.Sprintf("tool-%d", idx): fmt.Sprintf("1.0.%d", idx),
				})
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		cfg, _ := decodeToolchainFile(t, path)
		assert.Len(t, cfg.Toolchain.Versions, workers)
		for i := range workers {
			assert.Equal(t, fmt.Sprintf("1.0.%d", i), cfg.Toolchain.Versions[fmt.Sprintf("tool-%d", i)])
		}
	})
}

// TestSetValueToolchain verifies SetValue supports toolchain.prefer_sandbox,
// toolchain.tools_dir, and toolchain.bin_dir in global and workspace scopes
// (Implements: ENV-02).
func TestSetValueToolchain(t *testing.T) {
	keysEnv(t)
	ws := t.TempDir()

	assert.True(t, Settable("toolchain.prefer_sandbox"))
	assert.True(t, Settable("toolchain.tools_dir"))
	assert.True(t, Settable("toolchain.bin_dir"))

	_, err := SetValue("", "", "toolchain.prefer_sandbox", "false")
	require.NoError(t, err)
	_, err = SetValue("", "", "toolchain.tools_dir", "~/g-tools")
	require.NoError(t, err)
	_, err = SetValue("", ws, "toolchain.prefer_sandbox", "true")
	require.NoError(t, err)
	_, err = SetValue("", ws, "toolchain.bin_dir", "~/w-bin")
	require.NoError(t, err)

	wsCfg, err := LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.True(t, wsCfg.Toolchain.PreferSandboxEnabled())
	assert.Equal(t, "~/g-tools", wsCfg.Toolchain.ToolsDir)
	assert.Equal(t, "~/w-bin", wsCfg.Toolchain.BinDir)

	// Clearing workspace prefer_sandbox falls back to global false.
	_, err = SetValue("", ws, "toolchain.prefer_sandbox", "")
	require.NoError(t, err)
	wsCfg, err = LoadWorkspace("", ws)
	require.NoError(t, err)
	assert.False(t, wsCfg.Toolchain.PreferSandboxEnabled())

	// Invalid bool is rejected.
	_, err = SetValue("", ws, "toolchain.prefer_sandbox", "maybe")
	require.ErrorContains(t, err, "true or false")
}

// TestToolchainReferenceSettings verifies [toolchain] settings appear in
// Reference() with documentation (Implements: ENV-02, ENV-04).
func TestToolchainReferenceSettings(t *testing.T) {
	t.Parallel()
	byKey := map[string]Setting{}
	for _, s := range Reference() {
		byKey[s.Key] = s
	}
	cases := []struct {
		key string
		typ string
	}{
		{key: "toolchain", typ: "table"},
		{key: "toolchain.prefer_sandbox", typ: "boolean"},
		{key: "toolchain.tools_dir", typ: "string"},
		{key: "toolchain.bin_dir", typ: "string"},
		{key: "toolchain.versions", typ: "table"},
		{key: "toolchain.versions.<tool>", typ: "string"},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			t.Parallel()
			s, ok := byKey[tc.key]
			require.True(t, ok, "missing %s in Reference()", tc.key)
			assert.Equal(t, tc.typ, s.Type)
			assert.NotEmpty(t, s.Doc)
		})
	}
}
