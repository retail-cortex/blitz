// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateConfigParams(t *testing.T) {
	validSchema := []ConfigParam{
		{DisplayName: "Timeout", Description: "Timeout seconds", Key: "timeout_sec", Type: string(ParamNumber), DefaultValue: float64(30)},
		{DisplayName: "Strict", Description: "Fail fast", Key: "strict-mode", Type: string(ParamBoolean), DefaultValue: true},
		{DisplayName: "Endpoint", Description: "API URL", Key: "endpoint", Type: string(ParamString), DefaultValue: "https://example.test"},
		{DisplayName: "Tags", Description: "Filter tags", Key: "tags", Type: string(ParamStringArray), DefaultValue: []any{"a", "b"}},
		{DisplayName: "Level", Description: "Log level", Key: "log_level", Type: string(ParamSelect), DefaultValue: "info", ListValues: []string{"debug", "info", "warn"}},
		{DisplayName: "Optional", Description: "No default", Key: "opt_key", Type: string(ParamString)},
	}

	cases := []struct {
		name    string
		params  []ConfigParam
		wantErr string
	}{
		{name: "valid schema", params: validSchema},
		{name: "empty schema", params: nil},
		{name: "empty key", params: []ConfigParam{{DisplayName: "X", Key: "", Type: "string"}}, wantErr: "invalid key"},
		{name: "uppercase key", params: []ConfigParam{{DisplayName: "X", Key: "BadKey", Type: "string"}}, wantErr: "invalid key"},
		{name: "leading digit key", params: []ConfigParam{{DisplayName: "X", Key: "1key", Type: "string"}}, wantErr: "invalid key"},
		{name: "too long key", params: []ConfigParam{{DisplayName: "X", Key: "a" + strings.Repeat("b", 64), Type: "string"}}, wantErr: "invalid key"},
		{name: "duplicate key", params: []ConfigParam{
			{DisplayName: "A", Key: "dup", Type: "string"},
			{DisplayName: "B", Key: "dup", Type: "boolean"},
		}, wantErr: "duplicate key"},
		{name: "missing display name", params: []ConfigParam{{DisplayName: "  ", Key: "k", Type: "string"}}, wantErr: "display_name is required"},
		{name: "unsupported type", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "object"}}, wantErr: "unsupported type"},
		{name: "select without list_values", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "select"}}, wantErr: "list_values"},
		{name: "select default not in list", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "select", ListValues: []string{"a", "b"}, DefaultValue: "c"}}, wantErr: "not one of"},
		{name: "number default wrong type", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "number", DefaultValue: "10"}}, wantErr: "expected number"},
		{name: "boolean default wrong type", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "boolean", DefaultValue: "true"}}, wantErr: "expected boolean"},
		{name: "string default wrong type", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "string", DefaultValue: 42}}, wantErr: "expected string"},
		{name: "string_array default bad element", params: []ConfigParam{{DisplayName: "K", Key: "k", Type: "string_array", DefaultValue: []any{"ok", 7}}}, wantErr: "must be string"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateConfigParams(tc.params)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestValidateParamValue(t *testing.T) {
	numParam := ConfigParam{Key: "n", Type: string(ParamNumber)}
	boolParam := ConfigParam{Key: "b", Type: string(ParamBoolean)}
	strParam := ConfigParam{Key: "s", Type: string(ParamString)}
	arrParam := ConfigParam{Key: "a", Type: string(ParamStringArray)}
	selParam := ConfigParam{Key: "sel", Type: string(ParamSelect), ListValues: []string{"fast", "safe"}}

	cases := []struct {
		name    string
		param   ConfigParam
		in      any
		want    any
		wantErr string
	}{
		{name: "float64", param: numParam, in: float64(3.5), want: float64(3.5)},
		{name: "float32", param: numParam, in: float32(2.5), want: float64(2.5)},
		{name: "int", param: numParam, in: int(7), want: float64(7)},
		{name: "int8", param: numParam, in: int8(8), want: float64(8)},
		{name: "int16", param: numParam, in: int16(16), want: float64(16)},
		{name: "int32", param: numParam, in: int32(32), want: float64(32)},
		{name: "int64", param: numParam, in: int64(64), want: float64(64)},
		{name: "uint", param: numParam, in: uint(1), want: float64(1)},
		{name: "uint8", param: numParam, in: uint8(2), want: float64(2)},
		{name: "uint16", param: numParam, in: uint16(3), want: float64(3)},
		{name: "uint32", param: numParam, in: uint32(4), want: float64(4)},
		{name: "uint64", param: numParam, in: uint64(5), want: float64(5)},
		{name: "json.Number", param: numParam, in: json.Number("12.5"), want: float64(12.5)},
		{name: "bad json.Number", param: numParam, in: json.Number("abc"), wantErr: "invalid number"},
		{name: "NaN", param: numParam, in: math.NaN(), wantErr: "finite"},
		{name: "Inf", param: numParam, in: math.Inf(1), wantErr: "finite"},
		{name: "nil value", param: numParam, in: nil, wantErr: "value is required"},
		{name: "bool true", param: boolParam, in: true, want: true},
		{name: "bool wrong type", param: boolParam, in: 1, wantErr: "expected boolean"},
		{name: "string", param: strParam, in: "hello", want: "hello"},
		{name: "string wrong type", param: strParam, in: false, wantErr: "expected string"},
		{name: "string_array []string", param: arrParam, in: []string{"x", "y"}, want: []string{"x", "y"}},
		{name: "string_array []any", param: arrParam, in: []any{"x", "y"}, want: []string{"x", "y"}},
		{name: "string_array empty", param: arrParam, in: []any{}, want: []string{}},
		{name: "string_array wrong type", param: arrParam, in: "x", wantErr: "expected string_array"},
		{name: "string_array bad elem", param: arrParam, in: []any{"x", true}, wantErr: "must be string"},
		{name: "select valid", param: selParam, in: "fast", want: "fast"},
		{name: "select invalid", param: selParam, in: "slow", wantErr: "not one of"},
		{name: "select wrong type", param: selParam, in: 42, wantErr: "expected string for select"},
		{name: "unknown type", param: ConfigParam{Key: "u", Type: "weird"}, in: "x", wantErr: "unsupported type"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateParamValue(tc.param, tc.in)
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, tc.want, got)
				return
			}
			require.Error(t, err)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestResolvePluginSettings(t *testing.T) {
	schema := []ConfigParam{
		{DisplayName: "Limit", Key: "limit", Type: "number", DefaultValue: float64(10)},
		{DisplayName: "Verbose", Key: "verbose", Type: "boolean", DefaultValue: false},
		{DisplayName: "Mode", Key: "mode", Type: "select", ListValues: []string{"fast", "thorough"}, DefaultValue: "fast"},
		{DisplayName: "Exclude", Key: "exclude", Type: "string_array", DefaultValue: []string{"vendor"}},
		{DisplayName: "Extra", Key: "extra", Type: "string"},
	}

	t.Run("defaults only", func(t *testing.T) {
		got := ResolvePluginSettings(schema, nil)
		assert.Equal(t, map[string]any{
			"limit":   float64(10),
			"verbose": false,
			"mode":    "fast",
			"exclude": []string{"vendor"},
		}, got)
	})

	t.Run("configured overrides and fallback on invalid", func(t *testing.T) {
		got := ResolvePluginSettings(schema, map[string]any{
			"limit":   int64(25),
			"verbose": "not-a-bool", // invalid -> falls back to default false
			"mode":    "thorough",
			"exclude": []any{"dist", "tmp"},
			"extra":   "custom",
			"unknown": "ignored",
		})
		assert.Equal(t, map[string]any{
			"limit":   float64(25),
			"verbose": false,
			"mode":    "thorough",
			"exclude": []string{"dist", "tmp"},
			"extra":   "custom",
		}, got)
	})

	t.Run("no schema copies configured defensively", func(t *testing.T) {
		in := map[string]any{
			"tags": []string{"a"},
			"meta": map[string]any{"k": []any{"v"}},
		}
		got := ResolvePluginSettings(nil, in)
		assert.Equal(t, in, got)
		got["tags"].([]string)[0] = "mutated"
		assert.Equal(t, "a", in["tags"].([]string)[0])
	})

	t.Run("marshal empty and non-empty", func(t *testing.T) {
		assert.Equal(t, "{}", MarshalPluginSettings(nil))
		assert.Equal(t, "{}", MarshalPluginSettings(map[string]any{}))
		raw := MarshalPluginSettings(map[string]any{"limit": float64(5), "flag": true})
		var decoded map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &decoded))
		assert.Equal(t, map[string]any{"limit": float64(5), "flag": true}, decoded)
	})
}

