// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package xlsx

import (
	"fmt"
	"io"

	"github.com/xuri/excelize/v2"
)

// Zip-bomb decompression caps applied when opening untrusted .xlsx files.
const (
	MaxUnzipSize    int64 = 100 << 20 // 100 MiB
	MaxUnzipXMLSize int64 = 32 << 20  // 32 MiB
)

func openOptions() excelize.Options {
	return excelize.Options{
		UnzipSizeLimit:    MaxUnzipSize,
		UnzipXMLSizeLimit: MaxUnzipXMLSize,
	}
}

// RowIterator streams rows from one worksheet of an .xlsx workbook (XLS-01).
type RowIterator struct {
	file         *excelize.File
	rows         *excelize.Rows
	sheets       []string
	activeSheet  string
	columns      []string
	rowNum       int
	lastFormulas []string
	lastFormats  []string
	styleCache   map[int]string
}

// OpenSheet opens an .xlsx stream on r and positions a RowIterator on sheet
// (or the first sheet if sheet is empty).
func OpenSheet(r io.Reader, sheet string) (*RowIterator, error) {
	f, err := excelize.OpenReader(r, openOptions())
	if err != nil {
		return nil, fmt.Errorf("open xlsx: %w", err)
	}
	sheets := f.GetSheetList()
	if len(sheets) == 0 {
		_ = f.Close()
		return nil, fmt.Errorf("xlsx workbook has no sheets")
	}
	target := sheet
	if target == "" {
		target = sheets[0]
	} else {
		found := false
		for _, s := range sheets {
			if s == target {
				found = true
				break
			}
		}
		if !found {
			_ = f.Close()
			return nil, fmt.Errorf("sheet %q not found", target)
		}
	}
	rows, err := f.Rows(target)
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("read sheet %q: %w", target, err)
	}
	var cols []string
	rowNum := 0
	if rows.Next() {
		rowNum = 1
		cols, err = rows.Columns()
		if err != nil {
			_ = rows.Close()
			_ = f.Close()
			return nil, fmt.Errorf("read header row: %w", err)
		}
	}
	return &RowIterator{
		file:        f,
		rows:        rows,
		sheets:      sheets,
		activeSheet: target,
		columns:     cols,
		rowNum:      rowNum,
		styleCache:  map[int]string{},
	}, nil
}

// Sheets returns all sheet names in workbook order.
func (it *RowIterator) Sheets() []string { return it.sheets }

// ActiveSheet returns the name of the sheet being iterated.
func (it *RowIterator) ActiveSheet() string { return it.activeSheet }

// Columns returns the header row cells.
func (it *RowIterator) Columns() []string { return it.columns }

// RowFormulas returns the "=" prefixed formulas for the row most recently
// returned by Next, or nil when that row contains no formula cells.
func (it *RowIterator) RowFormulas() []string { return it.lastFormulas }

// RowFormats returns the JSON-encoded CellFormat values for the row most
// recently returned by Next, or nil when all cells have default styling.
func (it *RowIterator) RowFormats() []string { return it.lastFormats }

// Next returns the next data row or io.EOF when finished.
func (it *RowIterator) Next() ([]string, error) {
	if !it.rows.Next() {
		it.lastFormulas = nil
		it.lastFormats = nil
		if err := it.rows.Error(); err != nil {
			return nil, err
		}
		return nil, io.EOF
	}
	it.rowNum++
	row, err := it.rows.Columns()
	if err != nil {
		it.lastFormulas = nil
		it.lastFormats = nil
		return nil, err
	}
	row, it.lastFormulas, it.lastFormats = it.enrichRow(row)
	return row, nil
}

func (it *RowIterator) enrichRow(row []string) ([]string, []string, []string) {
	nCols := max(len(row), len(it.columns))
	var formulas []string
	var formats []string
	for c := range nCols {
		cell, cerr := excelize.CoordinatesToCellName(c+1, it.rowNum)
		if cerr != nil {
			continue
		}
		if formula, val, ok := it.readCellFormula(cell); ok {
			if formulas == nil {
				formulas = make([]string, nCols)
			}
			formulas[c] = formula
			for len(row) <= c {
				row = append(row, "")
			}
			row[c] = val
		}
		if encoded := it.readCellFormat(cell); encoded != "" {
			if formats == nil {
				formats = make([]string, nCols)
			}
			formats[c] = encoded
		}
	}
	return row, formulas, formats
}

func (it *RowIterator) readCellFormula(cell string) (string, string, bool) {
	formula, err := it.file.GetCellFormula(it.activeSheet, cell)
	if err != nil || formula == "" {
		return "", "", false
	}
	val, err := it.file.CalcCellValue(it.activeSheet, cell)
	if err != nil {
		val = "#ERR"
	}
	return "=" + formula, val, true
}

func (it *RowIterator) readCellFormat(cell string) string {
	sid, err := it.file.GetCellStyle(it.activeSheet, cell)
	if err != nil || sid <= 0 {
		return ""
	}
	if encoded, cached := it.styleCache[sid]; cached {
		return encoded
	}
	var encoded string
	if st, err := it.file.GetStyle(sid); err == nil {
		encoded = encodeCellFormat(formatFromStyle(st))
	}
	it.styleCache[sid] = encoded
	return encoded
}

// Close releases the underlying excelize reader.
func (it *RowIterator) Close() error {
	var err error
	if it.rows != nil {
		err = it.rows.Close()
	}
	if it.file != nil {
		if cerr := it.file.Close(); err == nil {
			err = cerr
		}
	}
	return err
}
