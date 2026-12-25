// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package plugins

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// ParamType identifies the value type of a dynamic plugin configuration
// parameter declared in config-parameters.json.
type ParamType string

// Supported dynamic plugin parameter types.
const (
	ParamNumber      ParamType = "number"
	ParamBoolean     ParamType = "boolean"
	ParamString      ParamType = "string"
	ParamStringArray ParamType = "string_array"
	ParamSelect      ParamType = "select"
)

// ConfigParam describes one dynamic configuration parameter declared in a
// plugin's config-parameters.json file.
type ConfigParam struct {
	DisplayName  string   `json:"display_name"`
	Description  string   `json:"description"`
	Key          string   `json:"key"`
	Type         string   `json:"type"`
	DefaultValue any      `json:"default_value,omitempty"`
	ListValues   []string `json:"list_values,omitempty"`
}

var paramKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)

func isValidParamType(t ParamType) bool {
	switch t {
	case ParamNumber, ParamBoolean, ParamString, ParamStringArray, ParamSelect:
		return true
	default:
		return false
	}
}

// ValidateConfigParams checks that a plugin's config-parameters.json schema is
// well-formed: unique valid keys, non-empty display names, supported types,
// non-empty list_values for select parameters, and defaults matching each type.
func ValidateConfigParams(params []ConfigParam) error {
	seen := make(map[string]struct{}, len(params))
	for i, p := range params {
		if !paramKeyRE.MatchString(p.Key) {
			return fmt.Errorf("parameter[%d]: invalid key %q (must match %s)", i, p.Key, paramKeyRE.String())
		}
		if _, dup := seen[p.Key]; dup {
			return fmt.Errorf("parameter %q: duplicate key", p.Key)
		}
		seen[p.Key] = struct{}{}
		if strings.TrimSpace(p.DisplayName) == "" {
			return fmt.Errorf("parameter %q: display_name is required", p.Key)
		}
		if !isValidParamType(ParamType(p.Type)) {
			return fmt.Errorf("parameter %q: unsupported type %q", p.Key, p.Type)
		}
		if ParamType(p.Type) == ParamSelect && len(p.ListValues) == 0 {
			return fmt.Errorf("parameter %q: select type requires non-empty list_values", p.Key)
		}
		if p.DefaultValue != nil {
			if _, err := ValidateParamValue(p, p.DefaultValue); err != nil {
				return fmt.Errorf("parameter %q: invalid default_value: %w", p.Key, err)
			}
		}
	}
	return nil
}

// ValidateParamValue validates val against param's declared type and constraints,
// returning a normalized Go value (float64 for numbers, bool, string, or []string).
func ValidateParamValue(param ConfigParam, val any) (any, error) {
	if val == nil {
		return nil, fmt.Errorf("parameter %q: value is required", param.Key)
	}
	switch ParamType(param.Type) {
	case ParamNumber:
		return validateNumberValue(param.Key, val)
	case ParamBoolean:
		b, ok := val.(bool)
		if !ok {
			return nil, fmt.Errorf("parameter %q: expected boolean, got %T", param.Key, val)
		}
		return b, nil
	case ParamString:
		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("parameter %q: expected string, got %T", param.Key, val)
		}
		return s, nil
	case ParamStringArray:
		return validateStringArrayValue(param.Key, val)
	case ParamSelect:
		s, ok := val.(string)
		if !ok {
			return nil, fmt.Errorf("parameter %q: expected string for select, got %T", param.Key, val)
		}
		if !slices.Contains(param.ListValues, s) {
			return nil, fmt.Errorf("parameter %q: value %q is not one of [%s]", param.Key, s, strings.Join(param.ListValues, ", "))
		}
		return s, nil
	default:
		return nil, fmt.Errorf("parameter %q: unsupported type %q", param.Key, param.Type)
	}
}

func validateNumberValue(key string, val any) (float64, error) {
	var f float64
	switch n := val.(type) {
	case float64:
		f = n
	case float32:
		f = float64(n)
	case int:
		f = float64(n)
	case int8:
		f = float64(n)
	case int16:
		f = float64(n)
	case int32:
		f = float64(n)
	case int64:
		f = float64(n)
	case uint:
		f = float64(n)
	case uint8:
		f = float64(n)
	case uint16:
		f = float64(n)
	case uint32:
		f = float64(n)
	case uint64:
		f = float64(n)
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, fmt.Errorf("parameter %q: invalid number %q: %w", key, n.String(), err)
		}
		f = parsed
	default:
		return 0, fmt.Errorf("parameter %q: expected number, got %T", key, val)
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("parameter %q: number must be finite", key)
	}
	return f, nil
}

func validateStringArrayValue(key string, val any) ([]string, error) {
	switch arr := val.(type) {
	case []string:
		out := make([]string, len(arr))
		copy(out, arr)
		return out, nil
	case []any:
		out := make([]string, len(arr))
		for i, item := range arr {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("parameter %q: element %d must be string, got %T", key, i, item)
			}
			out[i] = s
		}
		return out, nil
	default:
		return nil, fmt.Errorf("parameter %q: expected string_array, got %T", key, val)
	}
}

// ResolvePluginSettings merges schema defaults from params with configured
// overrides. Valid overrides win over defaults; invalid configured values fall
// back to defaults. When params is empty, a defensive copy of configured is
// returned. Always returns a non-nil map.
func ResolvePluginSettings(params []ConfigParam, configured map[string]any) map[string]any {
	out := make(map[string]any, len(params))
	if len(params) == 0 {
		for k, v := range configured {
			out[k] = cloneParamValue(v)
		}
		return out
	}
	for _, p := range params {
		if raw, ok := configured[p.Key]; ok {
			if norm, err := ValidateParamValue(p, raw); err == nil {
				out[p.Key] = norm
				continue
			}
		}
		if p.DefaultValue != nil {
			if norm, err := ValidateParamValue(p, p.DefaultValue); err == nil {
				out[p.Key] = norm
			}
		}
	}
	return out
}

// MarshalPluginSettings encodes resolved plugin settings as a JSON object string,
// returning "{}" when empty.
func MarshalPluginSettings(settings map[string]any) string {
	if len(settings) == 0 {
		return "{}"
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return "{}"
	}
	return string(data)
}

func cloneParamValue(v any) any {
	switch x := v.(type) {
	case []string:
		return slices.Clone(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = cloneParamValue(item)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			out[k] = cloneParamValue(item)
		}
		return out
	default:
		return v
	}
}

func readConfigParams(dir string) ([]ConfigParam, error) {
	path := filepath.Join(dir, ConfigParamsFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%s: %w", ConfigParamsFile, err)
	}
	var params []ConfigParam
	if err := json.Unmarshal(data, &params); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigParamsFile, err)
	}
	if err := ValidateConfigParams(params); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigParamsFile, err)
	}
	return params, nil
}
