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
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow/go/v15/arrow"
	"github.com/apache/arrow/go/v15/arrow/array"
	"github.com/apache/arrow/go/v15/arrow/memory"
	"github.com/apache/arrow/go/v15/parquet/pqarrow"
	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/xlsx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportXlsxAndInspectTable(t *testing.T) {
	// Implements: XLS-05
	ws, dir := newTestWorkspace(t)
	writeFile(t, filepath.Join(dir, "sales.csv"), "region,amount\nNorth,10\nNorth,20\nSouth,30\n")
	writeFile(t, filepath.Join(dir, "report.md"), "# Q1\n\n| Item | Qty |\n| --- | --- |\n| Pen | 5 |\n")

	expTool := toolOf(t)(NewExportXlsxTool(ws, allowAll()))
	inspTool := toolOf(t)(NewInspectTableTool(ws))

	// Export from CSV path.
	out := runTool(t, expTool, map[string]any{"path": "sales.csv"})
	require.Empty(t, errOf(out))
	assert.Equal(t, "sales.xlsx", out["output"])

	// Export from inline sheets with chart.
	out2 := runTool(t, expTool, map[string]any{
		"output": "summary.xlsx",
		"sheets": []any{map[string]any{
			"name":    "Summary",
			"columns": []any{map[string]any{"name": "Region", "type": "string"}, map[string]any{"name": "Total", "type": "integer"}},
			"rows":    []any{[]any{"North", 30}, []any{"South", 30}},
			"charts":  []any{map[string]any{"type": "col", "title": "Sales", "categories_col": 0, "series_cols": []any{1}}},
		}},
	})
	require.Empty(t, errOf(out2))
	assert.Equal(t, "summary.xlsx", out2["output"])

	// Export from Markdown file.
	out3 := runTool(t, expTool, map[string]any{"path": "report.md", "output": "report.xlsx"})
	require.Empty(t, errOf(out3))
	assert.Equal(t, "report.xlsx", out3["output"])

	// Inspect .xlsx sheet via inspect_table.
	insp := runTool(t, inspTool, map[string]any{"path": "summary.xlsx"})
	require.Empty(t, errOf(insp))
	assert.Equal(t, []any{"Summary"}, insp["sheets"])
	assert.EqualValues(t, 2, insp["total"])

	// Aggregate via inspect_table.
	agg := runTool(t, inspTool, map[string]any{
		"path":     "sales.csv",
		"group_by": []any{0},
		"measures": []any{map[string]any{"col": 1, "op": "sum"}},
	})
	require.Empty(t, errOf(agg))
	rows := agg["rows"].([]any)
	require.Len(t, rows, 2)
	assert.Equal(t, []any{"North", "30"}, rows[0])

	// Verify generated summary.xlsx is valid.
	raw, err := os.ReadFile(filepath.Join(dir, "summary.xlsx"))
	require.NoError(t, err)
	it, err := xlsx.OpenSheet(bytes.NewReader(raw), "Summary")
	require.NoError(t, err)
	defer func() { _ = it.Close() }()
	r1, err := it.Next()
	require.NoError(t, err)
	assert.Equal(t, "North", r1[0])
}

func TestExportXlsxApproval(t *testing.T) {
	ws, dir := newTestWorkspace(t)
	writeFile(t, filepath.Join(dir, "sales.csv"), "a,b\n1,2\n")
	h, reqs := approverHooks(false)
	out := runTool(t, toolOf(t)(NewExportXlsxTool(ws, h)), map[string]any{"path": "sales.csv"})
	assert.NotEmpty(t, errOf(out))
	require.Len(t, *reqs, 1)
	assert.Equal(t, "export_xlsx", (*reqs)[0].Tool)
	assert.Equal(t, api.ActionWrite, (*reqs)[0].Kind)
	assert.NoFileExists(t, filepath.Join(dir, "sales.xlsx"))
	assert.Equal(t, "a/b.xlsx", ExportXlsxOutputPath("a/b.csv", ""))
}

