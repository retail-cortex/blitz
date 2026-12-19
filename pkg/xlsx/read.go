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
	nCols := max(len(row), len(it.columns))
	var formulas []string
	var formats []string
	for c := range nCols {
		cell, cerr := excelize.CoordinatesToCellName(c+1, it.rowNum)
		if cerr != nil {
			continue
		}
		if formula, ferr := it.file.GetCellFormula(it.activeSheet, cell); ferr == nil && formula != "" {
			if formulas == nil {
				formulas = make([]string, nCols)
			}
			formulas[c] = "=" + formula
			val, cerr := it.file.CalcCellValue(it.activeSheet, cell)
			if cerr != nil {
				val = "#ERR"
			}
			for len(row) <= c {
				row = append(row, "")
			}
			row[c] = val
		}
		if sid, serr := it.file.GetCellStyle(it.activeSheet, cell); serr == nil && sid > 0 {
			encoded, cached := it.styleCache[sid]
			if !cached {
				if st, gerr := it.file.GetStyle(sid); gerr == nil {
					encoded = encodeCellFormat(formatFromStyle(st))
				}
				it.styleCache[sid] = encoded
			}
			if encoded != "" {
				if formats == nil {
					formats = make([]string, nCols)
				}
				formats[c] = encoded
			}
		}
	}
	it.lastFormulas = formulas
	it.lastFormats = formats
	return row, nil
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
