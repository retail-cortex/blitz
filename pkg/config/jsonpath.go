// Copyright 2026 Retail Cortex
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// JSONPath is a parsed, lightweight JSON path expression used to locate model
// entries and their fields in a custom API model discovery response
// (spec_015_models MDL-116; .agents/specs/004 ENG-07).
//
// Supported syntax:
//   - "$" or "." for the root value itself
//   - optional leading "$." or "." (e.g. "$.data.models" or "data.models")
//   - dot-separated object keys (e.g. "result.items", "model.id")
//   - bracket array indices (e.g. "data[0].models")
//   - bracket wildcards ("[*]" or "[]") to flatten arrays or object values
//   - bracket-quoted keys for special characters (e.g. "['display.name']")
type JSONPath struct {
	segments []jsonPathSegment
}

type jsonPathKind uint8

const (
	jsonPathKey jsonPathKind = iota
	jsonPathIndex
	jsonPathWildcard
)

type jsonPathSegment struct {
	kind  jsonPathKind
	key   string
	index int
}

// ParseJSONPath parses and validates a JSON path expression. An empty string
// returns an empty JSONPath with nil error.
func ParseJSONPath(raw string) (JSONPath, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return JSONPath{}, nil
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return JSONPath{}, errors.New("JSON path must not contain line breaks or control characters")
	}
	if s == "$" || s == "." {
		return JSONPath{}, nil
	}
	if strings.HasPrefix(s, "$") {
		s = s[1:]
		if s == "" {
			return JSONPath{}, nil
		}
		if s[0] != '.' && s[0] != '[' {
			return JSONPath{}, fmt.Errorf("expected '.' or '[' after '$' in %q", raw)
		}
	}
	if strings.HasPrefix(s, ".") {
		s = s[1:]
		if s == "" {
			return JSONPath{}, fmt.Errorf("trailing '.' in %q", raw)
		}
	}

	var segs []jsonPathSegment
	i := 0
	for i < len(s) {
		switch s[i] {
		case '.':
			return JSONPath{}, fmt.Errorf("empty segment in JSON path %q", raw)
		case '[':
			seg, next, err := parseBracketSegment(s, i, raw)
			if err != nil {
				return JSONPath{}, err
			}
			segs = append(segs, seg)
			i = next
			if i < len(s) {
				if s[i] == '.' {
					i++
					if i >= len(s) {
						return JSONPath{}, fmt.Errorf("trailing '.' in %q", raw)
					}
				} else if s[i] != '[' {
					return JSONPath{}, fmt.Errorf("expected '.' or '[' after ']' in %q", raw)
				}
			}
		default:
			start := i
			for i < len(s) && s[i] != '.' && s[i] != '[' {
				if s[i] == ']' {
					return JSONPath{}, fmt.Errorf("unexpected ']' in JSON path %q", raw)
				}
				i++
			}
			key := strings.TrimSpace(s[start:i])
			if key == "" {
				return JSONPath{}, fmt.Errorf("empty key segment in JSON path %q", raw)
			}
			segs = append(segs, jsonPathSegment{kind: jsonPathKey, key: key})
			if i < len(s) && s[i] == '.' {
				i++
				if i >= len(s) {
					return JSONPath{}, fmt.Errorf("trailing '.' in %q", raw)
				}
			}
		}
	}
	return JSONPath{segments: segs}, nil
}

func parseBracketSegment(s string, start int, raw string) (jsonPathSegment, int, error) {
	i := start + 1
	if i >= len(s) {
		return jsonPathSegment{}, 0, fmt.Errorf("unclosed '[' in JSON path %q", raw)
	}
	// Wildcard: [] or [*]
	if s[i] == ']' {
		return jsonPathSegment{kind: jsonPathWildcard}, i + 1, nil
	}
	if s[i] == '*' && i+1 < len(s) && s[i+1] == ']' {
		return jsonPathSegment{kind: jsonPathWildcard}, i + 2, nil
	}
	// Quoted key: ['...'] or ["..."]
	if s[i] == '\'' || s[i] == '"' {
		quote := s[i]
		i++
		var b strings.Builder
		closed := false
		for i < len(s) {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
				i++
				continue
			}
			if s[i] == quote {
				i++
				closed = true
				break
			}
			b.WriteByte(s[i])
			i++
		}
		if !closed || i >= len(s) || s[i] != ']' {
			return jsonPathSegment{}, 0, fmt.Errorf("unclosed quoted bracket key in JSON path %q", raw)
		}
		if b.Len() == 0 {
			return jsonPathSegment{}, 0, fmt.Errorf("empty quoted bracket key in JSON path %q", raw)
		}
		return jsonPathSegment{kind: jsonPathKey, key: b.String()}, i + 1, nil
	}
	// Non-negative integer index: [0], [1], ...
	closeIdx := strings.IndexByte(s[i:], ']')
	if closeIdx < 0 {
		return jsonPathSegment{}, 0, fmt.Errorf("unclosed '[' in JSON path %q", raw)
	}
	numStr := s[i : i+closeIdx]
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 0 {
		return jsonPathSegment{}, 0, fmt.Errorf("invalid bracket index %q in JSON path %q (use a non-negative integer, *, or a quoted key)", numStr, raw)
	}
	return jsonPathSegment{kind: jsonPathIndex, index: n}, i + closeIdx + 1, nil
}

// CheckJSONPath reports whether raw is a valid JSON path expression (empty is
// allowed).
func CheckJSONPath(raw string) error {
	_, err := ParseJSONPath(raw)
	return err
}

// Eval evaluates the JSON path against a decoded JSON value (as produced by
// encoding/json into any) and returns all matching values in deterministic
// order.
func (p JSONPath) Eval(root any) []any {
	if root == nil {
		return nil
	}
	cur := []any{root}
	for _, seg := range p.segments {
		var next []any
		for _, node := range cur {
			switch seg.kind {
			case jsonPathKey:
				if m, ok := node.(map[string]any); ok {
					if v, exists := m[seg.key]; exists {
						next = append(next, v)
					}
				}
			case jsonPathIndex:
				if arr, ok := node.([]any); ok && seg.index >= 0 && seg.index < len(arr) {
					next = append(next, arr[seg.index])
				}
			case jsonPathWildcard:
				switch typed := node.(type) {
				case []any:
					next = append(next, typed...)
				case map[string]any:
					keys := make([]string, 0, len(typed))
					for k := range typed {
						keys = append(keys, k)
					}
					slices.Sort(keys)
					for _, k := range keys {
						next = append(next, typed[k])
					}
				}
			}
		}
		cur = next
		if len(cur) == 0 {
			return nil
		}
	}
	return cur
}
