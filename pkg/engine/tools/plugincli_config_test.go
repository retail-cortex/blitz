// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/plugins"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type directPluginConfigBox struct{}

func (directPluginConfigBox) Name() string { return "direct-config-test" }

func (directPluginConfigBox) Run(ctx context.Context, req ScriptRequest) (ScriptResult, error) {
	cmd := exec.CommandContext(ctx, req.Argv[0], req.Argv[1:]...)
	cmd.Dir = req.Dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}, req.Env...)
	cmd.Stdin = req.Stdin
	cmd.Stdout = req.Stdout
	cmd.Stderr = req.Stderr
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ScriptResult{ExitCode: ee.ExitCode()}, nil
		}
		return ScriptResult{}, err
	}
	return ScriptResult{ExitCode: 0}, nil
}

func TestPluginCLIConfigEnvDelivery(t *testing.T) {
	if _, err := SystemPython(); err != nil {
		t.Skip(err)
	}
	wsDir := evalTempDir(t)
	ws, err := OpenWorkspace(WorkspaceOptions{Dir: wsDir})
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })

	runner := NewPluginCLI(PluginCLIConfig{
		Workspace: ws,
		Envs:      NewPyEnvs(filepath.Join(evalTempDir(t), "envs"), config.PackagePolicy{}),
		Box:       directPluginConfigBox{},
	})

	const cliTOML = `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "dump"
summary = "Print BLITZ_PLUGIN_CONFIG"
`
	const mainPy = `import os, sys
print(os.environ.get("BLITZ_PLUGIN_CONFIG", ""))
`
	const paramsJSON = `[
		{"display_name":"Timeout","description":"Seconds","key":"timeout","type":"number","default_value":30},
		{"display_name":"Mode","description":"Mode","key":"mode","type":"select","default_value":"fast","list_values":["fast","deep"]},
		{"display_name":"Strict","description":"Strict","key":"strict","type":"boolean","default_value":false}
	]`

	withParams, hashWithParams := makePluginDir(t, map[string]string{
		"plugin.toml":            "name = \"cfg-cli\"\nversion = \"1.0.0\"\n",
		"cli.toml":               cliTOML,
		"cli/main.py":            mainPy,
		plugins.ConfigParamsFile: paramsJSON,
	})
	withoutParams, hashWithoutParams := makePluginDir(t, map[string]string{
		"plugin.toml": "name = \"bare-cli\"\nversion = \"1.0.0\"\n",
		"cli.toml":    cliTOML,
		"cli/main.py": mainPy,
	})

	cases := []struct {
		name string
		plug *plugins.Plugin
		hash string
		cfg  map[string]any
		want map[string]any
	}{
		{
			name: "defaults from config-parameters.json",
			plug: withParams,
			hash: hashWithParams,
			cfg:  nil,
			want: map[string]any{"timeout": float64(30), "mode": "fast", "strict": false},
		},
		{
			name: "configured overrides merged with defaults",
			plug: withParams,
			hash: hashWithParams,
			cfg:  map[string]any{"timeout": int64(90), "strict": true},
			want: map[string]any{"timeout": float64(90), "mode": "fast", "strict": true},
		},
		{
			name: "plugin without config-parameters.json gets empty JSON object",
			plug: withoutParams,
			hash: hashWithoutParams,
			cfg:  nil,
			want: map[string]any{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := runner.Run(context.Background(), PluginCLIRequest{
				Plugin:  tc.plug,
				Hash:    tc.hash,
				Command: "dump",
				Config:  tc.cfg,
			})
			require.NoError(t, err)
			assert.Equal(t, 0, res.ExitCode, "stderr: %s", res.Stderr)
			var got map[string]any
			require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(res.Stdout)), &got))
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestScriptHooksPluginConfigEnv(t *testing.T) {
	wsDir := t.TempDir()
	outFile := filepath.Join(wsDir, "hook-env.txt")
	h, err := NewScriptHooks(config.HooksConfig{
		PromptSubmit: []config.HookConfig{
			{
				Command: `printf '%s' "$BLITZ_PLUGIN_CONFIG" > ` + outFile,
				Env: map[string]string{
					plugins.ConfigEnvVar: `{"mode":"deep","timeout":45}`,
				},
			},
		},
	}, &ExecEnv{}, wsDir, nil)
	require.NoError(t, err)
	defer h.Close()

	out := h.PromptSubmitContext(context.Background(), "s1", "hello")
	assert.False(t, out.Blocked)
	data, err := os.ReadFile(outFile)
	require.NoError(t, err)
	assert.Equal(t, `{"mode":"deep","timeout":45}`, string(data))
}