func writeToolsParquetFixture(t *testing.T, path string) {
	t.Helper()
	pool := memory.NewGoAllocator()
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "region", Type: arrow.BinaryTypes.String},
		{Name: "qty", Type: arrow.PrimitiveTypes.Int64},
		{Name: "day", Type: arrow.FixedWidthTypes.Date32},
	}, nil)
	rb := array.NewRecordBuilder(pool, schema)
	defer rb.Release()
	rb.Field(0).(*array.StringBuilder).AppendValues([]string{"North", "South"}, nil)
	rb.Field(1).(*array.Int64Builder).AppendValues([]int64{10, 25}, nil)
	d := arrow.Date32FromTime(time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC))
	rb.Field(2).(*array.Date32Builder).AppendValues([]arrow.Date32{d, d}, nil)
	rec := rb.NewRecord()
	defer rec.Release()

	var buf bytes.Buffer
	pw, err := pqarrow.NewFileWriter(schema, &buf, nil, pqarrow.DefaultWriterProps())
	require.NoError(t, err)
	require.NoError(t, pw.Write(rec))
	require.NoError(t, pw.Close())

	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, buf.Bytes(), 0o644))
}

func TestExportXlsxValidationAndFormats(t *testing.T) {
	ws, dir := newTestWorkspace(t)
	writeFile(t, filepath.Join(dir, "sales.csv"), "region,amount\nNorth,10\nSouth,20\n")
	writeFile(t, filepath.Join(dir, "events.jsonl"), "{\"region\":\"North\",\"amount\":10}\n{\"region\":\"South\",\"amount\":20}\n")
	writeFile(t, filepath.Join(dir, "notable.md"), "# Just text\n\nNo tables.\n")
	writeFile(t, filepath.Join(dir, "notes.txt"), "plain text")
	writeFile(t, filepath.Join(dir, "binary.csv"), "a,b\n\x00\x01,2\n")
	writeFile(t, filepath.Join(dir, "bad.parquet"), "not-parquet")
	writeFile(t, filepath.Join(dir, "existing.xlsx"), "already-here")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "folder.csv"), 0o755))
	writeToolsParquetFixture(t, filepath.Join(dir, "orders.parquet"))

	expTool := toolOf(t)(NewExportXlsxTool(ws, allowAll()))

	tests := []struct {
		name    string
		args    map[string]any
		wantOut string
		wantErr string
	}{
		{
			name:    "no source",
			args:    map[string]any{"output": "out.xlsx"},
			wantErr: "give path, markdown, or sheets",
		},
		{
			name:    "multiple sources",
			args:    map[string]any{"path": "sales.csv", "markdown": "| a |\n| - |\n| 1 |", "output": "out.xlsx"},
			wantErr: "give only one",
		},
		{
			name:    "markdown without output",
			args:    map[string]any{"markdown": "| a |\n| - |\n| 1 |"},
			wantErr: "output is required",
		},
		{
			name:    "sheets without output",
			args:    map[string]any{"sheets": []any{map[string]any{"name": "S", "columns": []any{map[string]any{"name": "A"}}, "rows": []any{}}}},
			wantErr: "output is required",
		},
		{
			name:    "output wrong extension",
			args:    map[string]any{"path": "sales.csv", "output": "out.csv"},
			wantErr: "must end in .xlsx",
		},
		{
			name:    "output outside workspace",
			args:    map[string]any{"path": "sales.csv", "output": "../out.xlsx"},
			wantErr: "outside",
		},
		{
			name:    "path outside workspace",
			args:    map[string]any{"path": "../sales.csv", "output": "out.xlsx"},
			wantErr: "outside",
		},
		{
			name:    "inline markdown success with title",
			args:    map[string]any{"markdown": "# Q1\n\n| A | B |\n| --- | --- |\n| x | 1 |\n", "output": "md_inline.xlsx", "title": "Q1 Report"},
			wantOut: "md_inline.xlsx",
		},
		{
			name:    "inline markdown no tables",
			args:    map[string]any{"markdown": "# Heading\n\nPlain text.", "output": "md_empty.xlsx"},
			wantErr: "no Markdown tables found",
		},
		{
			name:    "markdown file missing",
			args:    map[string]any{"path": "missing.md", "output": "missing_md.xlsx"},
			wantErr: "failed to read",
		},
		{
			name:    "markdown file no tables",
			args:    map[string]any{"path": "notable.md", "output": "notable.xlsx"},
			wantErr: "no Markdown tables found",
		},
		{
			name:    "unsupported txt format",
			args:    map[string]any{"path": "notes.txt", "output": "notes.xlsx"},
			wantErr: "unsupported source format",
		},
		{
			name:    "unsupported xlsx source",
			args:    map[string]any{"path": "existing.xlsx", "output": "copy.xlsx"},
			wantErr: "unsupported source format",
		},
		{
			name:    "missing csv source",
			args:    map[string]any{"path": "missing.csv", "output": "missing_csv.xlsx"},
			wantErr: "no such file",
		},
		{
			name:    "binary csv source",
			args:    map[string]any{"path": "binary.csv", "output": "binary.xlsx"},
			wantErr: "not text",
		},
		{
			name:    "directory named csv",
			args:    map[string]any{"path": "folder.csv", "output": "folder.xlsx"},
			wantErr: "directory",
		},
		{
			name:    "corrupt parquet source",
			args:    map[string]any{"path": "bad.parquet", "output": "bad_pq.xlsx"},
			wantErr: "parquet",
		},
		{
			name:    "valid parquet source with title",
			args:    map[string]any{"path": "orders.parquet", "output": "orders.xlsx", "title": "Orders"},
			wantOut: "orders.xlsx",
		},
		{
			name:    "valid jsonl source",
			args:    map[string]any{"path": "events.jsonl", "output": "events.xlsx"},
			wantOut: "events.xlsx",
		},
		{
			name:    "exists without overwrite",
			args:    map[string]any{"path": "sales.csv", "output": "existing.xlsx"},
			wantErr: "already exists",
		},
		{
			name:    "exists with overwrite",
			args:    map[string]any{"path": "sales.csv", "output": "existing.xlsx", "overwrite": true},
			wantOut: "existing.xlsx",
		},
		{
			name:    "stat error under file parent",
			args:    map[string]any{"path": "sales.csv", "output": "notes.txt/out.xlsx"},
			wantErr: "failed to check",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := runTool(t, expTool, tc.args)
			if tc.wantErr != "" {
				assert.Contains(t, strings.ToLower(errOf(out)), strings.ToLower(tc.wantErr))
				assert.Equal(t, false, out["success"])
				return
			}
			require.Empty(t, errOf(out))
			assert.Equal(t, tc.wantOut, out["output"])
			assert.Equal(t, true, out["success"])
			assert.FileExists(t, filepath.Join(dir, tc.wantOut))
		})
	}
}

