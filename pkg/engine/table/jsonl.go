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

package table

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

const (
	jsonlSampleLimit = 1000
	jsonlMaxLineSize = 4 << 20 // 4 MiB
)

// JSONLSource streams NDJSON / JSONL files as tabular rows (TAB-01).
type JSONLSource struct {
	scanner *bufio.Scanner
	cols    []string
	colIdx  map[string]int
	buf     []map[string]any
	pos     int
}

// NewJSONLSource samples up to 1,000 JSON objects from r to establish a stable
// column order and streams remaining lines on demand.
func NewJSONLSource(r io.Reader) (*JSONLSource, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), jsonlMaxLineSize)

	s := &JSONLSource{
		scanner: sc,
		colIdx:  make(map[string]int),
	}

	for len(s.buf) < jsonlSampleLimit && sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var obj map[string]any
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			continue
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			if _, ok := s.colIdx[k]; !ok {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			s.colIdx[k] = len(s.cols)
			s.cols = append(s.cols, k)
		}
		s.buf = append(s.buf, obj)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(s.cols) == 0 && len(s.buf) == 0 {
		return nil, io.EOF
	}
	return s, nil
}

// Columns returns the discovered JSON object keys.
func (s *JSONLSource) Columns() []string { return s.cols }

// Next returns the next JSONL row in column order, or io.EOF.
func (s *JSONLSource) Next() ([]string, error) {
	if s.pos < len(s.buf) {
		obj := s.buf[s.pos]
		s.pos++
		return s.flatten(obj), nil
	}
	for s.scanner.Scan() {
		line := bytes.TrimSpace(s.scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var obj map[string]any
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		if err := dec.Decode(&obj); err != nil {
			continue
		}
		return s.flatten(obj), nil
	}
	if err := s.scanner.Err(); err != nil {
		return nil, err
	}
	return nil, io.EOF
}

// Close releases buffered memory.
func (s *JSONLSource) Close() error {
	s.buf = nil
	return nil
}

func (s *JSONLSource) flatten(obj map[string]any) []string {
	row := make([]string, len(s.cols))
	for k, v := range obj {
		idx, ok := s.colIdx[k]
		if !ok {
			continue
		}
		row[idx] = formatJSONValue(v)
	}
	return row
}

func formatJSONValue(v any) string {
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	default:
		b, err := json.Marshal(t)
		if err != nil {
			return strings.TrimSpace(fmt.Sprint(t))
		}
		return string(b)
	}
}
