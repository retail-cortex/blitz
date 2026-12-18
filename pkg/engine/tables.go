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

package engine

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/table"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/xlsx"
)

// ErrNotTable is returned for a file the table viewer doesn't read.
var ErrNotTable = errors.New("not a table (CSV, TSV, XLSX, Parquet, or JSONL)")

// ErrBadTableFilter is returned for a column filter that can't be read.
var ErrBadTableFilter = table.ErrBadFilter

// TableQuery asks for a page of a table file's rows: those with Search in
// a cell and passing each column's filter, sorted by a column (SortColumn
// 1-based; 0: file order), from Offset, up to Limit (0: 100).
type TableQuery struct {
	Path       string
	Sheet      string
	Search     string
	Filters    map[int]string
	SortColumn int
	Desc       bool
	Offset     int
	Limit      int
}

// TableColumn is a table's column: its name, profile stats (kind, empty
// cells, distinct count, numeric range/sum/mean), and what a model said it
// holds (search.enrich), if it has.
type TableColumn struct {
	Name     string
	Kind     string
	Empty    int
	Distinct int
	Min, Max float64
	Sum      float64
	Mean     float64
	Intent   string
}

// TablePage is a page of a table: its columns, the rows asked for (each
// with its number, 1-based), how many matched and how many there are.
// Sorted is false when a sort was asked for but too many rows matched.
type TablePage struct {
	Columns     []TableColumn
	Rows        []table.Row
	Matched     int
	Total       int
	Sorted      bool
	Latin1      bool
	Sheets      []string
	ActiveSheet string
	Version     string
	Editable    bool
}

// TableEditOp identifies an inline table mutation (TAB-07).
type TableEditOp = table.EditOp

const (
	// TableEditUpdateCell updates a cell at (Row, Col).
	TableEditUpdateCell = table.EditUpdateCell
	// TableEditInsertRow inserts a row at Row (or appends when Row < 1).
	TableEditInsertRow = table.EditInsertRow
	// TableEditDeleteRows deletes the 1-based data rows listed in Rows.
	TableEditDeleteRows = table.EditDeleteRows
	// TableEditAddColumn appends a new column header named Name.
	TableEditAddColumn = table.EditAddColumn
	// TableEditRenameColumn renames column Col to Name.
	TableEditRenameColumn = table.EditRenameColumn
	// TableEditFormatCells formats cells in an .xlsx sheet.
	TableEditFormatCells = table.EditFormatCells
)

// TableEdit is a single inline table mutation (TAB-07).
type TableEdit = table.Edit

// TableAggregateMeasure defines one aggregation measure (TAB-03).
type TableAggregateMeasure = table.AggregateMeasure

// TableAggregateResult holds grouped aggregation output (TAB-03).
type TableAggregateResult = table.AggregateResult

// EditTableQuery applies inline edits to a CSV/TSV or XLSX file with
// optimistic concurrency (TAB-07, TAB-08).
type EditTableQuery struct {
	Path    string
	Sheet   string
	Version string
	Edits   []TableEdit
}

// TableAggregateQuery computes grouped aggregations over any supported table
// file (TAB-03).
type TableAggregateQuery struct {
	Path       string
	Sheet      string
	Search     string
	Filters    map[int]string
	GroupBy    []int
	TimeBucket string
	Measures   []TableAggregateMeasure
	Limit      int
}

// ExportTableQuery exports a filtered/sorted view of a table file to .xlsx or
// .csv (XLS-04).
type ExportTableQuery struct {
	Path       string
	Sheet      string
	Search     string
	Filters    map[int]string
	SortColumn int
	Desc       bool
	Format     string // "xlsx" (default) or "csv"
	Output     string // optional workspace path; when empty, Data bytes are returned
	Overwrite  bool
	Chart      *xlsx.ChartSpec
}

// ExportTableResult returns either serialized export bytes or the written
// workspace path/version.
type ExportTableResult struct {
	Data    []byte
	Path    string
	Version string
}

// tableHead is how much of a text table is read to tell its format and
// profile its columns.
const (
	tableHead         = 256 << 10
	maxEditTableBytes = 50 << 20
	maxExportRows     = 250_000
)