func TestExportXlsxApprovalRacesAndWriteErrors(t *testing.T) {
	t.Run("lockPaths canceled context", func(t *testing.T) {
		ws, dir := newTestWorkspace(t)
		writeFile(t, filepath.Join(dir, "sales.csv"), "a,b\n1,2\n")
		unlock, err := ws.lockPaths(context.Background(), "locked.xlsx")
		require.NoError(t, err)
		defer unlock()

		cctx, cancel := context.WithCancel(context.Background())
		cancel()
		out := runToolCtx(t, cctx, toolOf(t)(NewExportXlsxTool(ws, allowAll())), map[string]any{
			"path":   "sales.csv",
			"output": "locked.xlsx",
		})
		assert.Contains(t, errOf(out), "canceled")
	})

	t.Run("changed during approval small file", func(t *testing.T) {
		ws, dir := newTestWorkspace(t)
		target := filepath.Join(dir, "out.xlsx")
		writeFile(t, target, "old")
		h := NewHooks(Policy{})
		h.SetApprover(func(context.Context, api.ApprovalRequest) (api.Decision, error) {
			writeFile(t, target, "concurrent-edit")
			return api.DecisionOnce, nil
		})
		out := runTool(t, toolOf(t)(NewExportXlsxTool(ws, h)), map[string]any{
			"markdown":  "| a |\n| - |\n| 1 |",
			"output":    "out.xlsx",
			"overwrite": true,
		})
		assert.Contains(t, errOf(out), "changed")
	})

	t.Run("changed during approval oversized file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "big.xlsx")
		writeFile(t, target, strings.Repeat("x", 200))
		ws, err := OpenWorkspace(WorkspaceOptions{Dir: dir, MaxFileSize: 100})
		require.NoError(t, err)
		t.Cleanup(func() { ws.Close() })

		h := NewHooks(Policy{})
		h.SetApprover(func(context.Context, api.ApprovalRequest) (api.Decision, error) {
			writeFile(t, target, strings.Repeat("y", 300))
			return api.DecisionOnce, nil
		})
		out := runTool(t, toolOf(t)(NewExportXlsxTool(ws, h)), map[string]any{
			"markdown":  "| a |\n| - |\n| 1 |",
			"output":    "big.xlsx",
			"overwrite": true,
		})
		assert.Contains(t, errOf(out), "changed")
	})

	t.Run("created during approval triggers ErrExist", func(t *testing.T) {
		ws, dir := newTestWorkspace(t)
		target := filepath.Join(dir, "raced.xlsx")
		h := NewHooks(Policy{})
		h.SetApprover(func(context.Context, api.ApprovalRequest) (api.Decision, error) {
			writeFile(t, target, "created-meanwhile")
			return api.DecisionOnce, nil
		})
		out := runTool(t, toolOf(t)(NewExportXlsxTool(ws, h)), map[string]any{
			"markdown": "| a |\n| - |\n| 1 |",
			"output":   "raced.xlsx",
		})
		assert.Contains(t, errOf(out), "already exists")
	})

	t.Run("write failure over existing directory", func(t *testing.T) {
		ws, dir := newTestWorkspace(t)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "dir.xlsx"), 0o755))
		out := runTool(t, toolOf(t)(NewExportXlsxTool(ws, allowAll())), map[string]any{
			"markdown":  "| a |\n| - |\n| 1 |",
			"output":    "dir.xlsx",
			"overwrite": true,
		})
		assert.Contains(t, errOf(out), "failed to write file")
	})
}

