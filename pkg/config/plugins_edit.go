// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Workspace-level plugin enable override states for SetPluginWorkspaceEnabled
// and PluginWorkspaceState.
const (
	PluginWorkspaceInherit = "inherit"
	PluginWorkspaceEnable  = "enable"
	PluginWorkspaceDisable = "disable"
)

const maxSafeIntFloat = 9007199254740992 // 2^53

func isReservedPluginKey(name string) bool {
	return name == "enable" || name == "disable" || name == "dirs"
}

// isPluginSettingsKey reports whether k belongs to a [plugins.<plugin-name>]
// dynamic settings table (not a reserved [plugins] field or a scalar typo).
func isPluginSettingsKey(md toml.MetaData, k toml.Key) bool {
	if len(k) < 2 || k[0] != "plugins" || isReservedPluginKey(k[1]) {
		return false
	}
	return md.Type("plugins", k[1]) == "Hash"
}

// isProjectPluginSettingsKey reports whether k is a project-allowed
// [plugins.<plugin-name>] table key (excluding neverFromProject entries).
func isProjectPluginSettingsKey(md toml.MetaData, k toml.Key) bool {
	if !isPluginSettingsKey(md, k) {
		return false
	}
	return undecodedReason("plugins."+k[1]) != ReasonNever
}

func extractPluginSettings(text string, md toml.MetaData) map[string]map[string]any {
	return extractPluginSettingsFiltered(text, md, false)
}

func extractProjectPluginSettings(text string, md toml.MetaData) map[string]map[string]any {
	return extractPluginSettingsFiltered(text, md, true)
}

func extractPluginSettingsFiltered(text string, md toml.MetaData, projectOnly bool) map[string]map[string]any {
	if !md.IsDefined("plugins") {
		return nil
	}
	var raw struct {
		Plugins map[string]any `toml:"plugins"`
	}
	if _, err := toml.Decode(text, &raw); err != nil || len(raw.Plugins) == 0 {
		return nil
	}
	var out map[string]map[string]any
	for name, val := range raw.Plugins {
		if isReservedPluginKey(name) {
			continue
		}
		if projectOnly && undecodedReason("plugins."+name) == ReasonNever {
			continue
		}
		tbl, ok := val.(map[string]any)
		if !ok {
			continue
		}
		if out == nil {
			out = make(map[string]map[string]any)
		}
		cloned := make(map[string]any, len(tbl))
		for k, v := range tbl {
			cloned[k] = clonePluginValue(v)
		}
		out[name] = cloned
	}
	return out
}

func mergePluginSettings(base, over map[string]map[string]any) map[string]map[string]any {
	if len(base) == 0 && len(over) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(base)+len(over))
	for name, tbl := range base {
		m := make(map[string]any, len(tbl))
		for k, v := range tbl {
			m[k] = clonePluginValue(v)
		}
		out[name] = m
	}
	for name, tbl := range over {
		m := out[name]
		if m == nil {
			m = make(map[string]any, len(tbl))
			out[name] = m
		}
		for k, v := range tbl {
			m[k] = clonePluginValue(v)
		}
	}
	return out
}

func clonePluginValue(v any) any {
	switch x := v.(type) {
	case []string:
		return slices.Clone(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = clonePluginValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = clonePluginValue(item)
		}
		return out
	default:
		return v
	}
}

// ScopeConfigPath returns the .env.toml path for the given scope (workspace == ""
// for global, or a workspace directory for that workspace's overlay), or "" if
// no settings directory can be resolved.
func ScopeConfigPath(prefixDir, workspace string) string {
	dir := scopeDir(prefixDir, workspace)
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, ".env.toml")
}

// ReadScopePluginSettings reads only the specified scope's .env.toml (without
// overlaying global onto workspace) and returns a copy of pluginName's table,
// or nil if not set in that scope.
func ReadScopePluginSettings(prefixDir, workspace, pluginName string) (map[string]any, error) {
	path := ScopeConfigPath(prefixDir, workspace)
	if path == "" {
		return nil, errors.New("no settings directory")
	}
	raw, err := readTOML(path)
	if err != nil {
		return nil, err
	}
	tbl, _ := lookup(raw, "plugins", pluginName).(map[string]any)
	if len(tbl) == 0 {
		return nil, nil
	}
	out := make(map[string]any, len(tbl))
	for k, v := range tbl {
		out[k] = clonePluginValue(v)
	}
	return out, nil
}