type openedTable struct {
	src         table.RowSource
	format      table.Format
	sheets      []string
	activeSheet string
	editable    bool
}

func openTableSource(f *os.File, slash, sheet string) (*openedTable, error) {
	ext := strings.ToLower(path.Ext(slash))
	switch ext {
	case ".xlsx":
		it, err := xlsx.OpenSheet(f, sheet)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotTable, err)
		}
		return &openedTable{
			src:         it,
			sheets:      it.Sheets(),
			activeSheet: it.ActiveSheet(),
			editable:    true,
		}, nil

	case ".parquet":
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		ps, err := table.NewParquetSource(f, st.Size())
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotTable, err)
		}
		return &openedTable{src: ps}, nil

	case ".jsonl", ".ndjson":
		js, err := table.NewJSONLSource(f)
		if err != nil {
			return nil, err
		}
		return &openedTable{src: js}, nil

	default:
		head := make([]byte, tableHead)
		n, err := io.ReadFull(f, head)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return nil, err
		}
		format, err := table.Sniff(slash, head[:n])
		if err != nil {
			return nil, fmt.Errorf("%w: %s isn't text", ErrNotTable, slash)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		cs, err := table.NewCSVSource(table.Reader(f, format))
		if err != nil {
			return nil, err
		}
		return &openedTable{src: cs, format: format, editable: true}, nil
	}
}

func computeFileVersionIfSmall(f *os.File) string {
	st, err := f.Stat()
	if err != nil || st.Size() > maxEditTableBytes {
		return ""
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, maxEditTableBytes+1))
	if err != nil || int64(len(data)) > maxEditTableBytes {
		return ""
	}
	return FileVersion(data)
}

// ReadTable reads a page of a table file (CSV, TSV, XLSX, Parquet, JSONL) in
// the workspace (TAB-01, TAB-02).
func (w *Workspace) ReadTable(ctx context.Context, q TableQuery) (TablePage, error) {
	rel, slash, _, readOnly, err := w.resolveUserPath(q.Path)
	if err != nil {
		return TablePage{}, err
	}
	if !table.IsTable(slash) {
		return TablePage{}, fmt.Errorf("%w: %s", ErrNotTable, slash)
	}
	f, err := w.files().UserOpen(rel)
	if err != nil {
		return TablePage{}, err
	}
	defer f.Close()

	// Pass 1: profile up to tableProfileRows.
	opened, err := openTableSource(f, slash, q.Sheet)
	if errors.Is(err, io.EOF) {
		return TablePage{Version: computeFileVersionIfSmall(f), Editable: !readOnly}, nil
	}
	if err != nil {
		return TablePage{}, err
	}
	profile, _, _ := table.ProfileSource(opened.src, tableProfileRows)
	_ = opened.src.Close()

	// Pass 2: rewind and read the requested page.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return TablePage{}, err
	}
	opened2, err := openTableSource(f, slash, q.Sheet)
	if errors.Is(err, io.EOF) {
		return TablePage{Latin1: opened.format.Latin1, Version: computeFileVersionIfSmall(f), Editable: opened.editable && !readOnly}, nil
	}
	if err != nil {
		return TablePage{}, err
	}
	defer opened2.src.Close()

	page, err := table.ReadSource(ctx, opened2.src, table.Query{
		Search: q.Search, Filters: q.Filters, Sort: q.SortColumn - 1, Desc: q.Desc, Offset: q.Offset, Limit: q.Limit,
	})
	if err != nil {
		return TablePage{}, err
	}

	var version string
	if opened2.editable && !readOnly {
		version = computeFileVersionIfSmall(f)
	}

	intents := map[string]string{}
	if st, release := w.acquireSearch(); st != nil {
		notes, err := st.index.Columns(ctx, "files", slash)
		release()
		if err == nil {
			for _, c := range notes {
				intents[c.Name] = c.Intent
			}
		}
	}

	out := TablePage{
		Rows:        page.Rows,
		Matched:     page.Matched,
		Total:       page.Total,
		Sorted:      page.Sorted,
		Latin1:      opened2.format.Latin1,
		Sheets:      opened2.sheets,
		ActiveSheet: opened2.activeSheet,
		Version:     version,
		Editable:    opened2.editable && !readOnly && version != "",
	}
	for i, name := range page.Columns {
		c := TableColumn{Name: name, Intent: intents[name]}
		if i < len(profile) {
			p := profile[i]
			c.Name, c.Kind, c.Empty, c.Distinct = p.Name, p.Kind, p.Empty, p.Distinct
			c.Min, c.Max, c.Sum, c.Mean = p.Min, p.Max, p.Sum, p.Mean
			c.Intent = intents[p.Name]
		}
		out.Columns = append(out.Columns, c)
	}
	return out, nil
}