func TestInspectTableCases(t *testing.T) {
	ws, dir := newTestWorkspace(t)
	writeFile(t, filepath.Join(dir, "dated.csv"), "day,region,amount\n2026-01-05,North,10\n2026-01-20,North,20\n2026-02-01,South,30\n")
	writeFile(t, filepath.Join(dir, "empty.csv"), "")
	writeFile(t, filepath.Join(dir, "empty.jsonl"), "")
	writeFile(t, filepath.Join(dir, "events.jsonl"), "{\"region\":\"North\",\"amount\":10}\n{\"region\":\"South\",\"amount\":20}\n")
	writeFile(t, filepath.Join(dir, "binary.csv"), "a,b\n\x00\x01,2\n")
	writeFile(t, filepath.Join(dir, "bad.xlsx"), "not-a-zip")
	writeFile(t, filepath.Join(dir, "report.md"), "# Not a table\n")
	writeToolsParquetFixture(t, filepath.Join(dir, "orders.parquet"))

	// Create valid multi-sheet xlsx.
	xb, err := xlsx.Render(xlsx.Workbook{Sheets: []xlsx.Sheet{
		{Name: "S1", Columns: []xlsx.Column{{Name: "Region"}, {Name: "Amt", Type: xlsx.TypeInteger}}, Rows: [][]any{{"North", 10}, {"South", 30}}},
	}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "book.xlsx"), xb, 0o644))

	inspTool := toolOf(t)(NewInspectTableTool(ws))

	tests := []struct {
		name      string
		args      map[string]any
		wantErr   string
		wantTotal int
		wantMatch int
	}{
		{
			name:    "outside workspace",
			args:    map[string]any{"path": "../x.csv"},
			wantErr: "outside",
		},
		{
			name:    "unsupported format",
			args:    map[string]any{"path": "report.md"},
			wantErr: "not a supported table format",
		},
		{
			name:    "missing file",
			args:    map[string]any{"path": "missing.csv"},
			wantErr: "no such file",
		},
		{
			name:    "corrupt xlsx",
			args:    map[string]any{"path": "bad.xlsx"},
			wantErr: "zip",
		},
		{
			name:    "missing xlsx sheet",
			args:    map[string]any{"path": "book.xlsx", "sheet": "Nope"},
			wantErr: "Nope",
		},
		{
			name:      "empty csv returns empty output",
			args:      map[string]any{"path": "empty.csv"},
			wantTotal: 0,
			wantMatch: 0,
		},
		{
			name:      "empty jsonl returns empty output",
			args:      map[string]any{"path": "empty.jsonl"},
			wantTotal: 0,
			wantMatch: 0,
		},
		{
			name:    "binary csv fails",
			args:    map[string]any{"path": "binary.csv"},
			wantErr: "not text",
		},
		{
			name:      "parquet sample with clamped limit",
			args:      map[string]any{"path": "orders.parquet", "limit": 500},
			wantTotal: 2,
			wantMatch: 2,
		},
		{
			name:      "jsonl sample",
			args:      map[string]any{"path": "events.jsonl"},
			wantTotal: 2,
			wantMatch: 2,
		},
		{
			name:      "filter by numeric index string",
			args:      map[string]any{"path": "dated.csv", "filters": map[string]any{"2": ">15"}},
			wantTotal: 3,
			wantMatch: 2,
		},
		{
			name:      "filter by column name case-insensitive",
			args:      map[string]any{"path": "dated.csv", "filters": map[string]any{"AMOUNT": ">=20"}},
			wantTotal: 3,
			wantMatch: 2,
		},
		{
			name:    "unknown filter column",
			args:    map[string]any{"path": "dated.csv", "filters": map[string]any{"nope": ">5"}},
			wantErr: "unknown filter column",
		},
		{
			name:    "bad filter expr on sample read",
			args:    map[string]any{"path": "dated.csv", "filters": map[string]any{"amount": ">notanumber"}},
			wantErr: "filter",
		},
		{
			name: "bad filter expr on aggregate",
			args: map[string]any{
				"path":     "dated.csv",
				"filters":  map[string]any{"amount": ">notanumber"},
				"group_by": []any{1},
				"measures": []any{map[string]any{"col": 2, "op": "sum"}},
			},
			wantErr: "filter",
		},
		{
			name: "aggregate with time_bucket and search",
			args: map[string]any{
				"path":        "dated.csv",
				"search":      "North",
				"group_by":    []any{0, 1},
				"time_bucket": "month",
				"measures":    []any{map[string]any{"col": 2, "op": "sum"}},
			},
			wantTotal: 3,
			wantMatch: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := runTool(t, inspTool, tc.args)
			if tc.wantErr != "" {
				assert.Contains(t, strings.ToLower(errOf(out)), strings.ToLower(tc.wantErr))
				return
			}
			require.Empty(t, errOf(out))
			assert.EqualValues(t, tc.wantTotal, out["total"])
			assert.EqualValues(t, tc.wantMatch, out["matched"])
		})
	}
}