// ReadScopePluginWorkspaceState reads only the specified scope's .env.toml
// [plugins] enable/disable arrays and returns "enable", "disable", or "inherit".
func ReadScopePluginWorkspaceState(prefixDir, workspace, pluginName string) (string, error) {
	path := ScopeConfigPath(prefixDir, workspace)
	if path == "" {
		return PluginWorkspaceInherit, errors.New("no settings directory")
	}
	raw, err := readTOML(path)
	if err != nil {
		return PluginWorkspaceInherit, err
	}
	disable := strs(lookup(raw, "plugins", "disable"))
	if slices.Contains(disable, pluginName) {
		return PluginWorkspaceDisable, nil
	}
	enable := strs(lookup(raw, "plugins", "enable"))
	if slices.Contains(enable, pluginName) {
		return PluginWorkspaceEnable, nil
	}
	return PluginWorkspaceInherit, nil
}

// PluginWorkspaceState reports how cfg's [plugins] enable/disable lists treat
// pluginName: "disable" (which wins over enable), "enable", or "inherit".
func PluginWorkspaceState(cfg *Config, pluginName string) string {
	if cfg == nil || pluginName == "" {
		return PluginWorkspaceInherit
	}
	if slices.Contains(cfg.Plugins.Disable, pluginName) {
		return PluginWorkspaceDisable
	}
	if slices.Contains(cfg.Plugins.Enable, pluginName) {
		return PluginWorkspaceEnable
	}
	return PluginWorkspaceInherit
}

func validatePluginEditTarget(pluginName, key string) error {
	if strings.TrimSpace(pluginName) == "" {
		return errors.New("plugin name is required")
	}
	if isReservedPluginKey(pluginName) {
		return fmt.Errorf("plugin name %q is reserved", pluginName)
	}
	if strings.TrimSpace(key) == "" {
		return errors.New("parameter key is required")
	}
	return nil
}

func pluginSettingsTable(pluginName string) string {
	return "plugins." + tomlKey(pluginName)
}

// SetPluginParam writes key = val under [plugins.<pluginName>] in path, quoting
// pluginName when it contains characters outside bare TOML keys (e.g.
// [plugins."my.plugin"]). Comments and unrelated settings are preserved.
func SetPluginParam(path, pluginName, key string, val any) error {
	if err := validatePluginEditTarget(pluginName, key); err != nil {
		return err
	}
	literal, err := formatPluginTOMLValue(val)
	if err != nil {
		return fmt.Errorf("plugins.%s.%s: %w", pluginName, key, err)
	}
	table := pluginSettingsTable(pluginName)
	tKey := tomlKey(key)
	return editTOMLFile(path,
		func(doc string) string {
			return setTOMLKey(doc, table, tKey, literal)
		},
		func(check map[string]any) error {
			got := lookup(check, "plugins", pluginName, key)
			if !pluginValuesEqual(got, val) {
				return fmt.Errorf("could not set [%s] %s", table, key)
			}
			return nil
		})
}