// EditTable applies a batch of inline edits to a CSV/TSV or XLSX file in the
// workspace with optimistic version checking and atomic writes (TAB-07, TAB-08).
func (w *Workspace) EditTable(ctx context.Context, q EditTableQuery) (string, error) {
	rel, slash, _, readOnly, err := w.resolveUserPath(q.Path)
	if err != nil {
		return "", err
	}
	if readOnly {
		return "", fmt.Errorf("%w: %s", tools.ErrReadOnlyPath, slash)
	}
	ext := strings.ToLower(path.Ext(slash))
	switch ext {
	case ".csv", ".tsv", ".tab", ".xlsx":
	default:
		return "", fmt.Errorf("%w: %s is not editable", ErrNotTable, slash)
	}

	cur, _, err := w.files().UserReadFile(rel, maxEditTableBytes)
	if err != nil {
		return "", err
	}
	now := FileVersion(cur)
	if q.Version != "" && now != q.Version {
		return "", &FileChangedError{Path: slash, Current: now}
	}

	var updated []byte
	if ext == ".xlsx" {
		xEdits := make([]xlsx.Edit, len(q.Edits))
		for i, e := range q.Edits {
			xEdits[i] = xlsx.Edit{
				Op:      xlsx.EditOp(e.Op),
				Row:     e.Row,
				Col:     e.Col,
				Value:   e.Value,
				Values:  e.Values,
				Rows:    e.Rows,
				Columns: e.Columns,
				Name:    e.Name,
			}
		}
		updated, err = xlsx.ApplyEdits(cur, q.Sheet, xEdits)
	} else {
		head := cur
		if len(head) > tableHead {
			head = head[:tableHead]
		}
		format, serr := table.Sniff(slash, head)
		if serr != nil {
			return "", fmt.Errorf("%w: %s isn't text", ErrNotTable, slash)
		}
		updated, err = table.ApplyCSVEdits(bytes.NewReader(cur), format, q.Edits)
	}
	if err != nil {
		return "", err
	}

	err = w.files().UserWriteFile(ctx, rel, updated, func(current []byte, exists bool) error {
		if !exists {
			return &FileChangedError{Path: slash, Current: ""}
		}
		curVer := FileVersion(current)
		if curVer != now {
			return &FileChangedError{Path: slash, Current: curVer}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	w.userEdited(slash, "edited")
	return FileVersion(updated), nil
}

// AggregateTable runs a grouped aggregation over any supported table file
// (TAB-03).
func (w *Workspace) AggregateTable(ctx context.Context, q TableAggregateQuery) (table.AggregateResult, error) {
	rel, slash, _, _, err := w.resolveUserPath(q.Path)
	if err != nil {
		return table.AggregateResult{}, err
	}
	if !table.IsTable(slash) {
		return table.AggregateResult{}, fmt.Errorf("%w: %s", ErrNotTable, slash)
	}
	f, err := w.files().UserOpen(rel)
	if err != nil {
		return table.AggregateResult{}, err
	}
	defer f.Close()

	opened, err := openTableSource(f, slash, q.Sheet)
	if errors.Is(err, io.EOF) {
		return table.AggregateResult{}, nil
	}
	if err != nil {
		return table.AggregateResult{}, err
	}
	defer opened.src.Close()

	return table.Aggregate(ctx, opened.src, table.AggregateQuery{
		Search:     q.Search,
		Filters:    q.Filters,
		GroupBy:    q.GroupBy,
		TimeBucket: q.TimeBucket,
		Measures:   q.Measures,
		Limit:      q.Limit,
	})
}

// ExportTable exports a filtered/sorted view of a table file to .xlsx or .csv
// (XLS-04).
func (w *Workspace) ExportTable(ctx context.Context, q ExportTableQuery) (ExportTableResult, error) {
	rel, slash, _, _, err := w.resolveUserPath(q.Path)
	if err != nil {
		return ExportTableResult{}, err
	}
	if !table.IsTable(slash) {
		return ExportTableResult{}, fmt.Errorf("%w: %s", ErrNotTable, slash)
	}
	f, err := w.files().UserOpen(rel)
	if err != nil {
		return ExportTableResult{}, err
	}
	defer f.Close()

	opened, err := openTableSource(f, slash, q.Sheet)
	if err != nil {
		return ExportTableResult{}, err
	}
	profile, _, _ := table.ProfileSource(opened.src, tableProfileRows)
	_ = opened.src.Close()

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ExportTableResult{}, err
	}
	opened2, err := openTableSource(f, slash, q.Sheet)
	if err != nil {
		return ExportTableResult{}, err
	}
	defer opened2.src.Close()

	page, err := table.ReadSource(ctx, opened2.src, table.Query{
		Search:  q.Search,
		Filters: q.Filters,
		Sort:    q.SortColumn - 1,
		Desc:    q.Desc,
		Offset:  0,
		Limit:   maxExportRows,
		Export:  true,
	})
	if err != nil {
		return ExportTableResult{}, err
	}

	var outBytes []byte
	format := strings.ToLower(strings.TrimSpace(q.Format))
	if format == "" {
		format = "xlsx"
	}
	if format == "csv" {
		var buf bytes.Buffer
		cw := csv.NewWriter(&buf)
		if err := cw.Write(page.Columns); err != nil {
			return ExportTableResult{}, err
		}
		for _, r := range page.Rows {
			if err := cw.Write(r.Cells); err != nil {
				return ExportTableResult{}, err
			}
		}
		cw.Flush()
		if err := cw.Error(); err != nil {
			return ExportTableResult{}, err
		}
		outBytes = buf.Bytes()
	} else {
		cols := make([]xlsx.Column, len(page.Columns))
		for i, name := range page.Columns {
			ct := xlsx.TypeString
			if i < len(profile) {
				switch profile[i].Kind {
				case table.KindNumber:
					ct = xlsx.TypeNumber
				case table.KindDate:
					ct = xlsx.TypeDate
				}
			}
			cols[i] = xlsx.Column{Name: name, Type: ct}
		}
		rows := make([][]any, len(page.Rows))
		for i, r := range page.Rows {
			row := make([]any, len(r.Cells))
			for j, cell := range r.Cells {
				row[j] = cell
			}
			rows[i] = row
		}
		sheetName := opened2.activeSheet
		if sheetName == "" {
			sheetName = strings.TrimSuffix(path.Base(slash), path.Ext(slash))
		}
		sheet := xlsx.Sheet{
			Name:         sheetName,
			Columns:      cols,
			Rows:         rows,
			FreezeHeader: true,
			AutoFilter:   true,
		}
		if q.Chart != nil {
			sheet.Charts = []xlsx.ChartSpec{*q.Chart}
		}
		outBytes, err = xlsx.Render(xlsx.Workbook{Sheets: []xlsx.Sheet{sheet}})
		if err != nil {
			return ExportTableResult{}, err
		}
	}

	if q.Output == "" {
		return ExportTableResult{Data: outBytes}, nil
	}

	outRel, outSlash, _, outRO, err := w.resolveUserPath(q.Output)
	if err != nil {
		return ExportTableResult{}, err
	}
	if outRO {
		return ExportTableResult{}, fmt.Errorf("%w: %s", tools.ErrReadOnlyPath, outSlash)
	}
	created := false
	err = w.files().UserWriteFile(ctx, outRel, outBytes, func(_ []byte, exists bool) error {
		if exists && !q.Overwrite {
			return fs.ErrExist
		}
		created = !exists
		return nil
	})
	if err != nil {
		return ExportTableResult{}, err
	}
	w.userEdited(outSlash, map[bool]string{true: "created", false: "edited"}[created])
	return ExportTableResult{
		Path:    outSlash,
		Version: FileVersion(outBytes),
	}, nil
}