func TestReadConfigParamsReservedNamesAndHash(t *testing.T) {
	t.Run("reserved names rejected", func(t *testing.T) {
		for _, reserved := range []string{"enable", "disable"} {
			t.Run(reserved, func(t *testing.T) {
				dir := files(t, t.TempDir(), map[string]string{
					Manifest: "name = \"" + reserved + "\"\n",
				})
				_, err := Read(dir)
				require.Error(t, err)
				assert.ErrorContains(t, err, "reserved")
			})
		}
	})

	t.Run("valid config-parameters.json loaded and changes Hash", func(t *testing.T) {
		paramsV1 := `[
			{"display_name":"Timeout","description":"Seconds","key":"timeout","type":"number","default_value":30},
			{"display_name":"Mode","description":"Run mode","key":"mode","type":"select","default_value":"fast","list_values":["fast","deep"]}
		]`
		dir := files(t, t.TempDir(), map[string]string{
			Manifest:         "name = \"param-kit\"\nversion = \"1.0.0\"\n",
			ConfigParamsFile: paramsV1,
		})
		p, err := Read(dir)
		require.NoError(t, err)
		require.Len(t, p.ConfigParams, 2)
		assert.Equal(t, "timeout", p.ConfigParams[0].Key)
		assert.Equal(t, float64(30), p.ConfigParams[0].DefaultValue)
		assert.Equal(t, []string{"fast", "deep"}, p.ConfigParams[1].ListValues)

		h1, err := Hash(dir)
		require.NoError(t, err)

		paramsV2 := `[
			{"display_name":"Timeout","description":"Seconds","key":"timeout","type":"number","default_value":60},
			{"display_name":"Mode","description":"Run mode","key":"mode","type":"select","default_value":"fast","list_values":["fast","deep"]}
		]`
		require.NoError(t, os.WriteFile(filepath.Join(dir, ConfigParamsFile), []byte(paramsV2), 0o644))
		h2, err := Hash(dir)
		require.NoError(t, err)
		assert.NotEqual(t, h1, h2, "modifying config-parameters.json must change Hash(dir)")
	})

	t.Run("malformed and invalid config-parameters.json rejected", func(t *testing.T) {
		cases := []struct {
			name    string
			content string
			wantErr string
		}{
			{"malformed JSON", "{not-json", ConfigParamsFile},
			{"invalid schema", `[{"display_name":"Bad","key":"BAD","type":"string"}]`, "invalid key"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				dir := files(t, t.TempDir(), map[string]string{
					Manifest:         "name = \"bad-params\"\n",
					ConfigParamsFile: tc.content,
				})
				_, err := Read(dir)
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
			})
		}
	})
}

