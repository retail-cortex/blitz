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

package xlsx

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

func writeTypedCell(f *excelize.File, sheet, cell string, v any, ct ColumnType, styles workbookStyles) error {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case string:
		return writeStringOrTyped(f, sheet, cell, val, ct, styles)
	case bool:
		return f.SetCellBool(sheet, cell, val)
	case int:
		_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
		return f.SetCellInt(sheet, cell, int64(val))
	case int64:
		_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
		return f.SetCellInt(sheet, cell, val)
	case uint64:
		_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
		return f.SetCellValue(sheet, cell, val)
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return f.SetCellStr(sheet, cell, fmt.Sprint(val))
		}
		_ = f.SetCellStyle(sheet, cell, cell, styles.number)
		return f.SetCellFloat(sheet, cell, val, -1, 64)
	case json.Number:
		return writeJSONNumber(f, sheet, cell, val, styles)
	case time.Time:
		_ = f.SetCellStyle(sheet, cell, cell, dateStyle(ct, styles))
		return f.SetCellValue(sheet, cell, val)
	default:
		// Always serialize unknown/complex values via SetCellStr to prevent
		// formula injection (XLS-02).
		return f.SetCellStr(sheet, cell, fmt.Sprint(val))
	}
}

func writeJSONNumber(f *excelize.File, sheet, cell string, val json.Number, styles workbookStyles) error {
	if i, err := val.Int64(); err == nil {
		_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
		return f.SetCellInt(sheet, cell, i)
	}
	if fl, err := val.Float64(); err == nil && !math.IsNaN(fl) && !math.IsInf(fl, 0) {
		_ = f.SetCellStyle(sheet, cell, cell, styles.number)
		return f.SetCellFloat(sheet, cell, fl, -1, 64)
	}
	return f.SetCellStr(sheet, cell, val.String())
}

func dateStyle(ct ColumnType, styles workbookStyles) int {
	if ct == TypeTimestamp {
		return styles.timestamp
	}
	return styles.date
}

func writeStringOrTyped(f *excelize.File, sheet, cell, s string, ct ColumnType, styles workbookStyles) error {
	if s == "" {
		return nil
	}
	// Formula-injection defense (XLS-02): any string starting with =, +, -, @,
	// tab, or CR is always written as a literal string cell unless it is a
	// valid negative number in a numeric column.
	if ct == TypeInteger || ct == TypeNumber {
		if i, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64); err == nil && ct == TypeInteger {
			_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
			return f.SetCellInt(sheet, cell, i)
		}
		if fl, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil && !math.IsNaN(fl) && !math.IsInf(fl, 0) {
			_ = f.SetCellStyle(sheet, cell, cell, styles.number)
			return f.SetCellFloat(sheet, cell, fl, -1, 64)
		}
	}
	if ct == TypeBoolean {
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return f.SetCellBool(sheet, cell, b)
		}
	}
	if ct == TypeDate || ct == TypeTimestamp {
		if t, hasTime, ok := parseDateLike(s); ok {
			st := styles.date
			if hasTime {
				st = styles.timestamp
			}
			_ = f.SetCellStyle(sheet, cell, cell, st)
			return f.SetCellValue(sheet, cell, t)
		}
	}
	return f.SetCellStr(sheet, cell, s)
}

func toStreamCell(v any, ct ColumnType, styles workbookStyles) excelize.Cell {
	if v == nil {
		return excelize.Cell{}
	}
	switch val := v.(type) {
	case int:
		return excelize.Cell{StyleID: styles.integer, Value: val}
	case int64:
		return excelize.Cell{StyleID: styles.integer, Value: val}
	case float64:
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return excelize.Cell{Value: fmt.Sprint(val)}
		}
		return excelize.Cell{StyleID: styles.number, Value: val}
	case bool:
		return excelize.Cell{Value: val}
	case time.Time:
		return excelize.Cell{StyleID: dateStyle(ct, styles), Value: val}
	case string:
		return toStreamStringCell(val, ct, styles)
	default:
		return excelize.Cell{Value: fmt.Sprint(val)}
	}
}

func toStreamStringCell(val string, ct ColumnType, styles workbookStyles) excelize.Cell {
	if val == "" {
		return excelize.Cell{}
	}
	if ct == TypeInteger {
		if i, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64); err == nil {
			return excelize.Cell{StyleID: styles.integer, Value: i}
		}
	}
	if ct == TypeNumber {
		if fl, err := strconv.ParseFloat(strings.TrimSpace(val), 64); err == nil && !math.IsNaN(fl) && !math.IsInf(fl, 0) {
			return excelize.Cell{StyleID: styles.number, Value: fl}
		}
	}
	if ct == TypeDate || ct == TypeTimestamp {
		if t, hasTime, ok := parseDateLike(val); ok {
			st := styles.date
			if hasTime {
				st = styles.timestamp
			}
			return excelize.Cell{StyleID: st, Value: t}
		}
	}
	return excelize.Cell{Value: val}
}

func parseDateLike(s string) (time.Time, bool, bool) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.DateOnly, "2006/01/02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, false, true
		}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true, true
		}
	}
	return time.Time{}, false, false
}

func computeColWidths(cols []Column, rows [][]any) []float64 {
	n := len(cols)
	for i := 0; i < len(rows) && i < 200; i++ {
		if len(rows[i]) > n {
			n = len(rows[i])
		}
	}
	widths := make([]float64, n)
	for i := range widths {
		w := minColWidth
		if i < len(cols) {
			w = max(w, float64(utf8.RuneCountInString(cols[i].Name))+4)
		}
		for r := 0; r < len(rows) && r < 200; r++ {
			if i >= len(rows[r]) || rows[r][i] == nil {
				continue
			}
			w = max(w, float64(utf8.RuneCountInString(fmt.Sprint(rows[r][i])))+3)
		}
		widths[i] = min(w, maxColWidth)
	}
	return widths
}
