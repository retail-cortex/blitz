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
	s, empty, err := stripJSONPathRoot(raw)
	if err != nil || empty {
		return JSONPath{}, err
	}
	var segs []jsonPathSegment
	for i := 0; i < len(s); {
		var seg jsonPathSegment
		switch s[i] {
		case '.':
			return JSONPath{}, fmt.Errorf("empty segment in JSON path %q", raw)
		case '[':
			seg, i, err = parseBracketSegment(s, i, raw)
			if err == nil {
				i, err = consumeAfterBracket(s, i, raw)
			}
		default:
			seg, i, err = parseKeySegment(s, i, raw)
		}
		if err != nil {
			return JSONPath{}, err
		}
		segs = append(segs, seg)
	}
	return JSONPath{segments: segs}, nil
}

func stripJSONPathRoot(raw string) (body string, empty bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", true, nil
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return "", false, errors.New("JSON path must not contain line breaks or control characters")
	}
	if s == "$" || s == "." {
		return "", true, nil
	}
	if strings.HasPrefix(s, "$") {
		s = s[1:]
		if s[0] != '.' && s[0] != '[' {
			return "", false, fmt.Errorf("expected '.' or '[' after '$' in %q", raw)
		}
	}
	if strings.HasPrefix(s, ".") {
		s = s[1:]
		if s == "" {
			return "", false, fmt.Errorf("trailing '.' in %q", raw)
		}
	}
	return s, false, nil
}

func consumeAfterBracket(s string, i int, raw string) (int, error) {
	if i >= len(s) {
		return i, nil
	}
	if s[i] == '.' {
		i++
		if i >= len(s) {
			return 0, fmt.Errorf("trailing '.' in %q", raw)
		}
		return i, nil
	}
	if s[i] != '[' {
		return 0, fmt.Errorf("expected '.' or '[' after ']' in %q", raw)
	}
	return i, nil
}

func parseKeySegment(s string, start int, raw string) (jsonPathSegment, int, error) {
	i := start
	for i < len(s) && s[i] != '.' && s[i] != '[' {
		if s[i] == ']' {
			return jsonPathSegment{}, 0, fmt.Errorf("unexpected ']' in JSON path %q", raw)
		}
		i++
	}
	key := strings.TrimSpace(s[start:i])
	if key == "" {
		return jsonPathSegment{}, 0, fmt.Errorf("empty key segment in JSON path %q", raw)
	}
	if i < len(s) && s[i] == '.' {
		i++
		if i >= len(s) {
			return jsonPathSegment{}, 0, fmt.Errorf("trailing '.' in %q", raw)
		}
	}
	return jsonPathSegment{kind: jsonPathKey, key: key}, i, nil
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
		return parseQuotedBracketKey(s, i, raw)
	}
	// Non-negative integer index: [0], [1], ...
	return parseBracketIndex(s, i, raw)
}

func parseQuotedBracketKey(s string, quoteIdx int, raw string) (jsonPathSegment, int, error) {
	quote := s[quoteIdx]
	i := quoteIdx + 1
	var b strings.Builder
	closed := false
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) {
			b.WriteByte(s[i+1])
			i += 2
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

func parseBracketIndex(s string, start int, raw string) (jsonPathSegment, int, error) {
	closeIdx := strings.IndexByte(s[start:], ']')
	if closeIdx < 0 {
		return jsonPathSegment{}, 0, fmt.Errorf("unclosed '[' in JSON path %q", raw)
	}
	numStr := s[start : start+closeIdx]
	n, err := strconv.Atoi(numStr)
	if err != nil || n < 0 {
		return jsonPathSegment{}, 0, fmt.Errorf("invalid bracket index %q in JSON path %q (use a non-negative integer, *, or a quoted key)", numStr, raw)
	}
	return jsonPathSegment{kind: jsonPathIndex, index: n}, start + closeIdx + 1, nil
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
			next = append(next, evalSegment(node, seg)...)
		}
		cur = next
		if len(cur) == 0 {
			return nil
		}
	}
	return cur
}

func evalSegment(node any, seg jsonPathSegment) []any {
	switch seg.kind {
	case jsonPathKey:
		if m, ok := node.(map[string]any); ok {
			if v, exists := m[seg.key]; exists {
				return []any{v}
			}
		}
	case jsonPathIndex:
		if arr, ok := node.([]any); ok && seg.index >= 0 && seg.index < len(arr) {
			return []any{arr[seg.index]}
		}
	case jsonPathWildcard:
		return evalWildcard(node)
	}
	return nil
}

func evalWildcard(node any) []any {
	switch typed := node.(type) {
	case []any:
		return typed
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for k := range typed {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]any, 0, len(keys))
		for _, k := range keys {
			out = append(out, typed[k])
		}
		return out
	}
	return nil
}
