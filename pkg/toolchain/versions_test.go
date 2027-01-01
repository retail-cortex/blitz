// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package toolchain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestValidateVersion verifies strict version validation and path traversal
// rejection (Implements: ENV-04).
func TestValidateVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		version string
		wantErr string
	}{
		{name: "semver", version: "22.14.0"},
		{name: "v-prefixed semver", version: "v0.16.2"},
		{name: "prerelease and build metadata", version: "1.23.4-rc.1+build_2"},
		{name: "date release tag", version: "2025-01-06"},
		{name: "latest token", version: "latest"},
		{name: "max length 64", version: strings.Repeat("a", 64)},
		{name: "empty rejected", version: "", wantErr: "must not be empty"},
		{name: "too long rejected", version: strings.Repeat("a", 65), wantErr: "must match"},
		{name: "single dot rejected", version: ".", wantErr: "path traversal"},
		{name: "double dot rejected", version: "..", wantErr: "path traversal"},
		{name: "embedded double dot rejected", version: "1.2..3", wantErr: "path traversal"},
		{name: "slash rejected", version: "1.0/../../etc", wantErr: "path traversal"},
		{name: "single slash rejected", version: "lts/iron", wantErr: "must match"},
		{name: "backslash rejected", version: `1.0\evil`, wantErr: "must match"},
		{name: "semicolon metacharacter rejected", version: "1.0;rm", wantErr: "must match"},
		{name: "subshell metacharacter rejected", version: "$(id)", wantErr: "must match"},
		{name: "whitespace rejected", version: "1.0 2.0", wantErr: "must match"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateVersion(tc.version)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TestResolvePinsProjectFiles verifies parsing of all standard project version
// files and safe ignoring of malformed or invalid entries (Implements: ENV-04).
func TestResolvePinsProjectFiles(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		files map[string]string
		want  map[string]Pin
	}{
		{
			name:  "nvmrc strips leading v and ignores comments",
			files: map[string]string{".nvmrc": "# node pin\n  v22.11.0  \n"},
			want:  map[string]Pin{"node": {Version: "22.11.0", Source: ".nvmrc"}},
		},
		{
			name:  "node-version parsed",
			files: map[string]string{".node-version": "20.18.1\n"},
			want:  map[string]Pin{"node": {Version: "20.18.1", Source: ".node-version"}},
		},
		{
			name:  "nvmrc overrides node-version",
			files: map[string]string{".node-version": "20.18.1", ".nvmrc": "22.11.0"},
			want:  map[string]Pin{"node": {Version: "22.11.0", Source: ".nvmrc"}},
		},
		{
			name:  "python-version parsed",
			files: map[string]string{".python-version": "3.12.7\n"},
			want:  map[string]Pin{"python": {Version: "3.12.7", Source: ".python-version"}},
		},
		{
			name: "rust-toolchain.toml parsed",
			files: map[string]string{
				"rust-toolchain.toml": "[toolchain]\nchannel = \"1.82.0\"\n",
			},
			want: map[string]Pin{"rust": {Version: "1.82.0", Source: "rust-toolchain.toml"}},
		},
		{
			name: "tool-versions normalizes aliases and ignores comments",
			files: map[string]string{
				".tool-versions": "# asdf\nnodejs 22.10.0 # comment\ngolang 1.23.4\npython 3.12.6\npnpm 9.14.0\n",
			},
			want: map[string]Pin{
				"node":   {Version: "22.10.0", Source: ".tool-versions"},
				"go":     {Version: "1.23.4", Source: ".tool-versions"},
				"python": {Version: "3.12.6", Source: ".tool-versions"},
				"pnpm":   {Version: "9.14.0", Source: ".tool-versions"},
			},
		},
		{
			name: "package.json extracts exact node engine and pnpm packageManager without hash",
			files: map[string]string{
				"package.json": `{"packageManager":"pnpm@9.15.4+sha512.deadbeef","engines":{"node":"v22.14.0"}}`,
			},
			want: map[string]Pin{
				"node": {Version: "22.14.0", Source: "package.json"},
				"pnpm": {Version: "9.15.4", Source: "package.json"},
			},
		},
		{
			name: "package.json suggests typescript from devDependencies over dependencies and peerDependencies",
			files: map[string]string{
				"package.json": `{
					"devDependencies":{"typescript":"^5.8.3","typescript-language-server":"~4.3.3"},
					"dependencies":{"typescript":"^5.7.0"},
					"peerDependencies":{"typescript":">=5.6.0 <6"}
				}`,
			},
			want: map[string]Pin{
				"typescript":                 {Version: "5.8.3", Source: "package.json"},
				"typescript-language-server": {Version: "4.3.3", Source: "package.json"},
			},
		},
		{
			name: "package.json falls back from dependencies to peerDependencies for typescript",
			files: map[string]string{
				"package.json": `{
					"devDependencies":{"typescript":"workspace:*"},
					"dependencies":{"typescript":"latest"},
					"peerDependencies":{"typescript":">=5.8.0 <6"}
				}`,
			},
			want: map[string]Pin{
				"typescript": {Version: "5.8.0", Source: "package.json"},
			},
		},
		{
			name: "nested monorepo package.json suggests typescript sorted by depth then path",
			files: map[string]string{
				"apps/desktop/web/package.json": `{"devDependencies":{"typescript":"^5.8.3"}}`,
				"packages/b/package.json":       `{"devDependencies":{"typescript":"~5.7.2"}}`,
				"packages/a/package.json":       `{"name":"no-ts"}`,
				"node_modules/pkg/package.json": `{"dependencies":{"typescript":"^5.0.0"}}`,
			},
			want: map[string]Pin{
				"typescript": {Version: "5.7.2", Source: "packages/b/package.json"},
			},
		},
		{
			name: "nested monorepo package.json at depth 3 suggests typescript when shallower packages absent",
			files: map[string]string{
				"apps/desktop/web/package.json": `{"devDependencies":{"typescript":"5.9.x"}}`,
			},
			want: map[string]Pin{
				"typescript": {Version: "5.9", Source: "apps/desktop/web/package.json"},
			},
		},
		{
			name: "package.json skips non-exact node range",
			files: map[string]string{
				"package.json": `{"engines":{"node":">=20.0.0"}}`,
			},
			want: map[string]Pin{},
		},
		{
			name: "go.mod prefers toolchain directive over go directive",
			files: map[string]string{
				"go.mod": "module example.com/app\n\ngo 1.23.0\ntoolchain go1.23.4 // comment\n",
			},
			want: map[string]Pin{"go": {Version: "1.23.4", Source: "go.mod"}},
		},
		{
			name: "go.mod falls back to go directive when toolchain absent",
			files: map[string]string{
				"go.mod": "module example.com/app\n\ngo 1.22.5\n",
			},
			want: map[string]Pin{"go": {Version: "1.22.5", Source: "go.mod"}},
		},
		{
			name: "invalid versions in project files are ignored",
			files: map[string]string{
				".nvmrc":              "../evil",
				".python-version":     "3.12;rm -rf /",
				"rust-toolchain.toml": "invalid toml ===",
				".tool-versions":      "node lts/iron\nmalformed_single_col\n",
			},
			want: map[string]Pin{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			for rel, content := range tc.files {
				writeWorkspaceFile(t, dir, rel, content)
			}
			got := ResolvePins(dir, nil)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestResolvePinsPrecedence verifies workspace [toolchain.versions] > project
// version files > global [toolchain.versions] precedence (Implements: ENV-04).
func TestResolvePinsPrecedence(t *testing.T) {
	t.Parallel()

	cfgRoot := t.TempDir()
	ws := t.TempDir()
	wsCfgDir := config.WorkspaceSettingsDir(cfgRoot, ws)
	require.NoError(t, os.MkdirAll(wsCfgDir, 0o700))

	// Global settings pin node, python, and starpls.
	globalTOML := `
[toolchain.versions]
node = "18.20.0"
python = "3.11.9"
starpls = "0.1.20"
`
	require.NoError(t, os.WriteFile(filepath.Join(cfgRoot, ".env.toml"), []byte(globalTOML), 0o600))

	// Workspace settings pin node (must beat .nvmrc) and gopls.
	wsTOML := `
[toolchain.versions]
node = "22.14.0"
gopls = "0.16.2"
`
	require.NoError(t, os.WriteFile(filepath.Join(wsCfgDir, ".env.toml"), []byte(wsTOML), 0o600))

	// Project files pin node (beaten by workspace) and python (must beat global).
	writeWorkspaceFile(t, ws, ".nvmrc", "20.11.0\n")
	writeWorkspaceFile(t, ws, ".python-version", "3.12.7\n")

	cfg, err := config.LoadWorkspace(cfgRoot, ws)
	require.NoError(t, err)

	got := ResolvePins(ws, cfg)
	assert.Equal(t, map[string]Pin{
		"node":    {Version: "22.14.0", Source: PinSourceWorkspaceSettings},
		"gopls":   {Version: "0.16.2", Source: PinSourceWorkspaceSettings},
		"python":  {Version: "3.12.7", Source: ".python-version"},
		"starpls": {Version: "0.1.20", Source: PinSourceGlobalSettings},
	}, got)

	// In-memory config without Dir treats Versions as workspace_settings.
	memCfg := &config.Config{
		Toolchain: config.ToolchainConfig{
			Versions: map[string]string{"node": "23.1.0", "ts": "5.8.3", "invalid": "../bad"},
		},
	}
	memPins := ResolvePins(ws, memCfg)
	assert.Equal(t, Pin{Version: "23.1.0", Source: PinSourceWorkspaceSettings}, memPins["node"])
	assert.Equal(t, Pin{Version: "5.8.3", Source: PinSourceWorkspaceSettings}, memPins["typescript"])
	assert.Equal(t, Pin{Version: "3.12.7", Source: ".python-version"}, memPins["python"])
	_, hasInvalid := memPins["invalid"]
	assert.False(t, hasInvalid)
}

// TestNormalizeNPMPinVersion verifies npm range/comparator stripping and
// rejection of wildcards, tags, protocol specs, and invalid versions
// (Implements: ENV-04).
func TestNormalizeNPMPinVersion(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "exact semver", raw: "5.8.3", want: "5.8.3"},
		{name: "caret range", raw: "^5.8.3", want: "5.8.3"},
		{name: "tilde range", raw: "~5.8.3", want: "5.8.3"},
		{name: "gte compound range", raw: ">=5.8.0 <6", want: "5.8.0"},
		{name: "gte with space", raw: ">= 5.8.0 < 6", want: "5.8.0"},
		{name: "lte comparator", raw: "<=5.8.3", want: "5.8.3"},
		{name: "gt comparator", raw: ">5.8.0", want: "5.8.0"},
		{name: "lt comparator", raw: "<6.0.0", want: "6.0.0"},
		{name: "equals and v prefix", raw: "=v5.8.3", want: "5.8.3"},
		{name: "uppercase V prefix", raw: "V5.8.3", want: "5.8.3"},
		{name: "major wildcard x", raw: "5.x", want: "5"},
		{name: "major wildcard X", raw: "5.X", want: "5"},
		{name: "major wildcard star", raw: "5.*", want: "5"},
		{name: "minor wildcard", raw: "5.8.x", want: "5.8"},
		{name: "or range picks first branch", raw: "^5.7.0 || ^5.8.0", want: "5.7.0"},
		{name: "prerelease semver", raw: "^5.9.0-beta.1", want: "5.9.0-beta.1"},
		{name: "empty rejected", raw: "   ", want: ""},
		{name: "star wildcard rejected", raw: "*", want: ""},
		{name: "latest dist tag rejected", raw: "latest", want: ""},
		{name: "next dist tag rejected", raw: "next", want: ""},
		{name: "workspace protocol rejected", raw: "workspace:*", want: ""},
		{name: "workspace caret rejected", raw: "workspace:^5.8.0", want: ""},
		{name: "catalog protocol rejected", raw: "catalog:", want: ""},
		{name: "https url rejected", raw: "https://example.com/typescript.tgz", want: ""},
		{name: "git url rejected", raw: "git+https://github.com/microsoft/TypeScript.git", want: ""},
		{name: "file protocol rejected", raw: "file:../typescript", want: ""},
		{name: "github shorthand rejected", raw: "microsoft/TypeScript", want: ""},
		{name: "path traversal rejected", raw: "^5.8..0", want: ""},
		{name: "shell metachar rejected", raw: "^5.8.0;rm", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, normalizeNPMPinVersion(tc.raw))
		})
	}
}
