// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Package xlsx reads, edits, and writes Excel (.xlsx) workbooks using
// github.com/xuri/excelize/v2 (XLS-01..XLS-03, TAB-07).
package xlsx

import (
	"bytes"
	"fmt"
	"io"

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
	widths := computeColWidths(s.Columns, s.Rows)
	if len(s.Rows) > streamRowThreshold && len(s.Charts) == 0 {
		if err := writeSheetStream(f, sheetName, s, widths, styles); err != nil {
			return err
		}
	} else if err := writeSheetCells(f, sheetName, s, widths, styles); err != nil {
		return err
	}
	applySheetViewOptions(f, sheetName, s)
	if len(s.Charts) > 0 {
		return attachCharts(f, sheetName, s)
	}
	return nil
}

func sheetDataStartRow(cols []Column) int {
	if len(cols) > 0 {
		return 2
	}
	return 1
}

func columnTypeAt(cols []Column, idx int) ColumnType {
	if idx < len(cols) {
		return cols[idx].Type
	}
	return ""
}

func writeSheetStream(f *excelize.File, sheetName string, s Sheet, widths []float64, styles workbookStyles) error {
	sw, err := f.NewStreamWriter(sheetName)
	if err != nil {
		return err
	}
	for i, w := range widths {
		_ = sw.SetColWidth(i+1, i+1, w)
	}
	if err := writeStreamHeader(sw, s.Columns, styles); err != nil {
		return err
	}
	startRow := sheetDataStartRow(s.Columns)
	for rIdx, row := range s.Rows {
		cell, err := excelize.CoordinatesToCellName(1, startRow+rIdx)
		if err != nil {
			return err
		}
		if err := sw.SetRow(cell, buildStreamRow(row, s.Columns, styles)); err != nil {
			return err
		}
	}
	return sw.Flush()
}

func writeStreamHeader(sw *excelize.StreamWriter, cols []Column, styles workbookStyles) error {
	if len(cols) == 0 {
		return nil
	}
	hdr := make([]any, len(cols))
	for i, c := range cols {
		hdr[i] = excelize.Cell{StyleID: styles.header, Value: c.Name}
	}
	return sw.SetRow("A1", hdr)
}

func buildStreamRow(row []any, cols []Column, styles workbookStyles) []any {
	vals := make([]any, len(row))
	for cIdx, v := range row {
		vals[cIdx] = toStreamCell(v, columnTypeAt(cols, cIdx), styles)
	}
	return vals
}

func writeSheetCells(f *excelize.File, sheetName string, s Sheet, widths []float64, styles workbookStyles) error {
	for i, w := range widths {
		if colName, err := excelize.ColumnNumberToName(i + 1); err == nil {
			_ = f.SetColWidth(sheetName, colName, colName, w)
		}
	}
	if err := writeSheetHeader(f, sheetName, s.Columns, styles); err != nil {
		return err
	}
	startRow := sheetDataStartRow(s.Columns)
	for rIdx, row := range s.Rows {
		if err := writeSheetRow(f, sheetName, startRow+rIdx, row, s.Columns, styles); err != nil {
			return err
		}
	}
	return nil
}

func writeSheetHeader(f *excelize.File, sheetName string, cols []Column, styles workbookStyles) error {
	for cIdx, col := range cols {
		cell, err := excelize.CoordinatesToCellName(cIdx+1, 1)
		if err != nil {
			return err
		}
		if err := f.SetCellStr(sheetName, cell, col.Name); err != nil {
			return err
		}
		_ = f.SetCellStyle(sheetName, cell, cell, styles.header)
	}
	return nil
}

func writeSheetRow(f *excelize.File, sheetName string, excelRow int, row []any, cols []Column, styles workbookStyles) error {
	for cIdx, v := range row {
		cell, err := excelize.CoordinatesToCellName(cIdx+1, excelRow)
		if err != nil {
			return err
		}
		if err := writeTypedCell(f, sheetName, cell, v, columnTypeAt(cols, cIdx), styles); err != nil {
			return err
		}
	}
	return nil
}

func applySheetViewOptions(f *excelize.File, sheetName string, s Sheet) {
	if s.FreezeHeader && len(s.Columns) > 0 {
		_ = f.SetPanes(sheetName, &excelize.Panes{
			Freeze:      true,
			YSplit:      1,
			TopLeftCell: "A2",
			ActivePane:  "bottomLeft",
		})
	}
	if s.AutoFilter && len(s.Columns) > 0 {
		if lastCol, err := excelize.ColumnNumberToName(len(s.Columns)); err == nil {
			lastRow := 1 + len(s.Rows)
			_ = f.AutoFilter(sheetName, fmt.Sprintf("A1:%s%d", lastCol, lastRow), nil)
		}
	}
}
