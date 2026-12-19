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
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"

	"golang.org/x/text/encoding/charmap"
)

// EditOp identifies a targeted table mutation (TAB-07).
type EditOp string

const (
	// EditUpdateCell updates a single cell at (Row, Col).
	EditUpdateCell EditOp = "update_cell"
	// EditInsertRow inserts a row at 1-based Row (or appends when Row < 1).
	EditInsertRow EditOp = "insert_row"
	// EditDeleteRows removes the 1-based data rows listed in Rows.
	EditDeleteRows EditOp = "delete_rows"
	// EditAddColumn appends a new column header named Name.
	EditAddColumn EditOp = "add_column"
	// EditRenameColumn renames column Col's header to Name.
	EditRenameColumn EditOp = "rename_column"
	// EditFormatCells applies JSON cell formatting to (Rows x Columns).
	EditFormatCells EditOp = "format_cells"
)

// Edit describes one mutation to apply to a delimited table. Row is 1-based
// among data rows (excluding the header). Col is 0-based.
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

// ApplyCSVEdits applies a batch of edits to a CSV/TSV stream and returns the
// re-encoded bytes preserving delimiter and Latin-1/UTF-8 encoding (TAB-07).
func ApplyCSVEdits(r io.Reader, f Format, edits []Edit) ([]byte, error) {
	cr := Reader(r, f)
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("read header: %w", err)
	}
	var rows [][]string
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var pe *csv.ParseError
			if errors.As(err, &pe) {
				continue
			}
			return nil, err
		}
		rows = append(rows, rec)
	}

	for _, e := range edits {
		switch e.Op {
		case EditUpdateCell:
			if e.Row < 1 || e.Row > len(rows) || e.Col < 0 {
				return nil, fmt.Errorf("invalid cell coordinates (%d, %d)", e.Row, e.Col)
			}
			idx := e.Row - 1
			for len(rows[idx]) <= e.Col {
				rows[idx] = append(rows[idx], "")
			}
			rows[idx][e.Col] = e.Value

		case EditInsertRow:
			newRow := make([]string, len(header))
			copy(newRow, e.Values)
			if e.Row < 1 || e.Row > len(rows) {
				rows = append(rows, newRow)
			} else {
				idx := e.Row - 1
				rows = append(rows, nil)
				copy(rows[idx+1:], rows[idx:])
				rows[idx] = newRow
			}

		case EditDeleteRows:
			if len(e.Rows) == 0 {
				continue
			}
			sorted := append([]int(nil), e.Rows...)
			sort.Sort(sort.Reverse(sort.IntSlice(sorted)))
			prev := -1
			for _, rn := range sorted {
				if rn < 1 || rn > len(rows) || rn == prev {
					continue
				}
				prev = rn
				idx := rn - 1
				rows = append(rows[:idx], rows[idx+1:]...)
			}

		case EditAddColumn:
			if e.Name == "" {
				return nil, errors.New("column name is required")
			}
			header = append(header, e.Name)
			for i := range rows {
				rows[i] = append(rows[i], "")
			}

		case EditRenameColumn:
			if e.Col < 0 || e.Col >= len(header) || e.Name == "" {
				return nil, fmt.Errorf("invalid rename column (%d, %q)", e.Col, e.Name)
			}
			header[e.Col] = e.Name

		case EditFormatCells:
			return nil, errors.New("cell formatting is only supported for .xlsx workbooks")

		default:
			return nil, fmt.Errorf("unknown edit op %q", e.Op)
		}
	}

	var buf bytes.Buffer
	var out io.Writer = &buf
	if f.Latin1 {
		out = charmap.Windows1252.NewEncoder().Writer(&buf)
	}
	cw := csv.NewWriter(out)
	if f.Delimiter != 0 {
		cw.Comma = f.Delimiter
	}
	if err := cw.Write(header); err != nil {
		return nil, err
	}
	for _, row := range rows {
		if err := cw.Write(row); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
