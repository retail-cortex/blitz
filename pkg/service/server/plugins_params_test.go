// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/plugins"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testPluginParamsJSON = `[
  {"display_name": "Timeout", "description": "Timeout in seconds", "key": "timeout", "type": "number", "default_value": 30},
  {"display_name": "Strict", "description": "Strict mode", "key": "strict", "type": "boolean", "default_value": false},
  {"display_name": "Endpoint", "description": "API endpoint", "key": "endpoint", "type": "string", "default_value": "https://api.example"},
  {"display_name": "Tags", "description": "Filter tags", "key": "tags", "type": "string_array", "default_value": ["go"]},
  {"display_name": "Mode", "description": "Execution mode", "key": "mode", "type": "select", "default_value": "fast", "list_values": ["fast", "deep"]},
  {"display_name": "Note", "description": "Optional note", "key": "note", "type": "string"}
]`

const testConfigDumpCLI = `protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"

[[commands]]
name = "dump"
summary = "Print BLITZ_PLUGIN_CONFIG"
`

const testConfigDumpPy = `import os
print(os.environ.get("BLITZ_PLUGIN_CONFIG", ""))
`

func paramByKey(t *testing.T, params []*pb.PluginConfigParam, key string) *pb.PluginConfigParam {
	t.Helper()
	for _, p := range params {
		if p.Key == key {
			return p
		}
	}
	t.Fatalf("parameter %q not found", key)
	return nil
}

// TestPluginConfigRPCs verifies GetPluginConfig, SetPluginConfig,
// ListInstalledPlugins.config_params, Global->Workspace layering, reset_keys,
// workspace_enabled overrides, dotted plugin names, and live workspace reload.
// Implements: SRV-09, PLG-55
func TestPluginConfigRPCs(t *testing.T) {
	cfgDir := t.TempDir()
	cfgClient, wsClient, _ := servePlugins(t, cfgDir, nil)
	ctx := context.Background()

	srcDir := writePluginFixture(t, filepath.Join(t.TempDir(), "acme.kit"), map[string]string{
		"plugin.toml":            "name = \"acme.kit\"\nversion = \"1.0.0\"\ndescription = \"Configurable plugin\"\n",
		plugins.ConfigParamsFile: testPluginParamsJSON,
		"cli.toml":               testConfigDumpCLI,
		"cli/main.py":            testConfigDumpPy,
	})
	instResp, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{
		Source:  srcDir,
		Confirm: true,
	}))
	require.NoError(t, err)
	require.NotNil(t, instResp.Msg.Plugin)
	require.Len(t, instResp.Msg.Plugin.ConfigParams, 6)
	assert.Equal(t, "30", paramByKey(t, instResp.Msg.Plugin.ConfigParams, "timeout").ValueJson)
	assert.False(t, paramByKey(t, instResp.Msg.Plugin.ConfigParams, "timeout").IsOverridden)
	assert.Empty(t, paramByKey(t, instResp.Msg.Plugin.ConfigParams, "note").DefaultValueJson)

	// 1. Global GetPluginConfig returns defaults.
	g0, err := cfgClient.GetPluginConfig(ctx, connect.NewRequest(&pb.GetPluginConfigRequest{Name: "acme.kit"}))
	require.NoError(t, err)
	assert.Equal(t, "acme.kit", g0.Msg.Name)
	assert.True(t, g0.Msg.GlobalEnabled)
	assert.Equal(t, config.PluginWorkspaceInherit, g0.Msg.WorkspaceEnabled)
	require.Len(t, g0.Msg.Params, 6)
	assert.Equal(t, "30", paramByKey(t, g0.Msg.Params, "timeout").DefaultValueJson)
	assert.Equal(t, "30", paramByKey(t, g0.Msg.Params, "timeout").InheritedValueJson)
	assert.Equal(t, "30", paramByKey(t, g0.Msg.Params, "timeout").ValueJson)
	assert.False(t, paramByKey(t, g0.Msg.Params, "timeout").IsOverridden)

	// 2. Global SetPluginConfig updates multiple parameter types.
	g1, err := cfgClient.SetPluginConfig(ctx, connect.NewRequest(&pb.SetPluginConfigRequest{
		Name: "acme.kit",
		ValuesJson: map[string]string{
			"timeout":  "60",
			"strict":   "true",
			"endpoint": `"https://global.example"`,
			"tags":     `["go","ts"]`,
			"mode":     `"deep"`,
		},
	}))
	require.NoError(t, err)
	assert.True(t, paramByKey(t, g1.Msg.Params, "timeout").IsOverridden)
	assert.Equal(t, "60", paramByKey(t, g1.Msg.Params, "timeout").ValueJson)
	assert.Equal(t, "30", paramByKey(t, g1.Msg.Params, "timeout").InheritedValueJson)
	assert.Equal(t, "true", paramByKey(t, g1.Msg.Params, "strict").ValueJson)
	assert.Equal(t, `["go","ts"]`, paramByKey(t, g1.Msg.Params, "tags").ValueJson)
	assert.Equal(t, `"deep"`, paramByKey(t, g1.Msg.Params, "mode").ValueJson)

	// ListInstalledPlugins reflects global overrides in config_params.
	listed, err := cfgClient.ListInstalledPlugins(ctx, connect.NewRequest(&pb.ListInstalledPluginsRequest{}))
	require.NoError(t, err)
	require.Len(t, listed.Msg.Plugins, 1)
	assert.Equal(t, "60", paramByKey(t, listed.Msg.Plugins[0].ConfigParams, "timeout").ValueJson)
	assert.True(t, paramByKey(t, listed.Msg.Plugins[0].ConfigParams, "timeout").IsOverridden)

	// 3. Workspace GetPluginConfig inherits global overrides.
	wsDir := t.TempDir()
	w0, err := cfgClient.GetPluginConfig(ctx, connect.NewRequest(&pb.GetPluginConfigRequest{
		Name:      "acme.kit",
		Workspace: wsDir,
	}))
	require.NoError(t, err)
	assert.Equal(t, config.PluginWorkspaceInherit, w0.Msg.WorkspaceEnabled)
	assert.Equal(t, "60", paramByKey(t, w0.Msg.Params, "timeout").InheritedValueJson)
	assert.Equal(t, "60", paramByKey(t, w0.Msg.Params, "timeout").ValueJson)
	assert.False(t, paramByKey(t, w0.Msg.Params, "timeout").IsOverridden)

	// 4. Workspace SetPluginConfig overrides timeout and sets workspace_enabled=disable.
	w1, err := cfgClient.SetPluginConfig(ctx, connect.NewRequest(&pb.SetPluginConfigRequest{
		Name:             "acme.kit",
		Workspace:        wsDir,
		ValuesJson:       map[string]string{"timeout": "120"},
		WorkspaceEnabled: config.PluginWorkspaceDisable,
	}))
	require.NoError(t, err)
	assert.Equal(t, config.PluginWorkspaceDisable, w1.Msg.WorkspaceEnabled)
	assert.True(t, paramByKey(t, w1.Msg.Params, "timeout").IsOverridden)
	assert.Equal(t, "120", paramByKey(t, w1.Msg.Params, "timeout").ValueJson)
	assert.Equal(t, "60", paramByKey(t, w1.Msg.Params, "timeout").InheritedValueJson)
	assert.False(t, paramByKey(t, w1.Msg.Params, "mode").IsOverridden)
	assert.Equal(t, `"deep"`, paramByKey(t, w1.Msg.Params, "mode").ValueJson)

	// Global config remained untouched.
	gCheck, err := cfgClient.GetPluginConfig(ctx, connect.NewRequest(&pb.GetPluginConfigRequest{Name: "acme.kit"}))
	require.NoError(t, err)
	assert.Equal(t, "60", paramByKey(t, gCheck.Msg.Params, "timeout").ValueJson)

	// 5. Reset workspace override and re-enable workspace.
	w2, err := cfgClient.SetPluginConfig(ctx, connect.NewRequest(&pb.SetPluginConfigRequest{
		Name:             "acme.kit",
		Workspace:        wsDir,
		ResetKeys:        []string{"timeout"},
		WorkspaceEnabled: config.PluginWorkspaceEnable,
	}))
	require.NoError(t, err)
	assert.Equal(t, config.PluginWorkspaceEnable, w2.Msg.WorkspaceEnabled)
	assert.False(t, paramByKey(t, w2.Msg.Params, "timeout").IsOverridden)
	assert.Equal(t, "60", paramByKey(t, w2.Msg.Params, "timeout").ValueJson)

	// 6. Reset global override reverts to schema default.
	g2, err := cfgClient.SetPluginConfig(ctx, connect.NewRequest(&pb.SetPluginConfigRequest{
		Name:      "acme.kit",
		ResetKeys: []string{"timeout"},
	}))
	require.NoError(t, err)
	assert.False(t, paramByKey(t, g2.Msg.Params, "timeout").IsOverridden)
	assert.Equal(t, "30", paramByKey(t, g2.Msg.Params, "timeout").ValueJson)

	// 7. Live delivery: open workspace, trust plugin, update workspace config, run CLI command.
	if _, pyErr := tools.SystemPython(); pyErr == nil {
		_, err = cfgClient.TrustPlugin(ctx, connect.NewRequest(&pb.TrustPluginRequest{
			Name: "acme.kit",
			Hash: instResp.Msg.Plugin.Hash,
		}))
		require.NoError(t, err)

		// Open the workspace first, then update workspace plugin config to verify live reload.
		wsListed, err := wsClient.ListWorkspacePlugins(ctx, connect.NewRequest(&pb.ListWorkspacePluginsRequest{Workspace: wsDir}))
		require.NoError(t, err)
		require.Len(t, wsListed.Msg.Plugins, 1)

		_, err = cfgClient.SetPluginConfig(ctx, connect.NewRequest(&pb.SetPluginConfigRequest{
			Name:       "acme.kit",
			Workspace:  wsDir,
			ValuesJson: map[string]string{"timeout": "77"},
		}))
		require.NoError(t, err)

		runRes, err := wsClient.RunPluginCommand(ctx, connect.NewRequest(&pb.RunPluginCommandRequest{
			Workspace: wsDir,
			Plugin:    "acme.kit",
			Command:   "dump",
		}))
		require.NoError(t, err)
		assert.Equal(t, int32(0), runRes.Msg.ExitCode, "stderr: %s", runRes.Msg.Stderr)
		var envCfg map[string]any
		require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(runRes.Msg.Stdout)), &envCfg))
		assert.Equal(t, float64(77), envCfg["timeout"])
		assert.Equal(t, "deep", envCfg["mode"])
	}
}

// TestPluginConfigRPCValidationErrors verifies all invalid arguments and error
// codes on GetPluginConfig and SetPluginConfig.
// Implements: SRV-09, PLG-55
func TestPluginConfigRPCValidationErrors(t *testing.T) {
	cfgDir := t.TempDir()
	cfgClient, _, _ := servePlugins(t, cfgDir, nil)
	ctx := context.Background()

	srcDir := writePluginFixture(t, filepath.Join(t.TempDir(), "val-kit"), map[string]string{
		"plugin.toml":            "name = \"val-kit\"\nversion = \"1.0.0\"\n",
		plugins.ConfigParamsFile: testPluginParamsJSON,
	})
	_, err := cfgClient.InstallPlugin(ctx, connect.NewRequest(&pb.InstallPluginRequest{Source: srcDir, Confirm: true}))
	require.NoError(t, err)

	wsDir := t.TempDir()
	cases := []struct {
		name string
		err  error
		code connect.Code
	}{
		{"GetPluginConfig empty name", unary(cfgClient.GetPluginConfig, &pb.GetPluginConfigRequest{}), connect.CodeInvalidArgument},
		{"GetPluginConfig missing plugin", unary(cfgClient.GetPluginConfig, &pb.GetPluginConfigRequest{Name: "missing"}), connect.CodeNotFound},
		{"GetPluginConfig relative workspace", unary(cfgClient.GetPluginConfig, &pb.GetPluginConfigRequest{Name: "val-kit", Workspace: "rel/path"}), connect.CodeInvalidArgument},
		{"SetPluginConfig empty name", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{}), connect.CodeInvalidArgument},
		{"SetPluginConfig missing plugin", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "missing"}), connect.CodeNotFound},
		{"SetPluginConfig relative workspace", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", Workspace: "rel/path"}), connect.CodeInvalidArgument},
		{"SetPluginConfig workspace_enabled without workspace", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", WorkspaceEnabled: "disable"}), connect.CodeInvalidArgument},
		{"SetPluginConfig invalid workspace_enabled", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", Workspace: wsDir, WorkspaceEnabled: "bogus"}), connect.CodeInvalidArgument},
		{"SetPluginConfig unknown param key", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", ValuesJson: map[string]string{"nope": "1"}}), connect.CodeInvalidArgument},
		{"SetPluginConfig unknown reset key", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", ResetKeys: []string{"nope"}}), connect.CodeInvalidArgument},
		{"SetPluginConfig invalid JSON", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", ValuesJson: map[string]string{"timeout": "{bad"}}), connect.CodeInvalidArgument},
		{"SetPluginConfig wrong number type", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", ValuesJson: map[string]string{"timeout": `"str"`}}), connect.CodeInvalidArgument},
		{"SetPluginConfig invalid select choice", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", ValuesJson: map[string]string{"mode": `"invalid"`}}), connect.CodeInvalidArgument},
		{"SetPluginConfig bad string_array element", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "val-kit", ValuesJson: map[string]string{"tags": `[1,2]`}}), connect.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.err)
			assert.Equal(t, tc.code, connect.CodeOf(tc.err))
		})
	}
}

// TestPluginConfigOrgDisabled verifies that GetPluginConfig and SetPluginConfig
// fail with PermissionDenied / PLUGIN_ORG_DISABLED when organization policy
// disables personal plugins (Implements: PLG-48, EN-35, PLG-55).
func TestPluginConfigOrgDisabled(t *testing.T) {
	cfgDir := t.TempDir()
	_, err := config.SetEnterpriseURL(cfgDir, "https://blitz.acme.com")
	require.NoError(t, err)
	entDir := config.EnterpriseDir(cfgDir, "https://blitz.acme.com")
	require.NoError(t, os.MkdirAll(entDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(entDir, "policy.json"), []byte(`{"policy":{"plugins":{"own":false}}}`), 0o600))

	cfgClient, _, _ := servePlugins(t, cfgDir, nil)
	cases := []struct {
		name string
		err  error
	}{
		{"GetPluginConfig", unary(cfgClient.GetPluginConfig, &pb.GetPluginConfigRequest{Name: "acme.kit"})},
		{"SetPluginConfig", unary(cfgClient.SetPluginConfig, &pb.SetPluginConfigRequest{Name: "acme.kit", ValuesJson: map[string]string{"timeout": "10"}})},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, tc.err)
			assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(tc.err))
			assert.Equal(t, "PLUGIN_ORG_DISABLED", reasonOf(tc.err))
		})
	}
}