// UnsetPluginParam removes key from [plugins.<pluginName>] in path, dropping
// the table header when no keys remain. Returns nil if path does not exist.
func UnsetPluginParam(path, pluginName, key string) error {
	if err := validatePluginEditTarget(pluginName, key); err != nil {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	table := pluginSettingsTable(pluginName)
	tKey := tomlKey(key)
	return editTOMLFile(path,
		func(doc string) string {
			doc = removeTOMLKey(doc, table, tKey)
			return removeEmptyTable(doc, table)
		},
		func(check map[string]any) error {
			if lookup(check, "plugins", pluginName, key) != nil {
				return fmt.Errorf("could not remove [%s] %s", table, key)
			}
			return nil
		})
}

// SetPluginWorkspaceEnabled updates [plugins] enable/disable arrays in path so
// pluginName has state ("inherit", "enable", or "disable").
func SetPluginWorkspaceEnabled(path, pluginName, state string) error {
	if strings.TrimSpace(pluginName) == "" {
		return errors.New("plugin name is required")
	}
	if isReservedPluginKey(pluginName) {
		return fmt.Errorf("plugin name %q is reserved", pluginName)
	}
	switch state {
	case PluginWorkspaceInherit, PluginWorkspaceEnable, PluginWorkspaceDisable:
	default:
		return fmt.Errorf("invalid workspace_enabled state %q (expected %q, %q, or %q)",
			state, PluginWorkspaceInherit, PluginWorkspaceEnable, PluginWorkspaceDisable)
	}
	if state == PluginWorkspaceInherit {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	var wantEnable, wantDisable []string
	return editTOMLFile(path,
		func(doc string) string {
			enable, disable := decodeDocPluginLists(doc)
			enable = removeString(enable, pluginName)
			disable = removeString(disable, pluginName)
			switch state {
			case PluginWorkspaceEnable:
				enable = append(enable, pluginName)
			case PluginWorkspaceDisable:
				disable = append(disable, pluginName)
			}
			wantEnable, wantDisable = enable, disable
			return applyPluginListsTOML(doc, enable, disable)
		},
		func(check map[string]any) error {
			pl, _ := check["plugins"].(map[string]any)
			gotEnable := strs(pl["enable"])
			gotDisable := strs(pl["disable"])
			if !slices.Equal(gotEnable, wantEnable) || !slices.Equal(gotDisable, wantDisable) {
				return errors.New("could not update [plugins] enable/disable")
			}
			return nil
		})
}

func decodeDocPluginLists(doc string) (enable, disable []string) {
	var f struct {
		Plugins struct {
			Enable  []string `toml:"enable"`
			Disable []string `toml:"disable"`
		} `toml:"plugins"`
	}
	_, _ = toml.Decode(doc, &f)
	return f.Plugins.Enable, f.Plugins.Disable
}

func removeString(list []string, target string) []string {
	var out []string
	for _, s := range list {
		if s != target {
			out = append(out, s)
		}
	}
	return out
}

func applyPluginListsTOML(doc string, enable, disable []string) string {
	if len(enable) == 0 {
		doc = removeTOMLKey(doc, "plugins", "enable")
	} else {
		doc = setTOMLKey(doc, "plugins", "enable", tomlList(enable))
	}
	if len(disable) == 0 {
		doc = removeTOMLKey(doc, "plugins", "disable")
	} else {
		doc = setTOMLKey(doc, "plugins", "disable", tomlList(disable))
	}
	return removeEmptyTable(doc, "plugins")
}

func formatPluginTOMLValue(val any) (string, error) {
	switch v := val.(type) {
	case bool:
		return strconv.FormatBool(v), nil
	case string:
		return strconv.Quote(v), nil
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return strconv.FormatInt(i, 10), nil
		}
		f, err := v.Float64()
		if err != nil {
			return "", fmt.Errorf("invalid number %q: %w", v.String(), err)
		}
		return formatPluginFloat(f)
	case []string:
		return tomlList(v), nil
	case []any:
		ss := make([]string, len(v))
		for i, item := range v {
			s, ok := item.(string)
			if !ok {
				return "", fmt.Errorf("array element %d must be string, got %T", i, item)
			}
			ss[i] = s
		}
		return tomlList(ss), nil
	default:
		if f, ok := toFloat64(val); ok {
			return formatPluginFloat(f)
		}
		return "", fmt.Errorf("unsupported value type %T", val)
	}
}

func formatPluginFloat(f float64) (string, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "", errors.New("number must be finite")
	}
	if f == math.Trunc(f) && f >= -maxSafeIntFloat && f <= maxSafeIntFloat {
		return strconv.FormatInt(int64(f), 10), nil
	}
	return strconv.FormatFloat(f, 'f', -1, 64), nil
}

func pluginValuesEqual(got, want any) bool {
	if got == nil {
		return false
	}
	if gf, gok := toFloat64(got); gok {
		wf, wok := toFloat64(want)
		return wok && gf == wf
	}
	if ws, wok := toStringSlice(want); wok {
		gs, gok := toStringSlice(got)
		return gok && slices.Equal(gs, ws)
	}
	return got == want
}

func toFloat64(v any) (float64, bool) {
	if v == nil {
		return 0, false
	}
	if n, ok := v.(json.Number); ok {
		f, err := n.Float64()
		return f, err == nil
	}
	rv := reflect.ValueOf(v)
	switch {
	case rv.CanInt():
		return float64(rv.Int()), true
	case rv.CanUint():
		return float64(rv.Uint()), true
	case rv.CanFloat():
		return rv.Float(), true
	default:
		return 0, false
	}
}

func toStringSlice(v any) ([]string, bool) {
	switch arr := v.(type) {
	case []string:
		return arr, true
	case []any:
		out := make([]string, len(arr))
		for i, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}
