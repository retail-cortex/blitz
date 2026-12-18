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

package tools

import (
	"cmp"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/retail-cortex/blitz/pkg/engine/table"
	"github.com/retail-cortex/blitz/pkg/xlsx"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// ExportXlsxColumn describes a column for inline structured Excel exports.
type ExportXlsxColumn struct {
	Name string `json:"name" jsonschema:"Column header name"`
	Type string `json:"type,omitempty" jsonschema:"Optional column type: string, integer, number, boolean, date, timestamp"`
}

// ExportXlsxChart describes a native Excel chart attached to an exported sheet.
type ExportXlsxChart struct {
	Type          string `json:"type" jsonschema:"Chart type: col, bar, line, area, pie, or scatter"`
	Title         string `json:"title,omitempty" jsonschema:"Chart title"`
	CategoriesCol int    `json:"categories_col" jsonschema:"0-based column index for categories/X-axis"`
	SeriesCols    []int  `json:"series_cols" jsonschema:"0-based column indices for numeric series"`
}

// ExportXlsxSheet describes one worksheet for inline structured Excel exports.
type ExportXlsxSheet struct {
	Name    string             `json:"name" jsonschema:"Worksheet tab name"`
	Columns []ExportXlsxColumn `json:"columns" jsonschema:"Ordered column definitions"`
	Rows    [][]any            `json:"rows" jsonschema:"Row values in column order"`
	Charts  []ExportXlsxChart  `json:"charts,omitempty" jsonschema:"Optional native Excel charts"`
}

// ExportXlsxInput defines arguments for export_xlsx (XLS-05).
type ExportXlsxInput struct {
	Path      string            `json:"path,omitempty" jsonschema:"Existing CSV, TSV, Parquet, JSONL, or Markdown file to export to .xlsx"`
	Markdown  string            `json:"markdown,omitempty" jsonschema:"Markdown containing GFM tables to export into sheets; requires output"`
	Sheets    []ExportXlsxSheet `json:"sheets,omitempty" jsonschema:"Structured worksheets to write directly to .xlsx; requires output"`
	Title     string            `json:"title,omitempty" jsonschema:"Optional workbook title property"`
	Output    string            `json:"output,omitempty" jsonschema:"Destination .xlsx path (required with markdown or sheets)"`
	Overwrite bool              `json:"overwrite,omitempty" jsonschema:"Replace the workbook if it already exists"`
}

// ExportXlsxOutputPath is where export_xlsx writes: output, or path with
// its extension replaced by .xlsx ("" with neither).
func ExportXlsxOutputPath(p, output string) string { return exportOutputPath(p, output, ".xlsx") }

// NewExportXlsxTool creates an approval-gated tool that writes typed,
// multi-sheet Excel (.xlsx) workbooks from workspace tables, Markdown tables,
// or structured sheet data (XLS-05).
func NewExportXlsxTool(ws *Workspace, hooks *Hooks) (tool.Tool, error) {
	return functiontool.New(
		functiontool.Config{
			Name: "export_xlsx",
			Description: "Create an Excel (.xlsx) workbook with typed columns, frozen headers, auto-filters, and optional native Excel charts. " +
				"Pass path (a .csv, .tsv, .parquet, .jsonl, or .md file), OR markdown with GFM tables, OR structured sheets (with output).",
		},
		func(ctx agent.Context, input ExportXlsxInput) (ExportOutput, error) {
			fail := func(msg string) (ExportOutput, error) {
				return ExportOutput{Path: input.Path, Error: msg}, nil
			}
			sources := 0
			if input.Path != "" {
				sources++
			}
			if input.Markdown != "" {
				sources++
			}
			if len(input.Sheets) > 0 {
				sources++
			}
			if sources == 0 {
				return fail("give path, markdown, or sheets")
			}
			if sources > 1 {
				return fail("give only one of path, markdown, or sheets")
			}
			if input.Path == "" && input.Output == "" {
				return fail("output is required with markdown or sheets")
			}

			out := ExportXlsxOutputPath(input.Path, input.Output)
			if !strings.EqualFold(path.Ext(out), ".xlsx") {
				return fail("output must end in .xlsx")
			}
			rel, err := ws.WritablePath(out)
			if err != nil {
				return fail(err.Error())
			}

			var wb xlsx.Workbook
			var srcRel string
			switch {
			case len(input.Sheets) > 0:
				wb.Title = input.Title
				for _, s := range input.Sheets {
					cols := make([]xlsx.Column, len(s.Columns))
					for i, c := range s.Columns {
						cols[i] = xlsx.Column{Name: c.Name, Type: xlsx.ColumnType(c.Type)}
					}
					charts := make([]xlsx.ChartSpec, len(s.Charts))
					for i, ch := range s.Charts {
						charts[i] = xlsx.ChartSpec{
							Type:          ch.Type,
							Title:         ch.Title,
							CategoriesCol: ch.CategoriesCol,
							SeriesCols:    ch.SeriesCols,
						}
					}
					wb.Sheets = append(wb.Sheets, xlsx.Sheet{
						Name:         s.Name,
						Columns:      cols,
						Rows:         s.Rows,
						FreezeHeader: true,
						AutoFilter:   true,
						Charts:       charts,
					})
				}

			case input.Markdown != "":
				wb, err = xlsx.FromMarkdown([]byte(input.Markdown))
				if err != nil {
					return fail(fmt.Sprintf("parse markdown tables: %v", err))
				}
				if len(wb.Sheets) == 0 {
					return fail("no Markdown tables found")
				}
				wb.Title = input.Title

			case input.Path != "":
				srcRel, err = ws.Rel(input.Path)
				if err != nil {
					return fail(err.Error())
				}
				wb, err = buildWorkbookFromFile(ws, srcRel)
				if err != nil {
					return fail(err.Error())
				}
				if input.Title != "" {
					wb.Title = input.Title
				}
			}

			doc, err := xlsx.Render(wb)
			if err != nil {
				return fail(fmt.Sprintf("render xlsx: %v", err))
			}

			unlock, err := ws.lockPaths(ctx, rel)
			if err != nil {
				return fail(err.Error())
			}
			defer unlock()

			verb := "Create"
			info, statErr := ws.Stat(rel)
			existed := statErr == nil
			if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
				return fail(fmt.Sprintf("failed to check %s: %v", rel, statErr))
			}
			var existing []byte
			var readErr error
			if existed {
				if !input.Overwrite {
					return fail(fmt.Sprintf("file '%s' already exists; set overwrite=true to replace it", out))
				}
				verb = "Overwrite"
				existing, readErr = ws.ReadFile(rel)
			}
			from := ""
			if srcRel != "" {
				from = " from " + srcRel
			}
			detail := fmt.Sprintf("%s %s%s (%d sheets, %s)", verb, rel, from, len(wb.Sheets), humanSize(len(doc)))
			if err := hooks.Approve(ctx, writeApproval(ws, "export_xlsx", detail, "", rel)); err != nil {
				return fail(err.Error())
			}
			if existed {
				if readErr == nil {
					err = ws.unchanged(rel, existed, existing)
				} else if now, serr := ws.Stat(rel); serr != nil || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
					err = fmt.Errorf("%s %w", rel, errChangedDuringApproval)
				}
				if err != nil {
					return fail(err.Error())
				}
				err = ws.WriteFileAtomic(ctx, rel, doc)
			} else {
				err = ws.CreateExclusive(ctx, rel, doc)
				if errors.Is(err, fs.ErrExist) {
					return fail(fmt.Sprintf("file '%s' already exists; set overwrite=true to replace it", out))
				}
			}
			if err != nil {
				return fail(fmt.Sprintf("failed to write file: %v", err))
			}
			return ExportOutput{Path: cmp.Or(input.Path, rel), Output: rel, Bytes: len(doc), Success: true}, nil
		},
	)
}

