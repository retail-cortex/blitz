// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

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
		return writeIntCell(f, sheet, cell, int64(val), styles)
	case int64:
		return writeIntCell(f, sheet, cell, val, styles)
	case uint64:
		_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
		return f.SetCellValue(sheet, cell, val)
	case float64:
		return writeFloatCell(f, sheet, cell, val, styles)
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

func writeIntCell(f *excelize.File, sheet, cell string, val int64, styles workbookStyles) error {
	_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
	return f.SetCellInt(sheet, cell, val)
}

func writeFloatCell(f *excelize.File, sheet, cell string, val float64, styles workbookStyles) error {
	if !isFiniteFloat(val) {
		return f.SetCellStr(sheet, cell, fmt.Sprint(val))
	}
	_ = f.SetCellStyle(sheet, cell, cell, styles.number)
	return f.SetCellFloat(sheet, cell, val, -1, 64)
}

func isFiniteFloat(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func writeJSONNumber(f *excelize.File, sheet, cell string, val json.Number, styles workbookStyles) error {
	if i, err := val.Int64(); err == nil {
		return writeIntCell(f, sheet, cell, i, styles)
	}
	if fl, err := val.Float64(); err == nil && isFiniteFloat(fl) {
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
	switch ct {
	case TypeInteger, TypeNumber:
		if ok, err := writeNumericString(f, sheet, cell, s, ct, styles); ok {
			return err
		}
	case TypeBoolean:
		if b, err := strconv.ParseBool(strings.TrimSpace(s)); err == nil {
			return f.SetCellBool(sheet, cell, b)
		}
	case TypeDate, TypeTimestamp:
		if ok, err := writeDateString(f, sheet, cell, s, styles); ok {
			return err
		}
	}
	return f.SetCellStr(sheet, cell, s)
}

func writeNumericString(f *excelize.File, sheet, cell, s string, ct ColumnType, styles workbookStyles) (bool, error) {
	trimmed := strings.TrimSpace(s)
	if ct == TypeInteger {
		if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
			return true, writeIntCell(f, sheet, cell, i, styles)
		}
	}
	if fl, err := strconv.ParseFloat(trimmed, 64); err == nil && isFiniteFloat(fl) {
		_ = f.SetCellStyle(sheet, cell, cell, styles.number)
		return true, f.SetCellFloat(sheet, cell, fl, -1, 64)
	}
	return false, nil
}

func writeDateString(f *excelize.File, sheet, cell, s string, styles workbookStyles) (bool, error) {
	t, hasTime, ok := parseDateLike(s)
	if !ok {
		return false, nil
	}
	st := styles.date
	if hasTime {
		st = styles.timestamp
	}
	_ = f.SetCellStyle(sheet, cell, cell, st)
	return true, f.SetCellValue(sheet, cell, t)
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
