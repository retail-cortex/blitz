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
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/table"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/xlsx"
)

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

	outBytes, err := renderExportBytes(q, slash, opened2.activeSheet, profile, page)
	if err != nil {
		return ExportTableResult{}, err
	}
	if q.Output == "" {
		return ExportTableResult{Data: outBytes}, nil
	}
	return w.writeExportOutput(ctx, q.Output, q.Overwrite, outBytes)
}

func renderExportBytes(q ExportTableQuery, slash, activeSheet string, profile []table.Column, page table.Page) ([]byte, error) {
	format := strings.ToLower(strings.TrimSpace(q.Format))
	if format == "csv" {
		return renderExportCSV(page)
	}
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
	sheetName := activeSheet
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
	return xlsx.Render(xlsx.Workbook{Sheets: []xlsx.Sheet{sheet}})
}

func renderExportCSV(page table.Page) ([]byte, error) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(page.Columns); err != nil {
		return nil, err
	}
	for _, r := range page.Rows {
		if err := cw.Write(r.Cells); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (w *Workspace) writeExportOutput(ctx context.Context, output string, overwrite bool, outBytes []byte) (ExportTableResult, error) {
	outRel, outSlash, _, outRO, err := w.resolveUserPath(output)
	if err != nil {
		return ExportTableResult{}, err
	}
	if outRO {
		return ExportTableResult{}, fmt.Errorf("%w: %s", tools.ErrReadOnlyPath, outSlash)
	}
	created := false
	err = w.files().UserWriteFile(ctx, outRel, outBytes, func(_ []byte, exists bool) error {
		if exists && !overwrite {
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
