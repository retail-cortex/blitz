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

package tools

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/table"
	"github.com/retail-cortex/blitz/pkg/xlsx"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// InspectTableInput defines arguments for inspect_table (XLS-05).
type InspectTableInput struct {
	Path       string            `json:"path" jsonschema:"Workspace path to a .csv, .tsv, .xlsx, .parquet, or .jsonl file"`
	Sheet      string            `json:"sheet,omitempty" jsonschema:"Worksheet name when inspecting a multi-sheet .xlsx file"`
	Search     string            `json:"search,omitempty" jsonschema:"Optional substring filter across cells"`
	Filters    map[string]string `json:"filters,omitempty" jsonschema:"Optional column name or 0-based index to filter expression (>5, 10..20, =north, empty)"`
	GroupBy    []int             `json:"group_by,omitempty" jsonschema:"Optional 0-based column indices (up to 2) to aggregate by"`
	TimeBucket string            `json:"time_bucket,omitempty" jsonschema:"Optional time bucket for group_by[0]: day, week, month, year"`
	Measures   []InspectMeasure  `json:"measures,omitempty" jsonschema:"Aggregations to compute when group_by or measures is set"`
	Limit      int               `json:"limit,omitempty" jsonschema:"Max sample or grouped rows to return (default 20, max 100)"`
}

// InspectMeasure defines one aggregation measure for inspect_table.
type InspectMeasure struct {
	Col int    `json:"col" jsonschema:"0-based column index (-1 for row count)"`
	Op  string `json:"op" jsonschema:"count, sum, avg, min, or max"`
}

// InspectTableOutput returns schema, summary stats, and sample/grouped rows.
type InspectTableOutput struct {
	Path        string         `json:"path"`
	Sheets      []string       `json:"sheets,omitempty"`
	ActiveSheet string         `json:"active_sheet,omitempty"`
	Columns     []table.Column `json:"columns,omitempty"`
	Rows        [][]string     `json:"rows,omitempty"`
	Total       int            `json:"total"`
	Matched     int            `json:"matched"`
	Truncated   bool           `json:"truncated,omitempty"`
	Error       string         `json:"error,omitempty"`
}

// NewInspectTableTool creates a read-only tool for profiling, sampling, and
// aggregating CSV, TSV, XLSX, Parquet, and JSONL files without loading entire
// datasets into the model context (XLS-05).
func NewInspectTableTool(ws *Workspace) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{
			Name: "inspect_table",
			Description: "Inspect a tabular file (.csv, .tsv, .xlsx, .parquet, .jsonl): returns sheet names, column types & summary stats (min, max, mean, sum, distinct, empty), " +
				"and either filtered sample rows or grouped aggregations.",
		},
		func(ctx agent.Context, input InspectTableInput) (InspectTableOutput, error) {
			fail := func(msg string) (InspectTableOutput, error) {
				return InspectTableOutput{Path: input.Path, Error: msg}, nil
			}
			rel, err := ws.Rel(input.Path)
			if err != nil {
				return fail(err.Error())
			}
			if !table.IsTable(rel) {
				return fail(fmt.Sprintf("%s is not a supported table format", input.Path))
			}
			f, err := ws.Open(rel)
			if err != nil {
				return fail(err.Error())
			}
			defer f.Close()

			var sheets []string
			var activeSheet string
			var cols []table.Column
			if strings.EqualFold(path.Ext(rel), ".xlsx") {
				it, err := xlsx.OpenSheet(f, input.Sheet)
				if err != nil {
					return fail(err.Error())
				}
				sheets = it.Sheets()
				activeSheet = it.ActiveSheet()
				cols, _, err = table.ProfileSource(it, 5000)
				_ = it.Close()
				if err != nil && !errors.Is(err, io.EOF) {
					return fail(err.Error())
				}
			} else {
				src, err := openAgentTableSource(f, rel, input.Sheet)
				if errors.Is(err, io.EOF) {
					return InspectTableOutput{Path: rel}, nil
				}
				if err != nil {
					return fail(err.Error())
				}
				cols, _, err = table.ProfileSource(src, 5000)
				_ = src.Close()
				if err != nil && !errors.Is(err, io.EOF) {
					return fail(err.Error())
				}
			}
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return fail(err.Error())
			}
			return runInspect(ctx, f, rel, input, sheets, activeSheet, cols)
		},
	)
}

func runInspect(ctx agent.Context, f *os.File, rel string, input InspectTableInput, sheets []string, activeSheet string, cols []table.Column) (InspectTableOutput, error) {
	fail := func(msg string) (InspectTableOutput, error) {
		return InspectTableOutput{Path: input.Path, Error: msg}, nil
	}
	limit := input.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	src, err := openAgentTableSource(f, rel, input.Sheet)
	if err != nil {
		return fail(err.Error())
	}
	defer src.Close()

	filters, err := resolveInspectFilters(src.Columns(), input.Filters)
	if err != nil {
		return fail(err.Error())
	}

	if len(input.GroupBy) > 0 || len(input.Measures) > 0 {
		measures := make([]table.AggregateMeasure, len(input.Measures))
		for i, m := range input.Measures {
			measures[i] = table.AggregateMeasure{Col: m.Col, Op: m.Op}
		}
		agg, err := table.Aggregate(ctx, src, table.AggregateQuery{
			Search:     input.Search,
			Filters:    filters,
			GroupBy:    input.GroupBy,
			TimeBucket: input.TimeBucket,
			Measures:   measures,
			Limit:      limit,
		})
		if err != nil {
			return fail(err.Error())
		}
		aggCols := make([]table.Column, len(agg.Columns))
		for i, name := range agg.Columns {
			aggCols[i] = table.Column{Name: name}
		}
		return InspectTableOutput{
			Path:        rel,
			Sheets:      sheets,
			ActiveSheet: activeSheet,
			Columns:     aggCols,
			Rows:        agg.Rows,
			Total:       agg.Total,
			Matched:     agg.Matched,
			Truncated:   agg.Truncated,
		}, nil
	}

	page, err := table.ReadSource(ctx, src, table.Query{
		Search:  input.Search,
		Filters: filters,
		Sort:    -1,
		Limit:   limit,
	})
	if err != nil {
		return fail(err.Error())
	}
	rows := make([][]string, len(page.Rows))
	for i, r := range page.Rows {
		rows[i] = r.Cells
	}
	return InspectTableOutput{
		Path:        rel,
		Sheets:      sheets,
		ActiveSheet: activeSheet,
		Columns:     cols,
		Rows:        rows,
		Total:       page.Total,
		Matched:     page.Matched,
		Truncated:   page.Matched > len(rows),
	}, nil
}

func resolveInspectFilters(cols []string, raw map[string]string) (map[int]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[int]string, len(raw))
	for k, expr := range raw {
		if idx, err := strconv.Atoi(k); err == nil {
			out[idx] = expr
			continue
		}
		matched := -1
		for i, c := range cols {
			if strings.EqualFold(strings.TrimSpace(c), strings.TrimSpace(k)) {
				matched = i
				break
			}
		}
		if matched < 0 {
			return nil, fmt.Errorf("unknown filter column %q", k)
		}
		out[matched] = expr
	}
	return out, nil
}