func buildWorkbookFromFile(ws *Workspace, rel string) (xlsx.Workbook, error) {
	ext := strings.ToLower(path.Ext(rel))
	if isMarkdownPath(rel) {
		data, err := ws.ReadFile(rel)
		if err != nil {
			return xlsx.Workbook{}, fmt.Errorf("failed to read %s: %w", rel, err)
		}
		wb, err := xlsx.FromMarkdown(data)
		if err != nil {
			return xlsx.Workbook{}, err
		}
		if len(wb.Sheets) == 0 {
			return xlsx.Workbook{}, fmt.Errorf("no Markdown tables found in %s", rel)
		}
		return wb, nil
	}
	if !table.IsTable(rel) || ext == ".xlsx" {
		return xlsx.Workbook{}, fmt.Errorf("unsupported source format %q (expected .csv, .tsv, .parquet, .jsonl, or .md)", ext)
	}
	f, err := ws.Open(rel)
	if err != nil {
		return xlsx.Workbook{}, err
	}
	defer f.Close()

	src, err := openAgentTableSource(f, rel, "")
	if err != nil {
		return xlsx.Workbook{}, err
	}
	defer src.Close()

	var rows [][]string
	for len(rows) < table.MaxExportRows {
		r, err := src.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return xlsx.Workbook{}, err
		}
		rows = append(rows, r)
	}
	sheetName := strings.TrimSuffix(path.Base(rel), ext)
	return xlsx.FromStrings(sheetName, src.Columns(), nil, rows), nil
}

func openAgentTableSource(f *os.File, rel, sheet string) (table.RowSource, error) {
	ext := strings.ToLower(path.Ext(rel))
	switch ext {
	case ".xlsx":
		return xlsx.OpenSheet(f, sheet)
	case ".parquet":
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		return table.NewParquetSource(f, st.Size())
	case ".jsonl", ".ndjson":
		return table.NewJSONLSource(f)
	default:
		head := make([]byte, 64<<10)
		n, err := io.ReadFull(f, head)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return nil, err
		}
		format, err := table.Sniff(rel, head[:n])
		if err != nil {
			return nil, err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		return table.NewCSVSource(table.Reader(f, format))
	}
}

// ensure csv import is used when needed in sibling files
var _ = csv.ErrFieldCount
