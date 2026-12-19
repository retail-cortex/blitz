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
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxTrackedGroups  = 10_000
	defaultAggLimit   = 200
	maxAggLimit       = 1000
	maxGroupByColumns = 2
)

// AggregateMeasure defines one aggregation calculation over a column.
type AggregateMeasure struct {
	Col int    // 0-based column index (-1 for row count)
	Op  string // "count", "sum", "avg", "min", "max"
}

// AggregateQuery asks for grouped summary rows over a RowSource (TAB-03).
type AggregateQuery struct {
	Search     string
	Filters    map[int]string
	GroupBy    []int  // 0..2 column indices
	TimeBucket string // "", "day", "week", "month", "year" (applied to GroupBy[0])
	Measures   []AggregateMeasure
	Limit      int
}

// AggregateResult holds the aggregated columns and rows.
type AggregateResult struct {
	Columns   []string
	Rows      [][]string
	Total     int
	Matched   int
	Truncated bool
}

type aggState struct {
	keys  []string
	count int
	sums  []float64
	mins  []float64
	maxs  []float64
	nums  []int
}

// Aggregate streams src and computes grouped aggregations with bounded memory
// (TAB-03).
func Aggregate(ctx context.Context, src RowSource, q AggregateQuery) (AggregateResult, error) {
	if err := ctx.Err(); err != nil {
		return AggregateResult{}, err
	}
	header := src.Columns()
	if len(q.GroupBy) > maxGroupByColumns {
		return AggregateResult{}, fmt.Errorf("at most %d group_by columns supported", maxGroupByColumns)
	}
	for _, g := range q.GroupBy {
		if g < 0 || g >= len(header) {
			return AggregateResult{}, fmt.Errorf("group_by column %d out of range", g)
		}
	}
	measures := q.Measures
	if len(measures) == 0 {
		measures = []AggregateMeasure{{Col: -1, Op: "count"}}
	}
	for i, m := range measures {
		op := strings.ToLower(strings.TrimSpace(m.Op))
		switch op {
		case "count", "sum", "avg", "min", "max":
		default:
			return AggregateResult{}, fmt.Errorf("unsupported measure op %q", m.Op)
		}
		if op != "count" && (m.Col < 0 || m.Col >= len(header)) {
			return AggregateResult{}, fmt.Errorf("measure column %d out of range", m.Col)
		}
		measures[i].Op = op
	}

	filters := map[int]Filter{}
	for col, expr := range q.Filters {
		f, err := ParseFilter(expr)
		if err != nil {
			return AggregateResult{}, fmt.Errorf("%w on %s: %w", ErrBadFilter, columnName(header, col), err)
		}
		filters[col] = f
	}
	search := strings.ToLower(strings.TrimSpace(q.Search))
	limit := q.Limit
	if limit <= 0 {
		limit = defaultAggLimit
	}
	if limit > maxAggLimit {
		limit = maxAggLimit
	}

	groups := make(map[string]*aggState)
	var order []*aggState
	res := AggregateResult{}

	for n := 1; ; n++ {
		if n%4096 == 0 && ctx.Err() != nil {
			return AggregateResult{}, ctx.Err()
		}
		rec, err := src.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return AggregateResult{}, err
		}
		res.Total++
		if !matches(rec, search, filters) {
			continue
		}
		res.Matched++

		keyParts := make([]string, len(q.GroupBy))
		for i, colIdx := range q.GroupBy {
			v := ""
			if colIdx < len(rec) {
				v = strings.TrimSpace(rec[colIdx])
			}
			if i == 0 && q.TimeBucket != "" && v != "" {
				v = bucketTime(v, q.TimeBucket)
			}
			if v == "" {
				v = "(empty)"
			}
			keyParts[i] = v
		}
		mapKey := strings.Join(keyParts, "\x00")
		st, ok := groups[mapKey]
		if !ok {
			if len(groups) >= maxTrackedGroups {
				res.Truncated = true
				continue
			}
			st = &aggState{
				keys: keyParts,
				sums: make([]float64, len(measures)),
				mins: make([]float64, len(measures)),
				maxs: make([]float64, len(measures)),
				nums: make([]int, len(measures)),
			}
			for i := range measures {
				st.mins[i] = math.Inf(1)
				st.maxs[i] = math.Inf(-1)
			}
			groups[mapKey] = st
			order = append(order, st)
		}
		st.count++
		for i, m := range measures {
			if m.Op == "count" {
				if m.Col < 0 || (m.Col < len(rec) && strings.TrimSpace(rec[m.Col]) != "") {
					st.nums[i]++
				}
				continue
			}
			if m.Col >= len(rec) {
				continue
			}
			if v, ok := number(rec[m.Col]); ok {
				st.nums[i]++
				st.sums[i] += v
				if v < st.mins[i] {
					st.mins[i] = v
				}
				if v > st.maxs[i] {
					st.maxs[i] = v
				}
			}
		}
	}

	// Build output column names.
	for _, g := range q.GroupBy {
		res.Columns = append(res.Columns, header[g])
	}
	for _, m := range measures {
		if m.Col < 0 {
			res.Columns = append(res.Columns, "count")
		} else {
			res.Columns = append(res.Columns, fmt.Sprintf("%s(%s)", m.Op, header[m.Col]))
		}
	}

	// Sort: chronological ascending for time buckets, else first measure descending.
	if q.TimeBucket != "" && len(q.GroupBy) > 0 {
		sort.SliceStable(order, func(i, j int) bool {
			return order[i].keys[0] < order[j].keys[0]
		})
	} else if len(measures) > 0 {
		sort.SliceStable(order, func(i, j int) bool {
			return measureNumeric(order[i], 0, measures[0]) > measureNumeric(order[j], 0, measures[0])
		})
	}

	if len(order) > limit {
		order = order[:limit]
		res.Truncated = true
	}

	res.Rows = make([][]string, len(order))
	for rIdx, st := range order {
		row := make([]string, 0, len(st.keys)+len(measures))
		row = append(row, st.keys...)
		for i, m := range measures {
			row = append(row, formatMeasure(st, i, m))
		}
		res.Rows[rIdx] = row
	}
	return res, nil
}

func measureNumeric(st *aggState, idx int, m AggregateMeasure) float64 {
	switch m.Op {
	case "count":
		return float64(st.nums[idx])
	case "sum":
		return st.sums[idx]
	case "avg":
		if st.nums[idx] == 0 {
			return 0
		}
		return st.sums[idx] / float64(st.nums[idx])
	case "min":
		if st.nums[idx] == 0 {
			return 0
		}
		return st.mins[idx]
	case "max":
		if st.nums[idx] == 0 {
			return 0
		}
		return st.maxs[idx]
	}
	return 0
}

func formatMeasure(st *aggState, idx int, m AggregateMeasure) string {
	if m.Op == "count" {
		return strconv.Itoa(st.nums[idx])
	}
	if st.nums[idx] == 0 {
		return ""
	}
	return strconv.FormatFloat(measureNumeric(st, idx, m), 'g', -1, 64)
}

func bucketTime(raw, bucket string) string {
	for _, layout := range dateLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			t = t.UTC()
			switch strings.ToLower(bucket) {
			case "year":
				return t.Format("2006")
			case "month":
				return t.Format("2006-01")
			case "week":
				y, w := t.ISOWeek()
				return fmt.Sprintf("%04d-W%02d", y, w)
			case "day":
				return t.Format(time.DateOnly)
			}
		}
	}
	return raw
}
