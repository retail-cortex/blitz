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

// Package xlsx reads, edits, and writes Excel (.xlsx) workbooks using
// github.com/xuri/excelize/v2 (XLS-01..XLS-03, TAB-07).
package xlsx

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// ColumnType describes a column's portable semantic type for Excel cell
// formatting and type conversion.
type ColumnType string

const (
	// TypeString represents plain text cells.
	TypeString ColumnType = "string"
	// TypeInteger represents whole-number cells.
	TypeInteger ColumnType = "integer"
	// TypeNumber represents floating-point numeric cells.
	TypeNumber ColumnType = "number"
	// TypeBoolean represents boolean cells.
	TypeBoolean ColumnType = "boolean"
	// TypeDate represents calendar date cells.
	TypeDate ColumnType = "date"
	// TypeTime represents time-of-day cells.
	TypeTime ColumnType = "time"
	// TypeTimestamp represents date-time timestamp cells.
	TypeTimestamp ColumnType = "timestamp"
	// TypeJSON represents JSON payload cells stored as literal strings.
	TypeJSON ColumnType = "json"
	// TypeBytes represents binary payload cells stored as text.
	TypeBytes ColumnType = "bytes"
	// TypeOther represents fallback cells stored as literal strings.
	TypeOther ColumnType = "other"
)

// Column defines a sheet column header and optional semantic type.
type Column struct {
	Name   string
	Type   ColumnType
	Format string
}

// ChartSpec describes an optional native Excel chart or embedded PNG chart
// attached to a Sheet (XLS-03).
type ChartSpec struct {
	Type          string // "bar", "col", "line", "area", "pie", "scatter"
	Title         string
	CategoriesCol int    // 0-based column index for categories/X-axis
	SeriesCols    []int  // 0-based column indices for series/Y-axis
	PNG           []byte // optional pre-rendered PNG image to embed
}

// Sheet is one worksheet in a Workbook.
type Sheet struct {
	Name         string
	Columns      []Column
	Rows         [][]any
	FreezeHeader bool
	AutoFilter   bool
	Charts       []ChartSpec
}

// Workbook is an Excel workbook to render as .xlsx.
type Workbook struct {
	Title  string
	Author string
	Sheets []Sheet
}

const (
	streamRowThreshold = 2000
	minColWidth        = 10.0
	maxColWidth        = 48.0
)