func TestApplyConfigDelivery(t *testing.T) {
	dir := files(t, filepath.Join(t.TempDir(), "cfg-kit"), map[string]string{
		Manifest: "name = \"cfg-kit\"\nversion = \"1.0.0\"\n",
		ConfigParamsFile: `[
			{"display_name":"Limit","description":"Max","key":"limit","type":"number","default_value":10},
			{"display_name":"Mode","description":"Mode","key":"mode","type":"select","default_value":"fast","list_values":["fast","deep"]}
		]`,
		HooksFile: "[[post_tool]]\nmatch = \"create_file\"\ncommand = \"${BLITZ_PLUGIN_ROOT}/hook.sh '${BLITZ_PLUGIN_CONFIG}'\"\n\n[[pre_tool]]\nmatch = \"create_file\"\nargs = [\"${BLITZ_PLUGIN_ROOT}/hook.sh\", \"--cfg\", \"${BLITZ_PLUGIN_CONFIG}\"]\n",
		MCPFile:   "[[servers]]\nname = \"cfgd\"\ncommand = \"${BLITZ_PLUGIN_ROOT}/cfgd\"\nargs = [\"--cfg\", \"${BLITZ_PLUGIN_CONFIG}\"]\n",
	})

	cfg := config.DefaultConfig()
	cfg.Plugins.Dirs = []string{dir}
	cfg.Plugins.Settings = map[string]map[string]any{
		"cfg-kit": {"limit": int64(42)},
	}
	loaded, problems := Apply(cfg, &Store{Dir: t.TempDir()})
	require.Empty(t, problems)
	require.Len(t, loaded, 1)

	expectedJSON := `{"limit":42,"mode":"fast"}`
	require.Len(t, cfg.Hooks.PostTool, 1)
	// Shell-evaluated Command expands ${BLITZ_PLUGIN_ROOT} only (never ${BLITZ_PLUGIN_CONFIG}) to prevent shell injection (SEC-01).
	assert.Equal(t, dir+"/hook.sh '${BLITZ_PLUGIN_CONFIG}'", cfg.Hooks.PostTool[0].Command)
	assert.Equal(t, expectedJSON, cfg.Hooks.PostTool[0].Env[ConfigEnvVar])

	// Non-shell Args and Env still expand both ${BLITZ_PLUGIN_ROOT} and ${BLITZ_PLUGIN_CONFIG}.
	require.Len(t, cfg.Hooks.PreTool, 1)
	assert.Equal(t, []string{dir + "/hook.sh", "--cfg", expectedJSON}, cfg.Hooks.PreTool[0].Args)
	assert.Equal(t, expectedJSON, cfg.Hooks.PreTool[0].Env[ConfigEnvVar])

	require.Len(t, cfg.MCP.Servers, 1)
	assert.Equal(t, []string{"--cfg", expectedJSON}, cfg.MCP.Servers[0].Args)
	assert.Equal(t, expectedJSON, cfg.MCP.Servers[0].Env[ConfigEnvVar])
}
