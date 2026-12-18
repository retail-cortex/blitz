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
	"bytes"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/xuri/excelize/v2"
)

// EditOp identifies a targeted mutation on a worksheet (TAB-07).
type EditOp string

const (
	// EditUpdateCell updates a single cell value at (Row, Col).
	EditUpdateCell EditOp = "update_cell"
	// EditInsertRow inserts a row at Row (or appends when Row < 1).
	EditInsertRow EditOp = "insert_row"
	// EditDeleteRows deletes the 1-based data rows listed in Rows.
	EditDeleteRows EditOp = "delete_rows"
	// EditAddColumn appends a new column header named Name.
	EditAddColumn EditOp = "add_column"
	// EditRenameColumn renames column Col's header to Name.
	EditRenameColumn EditOp = "rename_column"
	// EditFormatCells applies CellFormat JSON in Value across (Rows x Columns).
	EditFormatCells EditOp = "format_cells"
)

// Edit describes one mutation to apply to a worksheet. Row is 1-based among
// data rows (row 1 is Excel row 2, immediately after the header row). Col is
// 0-based.
type Edit struct {
	Op      EditOp
	Row     int
	Col     int
	Value   string
	Values  []string
	Rows    []int
	Columns []int
	Name    string
}

// ApplyEdits applies a batch of edits to sheet (or the first sheet if empty)
// in data, returning the updated .xlsx bytes while preserving all other sheets
// and formatting (TAB-07).
func ApplyEdits(data []byte, sheet string, edits []Edit) ([]byte, error) {
	f, err := excelize.OpenReader(bytes.NewReader(data), openOptions())
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	defer func() { _ = f.Close() }()

	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		return nil, fmt.Errorf("xlsx workbook has no sheets")
	}
	target := sheet
	if target == "" {
		target = sheets[0]
	}

	cols, err := readHeaderCols(f, target)
	if err != nil {
		return nil, err
	}

	hasFormula := false
	for _, e := range edits {
		switch e.Op {
		case EditUpdateCell:
			wroteFormula, err := applyUpdateCell(f, target, e)
			if err != nil {
				return nil, err
			}
			hasFormula = hasFormula || wroteFormula

		case EditInsertRow:
			wroteFormula, err := applyInsertRow(f, target, e)
			if err != nil {
				return nil, err
			}
			hasFormula = hasFormula || wroteFormula

		case EditDeleteRows:
			if err := applyDeleteRows(f, target, e.Rows); err != nil {
				return nil, err
			}

		case EditAddColumn:
			if err := applyAddColumn(f, target, &cols, e.Name); err != nil {
				return nil, err
			}

		case EditRenameColumn:
			if err := applyRenameColumn(f, target, cols, e.Col, e.Name); err != nil {
				return nil, err
			}

		case EditFormatCells:
			if err := applyFormatCells(f, target, e); err != nil {
				return nil, err
			}

		default:
			return nil, fmt.Errorf("unknown edit op %q", e.Op)
		}
	}

	if hasFormula {
		_ = f.UpdateLinkedValue()
	}

	var out bytes.Buffer
	if err := f.Write(&out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func applyUpdateCell(f *excelize.File, target string, e Edit) (bool, error) {
	if e.Row < 1 || e.Col < 0 {
		return false, fmt.Errorf("invalid cell coordinates (%d, %d)", e.Row, e.Col)
	}
	cell, err := excelize.CoordinatesToCellName(e.Col+1, e.Row+1)
	if err != nil {
		return false, err
	}
	return writeEditedCell(f, target, cell, e.Value)
}

func applyInsertRow(f *excelize.File, target string, e Edit) (bool, error) {
	excelRow := e.Row + 1
	if e.Row < 1 {
		// Append after the last existing XML row (including blank rows).
		rowCount, err := countSheetRows(f, target)
		if err != nil {
			return false, err
		}
		excelRow = max(rowCount+1, 2)
	} else if err := f.InsertRows(target, excelRow, 1); err != nil {
		return false, err
	}
	if len(e.Values) == 0 {
		cell, err := excelize.CoordinatesToCellName(1, excelRow)
		if err != nil {
			return false, err
		}
		return false, f.SetCellStr(target, cell, "")
	}
	hasFormula := false
	for c, v := range e.Values {
		cell, err := excelize.CoordinatesToCellName(c+1, excelRow)
		if err != nil {
			return false, err
		}
		wroteFormula, err := writeEditedCell(f, target, cell, v)
		if err != nil {
			return false, err
		}
		hasFormula = hasFormula || wroteFormula
	}
	return hasFormula, nil
}

func applyDeleteRows(f *excelize.File, target string, rows []int) error {
	if len(rows) == 0 {
		return nil
	}
	sorted := append([]int(nil), rows...)
	sort.Sort(sort.Reverse(sort.IntSlice(sorted)))
	prev := -1
	for _, r := range sorted {
		if r < 1 || r == prev {
			continue
		}
		prev = r
		if err := f.RemoveRow(target, r+1); err != nil {
			return err
		}
	}
	return nil
}

func applyAddColumn(f *excelize.File, target string, cols *[]string, name string) error {
	if name == "" {
		return fmt.Errorf("column name is required")
	}
	cell, err := excelize.CoordinatesToCellName(len(*cols)+1, 1)
	if err != nil {
		return err
	}
	if err := f.SetCellStr(target, cell, name); err != nil {
		return err
	}
	*cols = append(*cols, name)
	return nil
}

func applyRenameColumn(f *excelize.File, target string, cols []string, col int, name string) error {
	if col < 0 || name == "" {
		return fmt.Errorf("invalid rename column (%d, %q)", col, name)
	}
	cell, err := excelize.CoordinatesToCellName(col+1, 1)
	if err != nil {
		return err
	}
	if err := f.SetCellStr(target, cell, name); err != nil {
		return err
	}
	if col < len(cols) {
		cols[col] = name
	}
	return nil
}

func applyFormatCells(f *excelize.File, target string, e Edit) error {
	patch, err := parseCellFormat(e.Value)
	if err != nil {
		return fmt.Errorf("invalid cell format: %w", err)
	}
	rowList := e.Rows
	if len(rowList) == 0 && e.Row >= 1 {
		rowList = []int{e.Row}
	}
	colList := e.Columns
	if len(colList) == 0 && e.Col >= 0 {
		colList = []int{e.Col}
	}
	styleMap := map[int]int{}
	for _, r := range rowList {
		if r < 1 {
			continue
		}
		for _, c := range colList {
			if c < 0 {
				continue
			}
			cell, err := excelize.CoordinatesToCellName(c+1, r+1)
			if err != nil {
				return err
			}
			baseID, err := f.GetCellStyle(target, cell)
			if err != nil {
				return err
			}
			newID, cached := styleMap[baseID]
			if !cached {
				baseStyle, _ := f.GetStyle(baseID)
				newID, err = f.NewStyle(applyFormatPatch(baseStyle, patch))
				if err != nil {
					return err
				}
				styleMap[baseID] = newID
			}
			if err := f.SetCellStyle(target, cell, cell, newID); err != nil {
				return err
			}
		}
	}
	return nil
}

func countSheetRows(f *excelize.File, sheet string) (int, error) {
	rows, err := f.Rows(sheet)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	count := 0
	for rows.Next() {
		count++
	}
	if err := rows.Error(); err != nil {
		return 0, err
	}
	return count, nil
}

func writeEditedCell(f *excelize.File, sheet, cell, val string) (bool, error) {
	trimmed := strings.TrimSpace(val)
	if strings.HasPrefix(trimmed, "=") {
		expr := strings.TrimSpace(trimmed[1:])
		if expr != "" {
			_ = f.SetCellValue(sheet, cell, nil)
			return true, f.SetCellFormula(sheet, cell, expr)
		}
	}
	_ = f.SetCellFormula(sheet, cell, "")
	if trimmed == "" {
		// SetCellStr("") preserves the row element in <sheetData>.
		return false, f.SetCellStr(sheet, cell, "")
	}
	if strings.EqualFold(trimmed, "true") || strings.EqualFold(trimmed, "false") {
		if b, err := strconv.ParseBool(trimmed); err == nil {
			return false, f.SetCellBool(sheet, cell, b)
		}
	}
	if i, err := strconv.ParseInt(trimmed, 10, 64); err == nil {
		return false, f.SetCellInt(sheet, cell, i)
	}
	if fl, err := strconv.ParseFloat(trimmed, 64); err == nil && !math.IsNaN(fl) && !math.IsInf(fl, 0) {
		return false, f.SetCellFloat(sheet, cell, fl, -1, 64)
	}
	return false, f.SetCellStr(sheet, cell, val)
}

func readHeaderCols(f *excelize.File, sheet string) ([]string, error) {
	rows, err := f.Rows(sheet)
	if err != nil {
		return nil, fmt.Errorf("sheet %q: %w", sheet, err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return rows.Columns()
	}
	return nil, nil
}