// Render serializes wb into .xlsx bytes (XLS-01).
func Render(wb Workbook) ([]byte, error) {
	var buf bytes.Buffer
	if err := Write(&buf, wb); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Write serializes wb as an .xlsx file to w (XLS-01..XLS-03).
func Write(w io.Writer, wb Workbook) error {
	f := excelize.NewFile()
	defer func() { _ = f.Close() }()

	if wb.Title != "" || wb.Author != "" {
		_ = f.SetDocProps(&excelize.DocProperties{
			Title:   wb.Title,
			Creator: wb.Author,
		})
	}

	styles, err := newWorkbookStyles(f)
	if err != nil {
		return fmt.Errorf("xlsx styles: %w", err)
	}

	if len(wb.Sheets) == 0 {
		wb.Sheets = []Sheet{{Name: "Sheet1"}}
	}

	usedNames := make(map[string]int, len(wb.Sheets))
	for idx, s := range wb.Sheets {
		sheetName := sanitizeSheetName(s.Name, idx+1, usedNames)
		if idx == 0 {
			if err := f.SetSheetName("Sheet1", sheetName); err != nil {
				return fmt.Errorf("rename sheet: %w", err)
			}
		} else {
			if _, err := f.NewSheet(sheetName); err != nil {
				return fmt.Errorf("new sheet %q: %w", sheetName, err)
			}
		}
		if err := writeSheet(f, sheetName, s, styles); err != nil {
			return fmt.Errorf("write sheet %q: %w", sheetName, err)
		}
	}
	f.SetActiveSheet(0)
	return f.Write(w)
}

type workbookStyles struct {
	header    int
	integer   int
	number    int
	date      int
	timestamp int
}

func newWorkbookStyles(f *excelize.File) (workbookStyles, error) {
	var s workbookStyles
	var err error
	s.header, err = f.NewStyle(&excelize.Style{
		Font: &excelize.Font{Bold: true, Color: "#1F2937"},
		Fill: excelize.Fill{Type: "pattern", Color: []string{"#F3F4F6"}, Pattern: 1},
		Border: []excelize.Border{
			{Type: "bottom", Color: "#D1D5DB", Style: 1},
		},
	})
	if err != nil {
		return s, err
	}
	s.integer, err = f.NewStyle(&excelize.Style{NumFmt: 3}) // #,##0
	if err != nil {
		return s, err
	}
	s.number, err = f.NewStyle(&excelize.Style{NumFmt: 4}) // #,##0.00
	if err != nil {
		return s, err
	}
	s.date, err = f.NewStyle(&excelize.Style{CustomNumFmt: strPtr("yyyy-mm-dd")})
	if err != nil {
		return s, err
	}
	s.timestamp, err = f.NewStyle(&excelize.Style{CustomNumFmt: strPtr("yyyy-mm-dd hh:mm:ss")})
	return s, err
}

func strPtr(s string) *string { return &s }

func writeSheet(f *excelize.File, sheetName string, s Sheet, styles workbookStyles) error {
	useStream := len(s.Rows) > streamRowThreshold && len(s.Charts) == 0
	widths := computeColWidths(s.Columns, s.Rows)

	if useStream {
		sw, err := f.NewStreamWriter(sheetName)
		if err != nil {
			return err
		}
		for i, w := range widths {
			_ = sw.SetColWidth(i+1, i+1, w)
		}
		if len(s.Columns) > 0 {
			hdr := make([]any, len(s.Columns))
			for i, c := range s.Columns {
				hdr[i] = excelize.Cell{StyleID: styles.header, Value: c.Name}
			}
			if err := sw.SetRow("A1", hdr); err != nil {
				return err
			}
		}
		startRow := 1
		if len(s.Columns) > 0 {
			startRow = 2
		}
		for rIdx, row := range s.Rows {
			vals := make([]any, len(row))
			for cIdx, v := range row {
				var ct ColumnType
				if cIdx < len(s.Columns) {
					ct = s.Columns[cIdx].Type
				}
				vals[cIdx] = toStreamCell(v, ct, styles)
			}
			cell, err := excelize.CoordinatesToCellName(1, startRow+rIdx)
			if err != nil {
				return err
			}
			if err := sw.SetRow(cell, vals); err != nil {
				return err
			}
		}
		if err := sw.Flush(); err != nil {
			return err
		}
	} else {
		for i, w := range widths {
			colName, err := excelize.ColumnNumberToName(i + 1)
			if err == nil {
				_ = f.SetColWidth(sheetName, colName, colName, w)
			}
		}
		if len(s.Columns) > 0 {
			for cIdx, col := range s.Columns {
				cell, err := excelize.CoordinatesToCellName(cIdx+1, 1)
				if err != nil {
					return err
				}
				if err := f.SetCellStr(sheetName, cell, col.Name); err != nil {
					return err
				}
				_ = f.SetCellStyle(sheetName, cell, cell, styles.header)
			}
		}
		startRow := 1
		if len(s.Columns) > 0 {
			startRow = 2
		}
		for rIdx, row := range s.Rows {
			for cIdx, v := range row {
				cell, err := excelize.CoordinatesToCellName(cIdx+1, startRow+rIdx)
				if err != nil {
					return err
				}
				var ct ColumnType
				if cIdx < len(s.Columns) {
					ct = s.Columns[cIdx].Type
				}
				if err := writeTypedCell(f, sheetName, cell, v, ct, styles); err != nil {
					return err
				}
			}
		}
	}

	if s.FreezeHeader && len(s.Columns) > 0 {
		_ = f.SetPanes(sheetName, &excelize.Panes{
			Freeze:      true,
			YSplit:      1,
			TopLeftCell: "A2",
			ActivePane:  "bottomLeft",
		})
	}
	if s.AutoFilter && len(s.Columns) > 0 {
		lastCol, err := excelize.ColumnNumberToName(len(s.Columns))
		if err == nil {
			lastRow := 1 + len(s.Rows)
			_ = f.AutoFilter(sheetName, fmt.Sprintf("A1:%s%d", lastCol, lastRow), nil)
		}
	}

	if len(s.Charts) > 0 {
		if err := attachCharts(f, sheetName, s); err != nil {
			return err
		}
	}
	return nil
}

func attachCharts(f *excelize.File, sheetName string, s Sheet) error {
	anchorCol := len(s.Columns) + 2
	if anchorCol < 2 {
		anchorCol = 2
	}
	anchorRow := 2
	for _, ch := range s.Charts {
		anchor, err := excelize.CoordinatesToCellName(anchorCol, anchorRow)
		if err != nil {
			return err
		}
		if len(ch.PNG) > 0 {
			if err := f.AddPictureFromBytes(sheetName, anchor, &excelize.Picture{
				Extension: ".png",
				File:      ch.PNG,
				Format:    &excelize.GraphicOptions{ScaleX: 0.5, ScaleY: 0.5},
			}); err != nil {
				return fmt.Errorf("embed chart png: %w", err)
			}
			anchorRow += 22
			continue
		}
		if len(ch.SeriesCols) == 0 || len(s.Rows) == 0 {
			continue
		}
		catCol, err := excelize.ColumnNumberToName(ch.CategoriesCol + 1)
		if err != nil {
			continue
		}
		lastRow := 1 + len(s.Rows)
		catRange := fmt.Sprintf("'%s'!$%s$2:$%s$%d", sheetName, catCol, catCol, lastRow)
		var series []excelize.ChartSeries
		for _, sc := range ch.SeriesCols {
			valCol, err := excelize.ColumnNumberToName(sc + 1)
			if err != nil {
				continue
			}
			nameRef := fmt.Sprintf("'%s'!$%s$1", sheetName, valCol)
			valRef := fmt.Sprintf("'%s'!$%s$2:$%s$%d", sheetName, valCol, valCol, lastRow)
			series = append(series, excelize.ChartSeries{
				Name:       nameRef,
				Categories: catRange,
				Values:     valRef,
			})
		}
		if len(series) == 0 {
			continue
		}
		chartType := mapChartType(ch.Type)
		if err := f.AddChart(sheetName, anchor, &excelize.Chart{
			Type:   chartType,
			Series: series,
			Title:  excelize.ChartTitle{Paragraph: []excelize.RichTextRun{{Text: ch.Title}}},
		}); err != nil {
			return fmt.Errorf("add chart: %w", err)
		}
		anchorRow += 18
	}
	return nil
}

func mapChartType(t string) excelize.ChartType {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "bar":
		return excelize.Bar
	case "line":
		return excelize.Line
	case "area":
		return excelize.Area
	case "pie":
		return excelize.Pie
	case "scatter":
		return excelize.Scatter
	default:
		return excelize.Col
	}
}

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
		if i, err := val.Int64(); err == nil {
			_ = f.SetCellStyle(sheet, cell, cell, styles.integer)
			return f.SetCellInt(sheet, cell, i)
		}
		if fl, err := val.Float64(); err == nil && !math.IsNaN(fl) && !math.IsInf(fl, 0) {
			_ = f.SetCellStyle(sheet, cell, cell, styles.number)
			return f.SetCellFloat(sheet, cell, fl, -1, 64)
		}
		return f.SetCellStr(sheet, cell, val.String())
	case time.Time:
		if ct == TypeTimestamp {
			_ = f.SetCellStyle(sheet, cell, cell, styles.timestamp)
		} else {
			_ = f.SetCellStyle(sheet, cell, cell, styles.date)
		}
		return f.SetCellValue(sheet, cell, val)
	default:
		// Always serialize unknown/complex values via SetCellStr to prevent
		// formula injection (XLS-02).
		return f.SetCellStr(sheet, cell, fmt.Sprint(val))
	}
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
			if hasTime {
				_ = f.SetCellStyle(sheet, cell, cell, styles.timestamp)
			} else {
				_ = f.SetCellStyle(sheet, cell, cell, styles.date)
			}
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
		st := styles.date
		if ct == TypeTimestamp {
			st = styles.timestamp
		}
		return excelize.Cell{StyleID: st, Value: val}
	case string:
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
	default:
		return excelize.Cell{Value: fmt.Sprint(val)}
	}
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
			cw := float64(utf8.RuneCountInString(cols[i].Name)) + 4
			if cw > w {
				w = cw
			}
		}
		for r := 0; r < len(rows) && r < 200; r++ {
			if i >= len(rows[r]) || rows[r][i] == nil {
				continue
			}
			cw := float64(utf8.RuneCountInString(fmt.Sprint(rows[r][i]))) + 3
			if cw > w {
				w = cw
			}
		}
		if w > maxColWidth {
			w = maxColWidth
		}
		widths[i] = w
	}
	return widths
}

func sanitizeSheetName(raw string, index int, used map[string]int) string {
	name := strings.TrimSpace(raw)
	replacer := strings.NewReplacer(":", "-", "\\", "-", "/", "-", "?", "", "*", "", "[", "(", "]", ")")
	name = replacer.Replace(name)
	if name == "" {
		name = fmt.Sprintf("Sheet%d", index)
	}
	runes := []rune(name)
	if len(runes) > 31 {
		name = string(runes[:31])
	}
	base := name
	for {
		key := strings.ToLower(name)
		if _, exists := used[key]; !exists {
			used[key] = 1
			return name
		}
		used[strings.ToLower(base)]++
		suffix := fmt.Sprintf(" (%d)", used[strings.ToLower(base)])
		br := []rune(base)
		maxBase := 31 - utf8.RuneCountInString(suffix)
		if len(br) > maxBase {
			br = br[:maxBase]
		}
		name = string(br) + suffix
	}
}
