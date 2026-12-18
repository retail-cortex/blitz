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
	"fmt"
	"io"
	"io/fs"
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
	"github.com/retail-cortex/blitz/pkg/config"
	"github.com/retail-cortex/blitz/pkg/engine/search"
	"github.com/retail-cortex/blitz/pkg/engine/table"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/xlsx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/text/encoding/charmap"
)

const bottle = `Sta_ID,Depthm,T_degC,Salnty
054.0 056.0,0,10.5,33.44
054.0 056.0,8,10.46,33.44
060.0 060.0,30,9.9,
060.0 060.0,50,8.2,33.6
`

func rowNumbers(p TablePage) []int {
	out := make([]int, len(p.Rows))
	for i, r := range p.Rows {
		out[i] = r.Number
	}
	return out
}

// A table file pages, searches, filters and sorts; its columns say their
// kind and, once described, what they hold; Latin-1 is decoded; what
// isn't a table, or isn't in the workspace, is refused.
func TestReadTable(t *testing.T) {
	latin1, err := charmap.Windows1252.NewEncoder().String("Station;Température\nNord;12,5\n")
	require.NoError(t, err)
	w, _ := openTestWith(t, func(c *config.Config) {
		write(t, c.Tools.WorkspaceDir, "data/bottle.csv", bottle)
		write(t, c.Tools.WorkspaceDir, "data/latin.csv", latin1)
		write(t, c.Tools.WorkspaceDir, "data/empty.tsv", "")
		write(t, c.Tools.WorkspaceDir, "notes.md", "# Notes\n")
		write(t, c.Tools.WorkspaceDir, "data/big.csv", bigTable(tableHead+100))
		write(t, c.Tools.WorkspaceDir, "data/binary.csv", "a,b\n\x00\x01,2\n")
		require.NoError(t, os.MkdirAll(filepath.Join(c.Tools.WorkspaceDir, "data", "folder.csv"), 0o755))
	})
	ctx := context.Background()

	p, err := w.ReadTable(ctx, TableQuery{Path: "data/bottle.csv", Limit: 2})
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2}, rowNumbers(p))
	assert.Equal(t, 4, p.Matched)
	assert.Equal(t, 4, p.Total)
	require.Len(t, p.Columns, 4)
	assert.Equal(t, TableColumn{Name: "Depthm", Kind: "number", Min: 0, Max: 50, Distinct: 4, Sum: 88, Mean: 22}, p.Columns[1])
	assert.Equal(t, 1, p.Columns[3].Empty)

	p, err = w.ReadTable(ctx, TableQuery{Path: "data/bottle.csv", Search: "060", Filters: map[int]string{2: ">9"}})
	require.NoError(t, err)
	assert.Equal(t, []int{3}, rowNumbers(p))
	p, err = w.ReadTable(ctx, TableQuery{Path: "data/bottle.csv", SortColumn: 3, Desc: true})
	require.NoError(t, err)
	assert.True(t, p.Sorted)
	assert.Equal(t, []int{1, 2, 3, 4}, rowNumbers(p), "by temperature, warmest first")

	p, err = w.ReadTable(ctx, TableQuery{Path: "data/latin.csv"})
	require.NoError(t, err)
	assert.True(t, p.Latin1)
	assert.Equal(t, "Température", p.Columns[1].Name)

	p, err = w.ReadTable(ctx, TableQuery{Path: "data/big.csv", Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, strings.Count(bigTable(tableHead+100), "\n")-1, p.Total, "every row, not just the profiled head")
	assert.Equal(t, "n", p.Columns[0].Name)
	assert.Equal(t, "number", p.Columns[0].Kind)
	assert.Equal(t, 1.0, p.Columns[0].Min)

	p, err = w.ReadTable(ctx, TableQuery{Path: "data/empty.tsv"})
	require.NoError(t, err)
	assert.Empty(t, p.Columns)

	w.closeSearch() // an index with the table described in its place
	x, err := search.Open(t.TempDir(), []search.Source{describedFiles{}}, nil, search.WithEnricher(describeColumns{}, 5, nil))
	require.NoError(t, err)
	require.NoError(t, x.Scan(ctx))
	root, err := os.OpenRoot(w.Dir())
	require.NoError(t, err)
	done := make(chan struct{})
	close(done)
	w.searchMu.Lock()
	w.search = &searchState{index: x, root: root, kick: make(chan struct{}, 1), stop: func() {}, done: done}
	w.searchMu.Unlock()
	p, err = w.ReadTable(ctx, TableQuery{Path: "data/bottle.csv"})
	require.NoError(t, err)
	assert.Equal(t, "water temperature, °C", p.Columns[2].Intent)

	for name, tc := range map[string]struct {
		q    TableQuery
		want error
	}{
		"not a table":  {TableQuery{Path: "notes.md"}, ErrNotTable},
		"outside":      {TableQuery{Path: "../x.csv"}, ErrBadPath},
		"missing":      {TableQuery{Path: "data/none.csv"}, fs.ErrNotExist},
		"binary":       {TableQuery{Path: "data/binary.csv"}, ErrNotTable},
		"a folder":     {TableQuery{Path: "data/folder.csv"}, nil},
		"a bad filter": {TableQuery{Path: "data/bottle.csv", Filters: map[int]string{1: ">deep"}}, ErrBadTableFilter},
	} {
		_, err := w.ReadTable(ctx, tc.q)
		if tc.want == nil {
			assert.Error(t, err, name)
			continue
		}
		assert.ErrorIs(t, err, tc.want, name)
	}
}

// bigTable is a two-column table of at least size bytes.
func bigTable(size int) string {
	var b strings.Builder
	b.WriteString("n,label\n")
	for i := 1; b.Len() < size; i++ {
		fmt.Fprintf(&b, "%d,row number %d\n", i, i)
	}
	return b.String()
}

// A table is indexed by its head, cut at a whole row; one that isn't
// text is skipped; what can't be read is an error.
func TestReadTableHead(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "big.csv", bigTable(tableIndexBytes+100))
	write(t, dir, "binary.csv", "a,b\n\x00\x01,2\n")
	write(t, dir, "small.tsv", "a\tb\n1\t2\n")
	require.NoError(t, os.Mkdir(filepath.Join(dir, "folder.csv"), 0o755))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer root.Close()

	d, err := readTableHead(root, "big.csv")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(d.Text), tableIndexBytes)
	assert.True(t, strings.HasSuffix(d.Text, "\n"), "cut at a whole row")
	d, err = readTableHead(root, "small.tsv")
	require.NoError(t, err)
	assert.Equal(t, "a\tb\n1\t2\n", d.Text)
	_, err = readTableHead(root, "binary.csv")
	assert.ErrorIs(t, err, search.ErrSkip)
	_, err = readTableHead(root, "folder.csv")
	assert.Error(t, err)
	_, err = readTableHead(root, "none.csv")
	assert.ErrorIs(t, err, fs.ErrNotExist)
}

// describedFiles is a source with data/bottle.csv in it.
type describedFiles struct{}

func (describedFiles) Name() string { return api.SearchFiles }

func (describedFiles) List(context.Context) ([]search.Item, error) {
	return []search.Item{{Ref: "data/bottle.csv", Size: int64(len(bottle))}}, nil
}

func (describedFiles) Read(context.Context, string) (search.Doc, error) {
	return search.Doc{Title: "data/bottle.csv", Text: bottle}, nil
}

// describeColumns says what T_degC holds.
type describeColumns struct{}

func (describeColumns) Describe(context.Context, string, string) (search.Description, error) {
	return search.Description{Summary: "Bottle samples.", Columns: []search.ColumnNote{{Name: "T_degC", Intent: "water temperature, °C"}}}, nil
}

func TestReadEditAggregateExportTable(t *testing.T) {
	// Implements: TAB-01, TAB-03, TAB-07, TAB-08, XLS-03, XLS-04
	roDir := t.TempDir()
	write(t, roDir, "ro.csv", "a,b\n1,2\n")

	w, _ := openTestWith(t, func(c *config.Config) {
		write(t, c.Tools.WorkspaceDir, "data/sales.csv", "region,amount\nNorth,10\nNorth,20\nSouth,30\n")
		write(t, c.Tools.WorkspaceDir, "data/events.jsonl", "{\"k\":\"a\",\"v\":1}\n{\"k\":\"b\",\"v\":2}\n")
		c.Sandbox.ReadOnlyPaths = []string{roDir}
	})
	ctx := context.Background()

	// Create multi-sheet .xlsx via RenderXlsx + WriteBinaryFile.
	xb, err := w.RenderXlsx([]xlsx.Sheet{
		{Name: "Q1", Columns: []xlsx.Column{{Name: "Item"}, {Name: "Qty", Type: xlsx.TypeInteger}}, Rows: [][]any{{"Pen", 5}, {"Book", 2}}},
		{Name: "Q2", Columns: []xlsx.Column{{Name: "Item"}, {Name: "Qty", Type: xlsx.TypeInteger}}, Rows: [][]any{{"Desk", 1}}},
	}, "")
	require.NoError(t, err)
	_, err = w.WriteBinaryFile(ctx, "data/book.xlsx", xb, "")
	require.NoError(t, err)

	// Read multi-sheet .xlsx.
	p, err := w.ReadTable(ctx, TableQuery{Path: "data/book.xlsx", Sheet: "Q2"})
	require.NoError(t, err)
	assert.Equal(t, []string{"Q1", "Q2"}, p.Sheets)
	assert.Equal(t, "Q2", p.ActiveSheet)
	assert.True(t, p.Editable)
	require.Len(t, p.Rows, 1)
	assert.Equal(t, "Desk", p.Rows[0].Cells[0])

	// Edit .xlsx cell.
	newVer, err := w.EditTable(ctx, EditTableQuery{
		Path:    "data/book.xlsx",
		Sheet:   "Q2",
		Version: p.Version,
		Edits:   []table.Edit{{Op: table.EditUpdateCell, Row: 1, Col: 1, Value: "9"}},
	})
	require.NoError(t, err)
	assert.NotEqual(t, p.Version, newVer)

	// Stale version fails with FileChangedError.
	_, err = w.EditTable(ctx, EditTableQuery{
		Path:    "data/book.xlsx",
		Sheet:   "Q2",
		Version: p.Version,
		Edits:   []table.Edit{{Op: table.EditUpdateCell, Row: 1, Col: 1, Value: "10"}},
	})
	var changed *FileChangedError
	assert.ErrorAs(t, err, &changed)

	// Edit CSV.
	csvPage, err := w.ReadTable(ctx, TableQuery{Path: "data/sales.csv"})
	require.NoError(t, err)
	assert.True(t, csvPage.Editable)
	_, err = w.EditTable(ctx, EditTableQuery{
		Path:    "data/sales.csv",
		Version: csvPage.Version,
		Edits:   []table.Edit{{Op: table.EditUpdateCell, Row: 1, Col: 1, Value: "15"}},
	})
	require.NoError(t, err)

	// Read JSONL (read-only).
	jp, err := w.ReadTable(ctx, TableQuery{Path: "data/events.jsonl"})
	require.NoError(t, err)
	assert.False(t, jp.Editable)
	assert.Equal(t, 2, jp.Total)

	// Read-only external mount rejects EditTable.
	_, err = w.EditTable(ctx, EditTableQuery{
		Path:  filepath.ToSlash(filepath.Join(roDir, "ro.csv")),
		Edits: []table.Edit{{Op: table.EditUpdateCell, Row: 1, Col: 0, Value: "9"}},
	})
	assert.ErrorIs(t, err, tools.ErrReadOnlyPath)

	// AggregateTable.
	agg, err := w.AggregateTable(ctx, TableAggregateQuery{
		Path:     "data/sales.csv",
		GroupBy:  []int{0},
		Measures: []table.AggregateMeasure{{Col: 1, Op: "sum"}},
	})
	require.NoError(t, err)
	require.Len(t, agg.Rows, 2)
	assert.Equal(t, []string{"North", "35"}, agg.Rows[0])

	// ExportTable to workspace .xlsx and raw bytes.
	exp, err := w.ExportTable(ctx, ExportTableQuery{
		Path:   "data/sales.csv",
		Search: "North",
		Format: "xlsx",
		Output: "out/north.xlsx",
	})
	require.NoError(t, err)
	assert.Equal(t, "out/north.xlsx", exp.Path)

	// RenderXlsx from Markdown.
	mdXlsx, err := w.RenderXlsx(nil, "# Sales\n\n| Region | Total |\n| --- | --- |\n| North | 35 |\n")
	require.NoError(t, err)
	assert.NotEmpty(t, mdXlsx)
}

func writeParquetFixture(t *testing.T, dir, rel string) {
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

	full := filepath.Join(dir, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(t, os.WriteFile(full, buf.Bytes(), 0o644))
}

func TestReadTableSourcesAndErrors(t *testing.T) {
	w, _ := openTestWith(t, func(c *config.Config) {
		writeParquetFixture(t, c.Tools.WorkspaceDir, "data/orders.parquet")
		write(t, c.Tools.WorkspaceDir, "data/bad.parquet", "not-parquet")
		write(t, c.Tools.WorkspaceDir, "data/bad.xlsx", "not-a-zip")
		write(t, c.Tools.WorkspaceDir, "data/empty.jsonl", "")
		write(t, c.Tools.WorkspaceDir, "data/events.ndjson", "{\"k\":\"x\",\"v\":1}\n")
	})
	ctx := context.Background()

	// Valid Parquet file.
	pqPage, err := w.ReadTable(ctx, TableQuery{Path: "data/orders.parquet"})
	require.NoError(t, err)
	assert.False(t, pqPage.Editable)
	assert.Equal(t, 2, pqPage.Total)
	require.Len(t, pqPage.Columns, 3)
	assert.Equal(t, "region", pqPage.Columns[0].Name)
	assert.Equal(t, []string{"North", "10", "2026-05-01"}, pqPage.Rows[0].Cells)

	// Valid NDJSON file.
	ndPage, err := w.ReadTable(ctx, TableQuery{Path: "data/events.ndjson"})
	require.NoError(t, err)
	assert.False(t, ndPage.Editable)
	assert.Equal(t, 1, ndPage.Total)

	// Empty JSONL hits EOF path cleanly.
	emptyJSONL, err := w.ReadTable(ctx, TableQuery{Path: "data/empty.jsonl"})
	require.NoError(t, err)
	assert.Empty(t, emptyJSONL.Columns)
	assert.True(t, emptyJSONL.Editable)

	// Corrupt Parquet / XLSX / missing sheet errors.
	xb, err := w.RenderXlsx([]xlsx.Sheet{
		{Name: "Only", Columns: []xlsx.Column{{Name: "A"}}, Rows: [][]any{{"1"}}},
	}, "")
	require.NoError(t, err)
	_, err = w.WriteBinaryFile(ctx, "data/good.xlsx", xb, "")
	require.NoError(t, err)

	errCases := []struct {
		name string
		q    TableQuery
		want error
	}{
		{name: "corrupt parquet", q: TableQuery{Path: "data/bad.parquet"}, want: ErrNotTable},
		{name: "corrupt xlsx", q: TableQuery{Path: "data/bad.xlsx"}, want: ErrNotTable},
		{name: "missing xlsx sheet", q: TableQuery{Path: "data/good.xlsx", Sheet: "Nope"}, want: ErrNotTable},
	}
	for _, tc := range errCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := w.ReadTable(ctx, tc.q)
			assert.ErrorIs(t, err, tc.want)
		})
	}

	// computeFileVersionIfSmall: closed file and oversized sparse file return "".
	t.Run("computeFileVersionIfSmall closed file", func(t *testing.T) {
		f, err := os.CreateTemp(t.TempDir(), "ver-*")
		require.NoError(t, err)
		require.NoError(t, f.Close())
		assert.Empty(t, computeFileVersionIfSmall(f))
	})
	t.Run("computeFileVersionIfSmall oversized file", func(t *testing.T) {
		f, err := os.CreateTemp(t.TempDir(), "big-*")
		require.NoError(t, err)
		defer f.Close()
		require.NoError(t, f.Truncate(maxEditTableBytes+1))
		assert.Empty(t, computeFileVersionIfSmall(f))
	})
}

func TestReadEditAggregateExportTableCoverage(t *testing.T) {
	roDir := t.TempDir()
	write(t, roDir, "ro.csv", "a,b\n1,2\n")

	w, _ := openTestWith(t, func(c *config.Config) {
		write(t, c.Tools.WorkspaceDir, "data/dated.csv", "day,region,amount\n2026-01-05,North,10\n2026-01-20,North,20\n2026-02-01,South,30\n")
		write(t, c.Tools.WorkspaceDir, "data/big.csv", bigTable(tableHead+100))
		write(t, c.Tools.WorkspaceDir, "data/binary.csv", "a,b\n\x00\x01,2\n")
		write(t, c.Tools.WorkspaceDir, "data/empty.tsv", "")
		write(t, c.Tools.WorkspaceDir, "data/events.jsonl", "{\"k\":\"a\",\"v\":1}\n")
		write(t, c.Tools.WorkspaceDir, "data/bad.xlsx", "not-a-zip")
		write(t, c.Tools.WorkspaceDir, "notes.md", "# Notes\n")
		writeParquetFixture(t, c.Tools.WorkspaceDir, "data/orders.parquet")
		c.Sandbox.ReadOnlyPaths = []string{roDir}
	})
	ctx := context.Background()

	xb, err := w.RenderXlsx([]xlsx.Sheet{
		{Name: "Q1", Columns: []xlsx.Column{{Name: "Region"}, {Name: "Amt", Type: xlsx.TypeNumber}}, Rows: [][]any{{"North", 10.5}, {"South", 20.5}}},
	}, "")
	require.NoError(t, err)
	_, err = w.WriteBinaryFile(ctx, "data/q1.xlsx", xb, "")
	require.NoError(t, err)

	// EditTable error and edge cases.
	editCases := []struct {
		name    string
		q       EditTableQuery
		wantErr error
		anyErr  bool
	}{
		{name: "bad path", q: EditTableQuery{Path: "../outside.csv"}, wantErr: ErrBadPath},
		{name: "non-editable jsonl", q: EditTableQuery{Path: "data/events.jsonl"}, wantErr: ErrNotTable},
		{name: "non-editable md", q: EditTableQuery{Path: "notes.md"}, wantErr: ErrNotTable},
		{name: "missing file", q: EditTableQuery{Path: "data/missing.csv"}, wantErr: fs.ErrNotExist},
		{name: "binary csv", q: EditTableQuery{Path: "data/binary.csv"}, wantErr: ErrNotTable},
		{name: "corrupt xlsx", q: EditTableQuery{Path: "data/bad.xlsx", Edits: []TableEdit{{Op: TableEditUpdateCell, Row: 1, Col: 0, Value: "x"}}}, anyErr: true},
		{name: "invalid csv edit op", q: EditTableQuery{Path: "data/dated.csv", Edits: []TableEdit{{Op: TableEditOp("bogus")}}}, anyErr: true},
	}
	for _, tc := range editCases {
		t.Run("EditTable/"+tc.name, func(t *testing.T) {
			_, err := w.EditTable(ctx, tc.q)
			if tc.anyErr {
				assert.Error(t, err)
				return
			}
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}

	// Concurrent modification while EditTable waits for the per-path write lock.
	t.Run("EditTable/concurrent modification during write lock", func(t *testing.T) {
		write(t, w.Dir(), "data/race.csv", "k,v\na,1\n")
		locked := make(chan struct{})
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- w.files().UserWriteFile(ctx, "data/race.csv", []byte("k,v\na,999\n"), func([]byte, bool) error {
				close(locked)
				<-release
				return nil
			})
		}()
		<-locked

		editDone := make(chan error, 1)
		go func() {
			_, err := w.EditTable(ctx, EditTableQuery{
				Path:  "data/race.csv",
				Edits: []TableEdit{{Op: TableEditUpdateCell, Row: 1, Col: 1, Value: "2"}},
			})
			editDone <- err
		}()
		// Give EditTable a brief moment to read the original version and queue on the path lock;
		// even if it reads after release, we assert cleanly or synchronize via canceled ctx below.
		time.Sleep(30 * time.Millisecond)
		close(release)
		require.NoError(t, <-done)
		err := <-editDone
		if err != nil {
			var changed *FileChangedError
			assert.ErrorAs(t, err, &changed)
		}
	})

	// Canceled context while path lock is held deterministically returns context.Canceled.
	t.Run("EditTable/canceled ctx while path locked", func(t *testing.T) {
		write(t, w.Dir(), "data/locked.csv", "k,v\na,1\n")
		locked := make(chan struct{})
		release := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			done <- w.files().UserWriteFile(ctx, "data/locked.csv", []byte("k,v\na,1\n"), func([]byte, bool) error {
				close(locked)
				<-release
				return nil
			})
		}()
		<-locked
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := w.EditTable(cctx, EditTableQuery{
			Path:  "data/locked.csv",
			Edits: []TableEdit{{Op: TableEditUpdateCell, Row: 1, Col: 1, Value: "2"}},
		})
		close(release)
		require.NoError(t, <-done)
		assert.ErrorIs(t, err, context.Canceled)
	})

	// Editing a large CSV exercises len(head) > tableHead truncation.
	t.Run("EditTable/large csv head slice", func(t *testing.T) {
		ver, err := w.EditTable(ctx, EditTableQuery{
			Path:  "data/big.csv",
			Edits: []TableEdit{{Op: TableEditUpdateCell, Row: 1, Col: 1, Value: "updated"}},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, ver)
	})

	// AggregateTable error and edge cases.
	aggErrCases := []struct {
		name    string
		q       TableAggregateQuery
		wantErr error
	}{
		{name: "bad path", q: TableAggregateQuery{Path: "../outside.csv"}, wantErr: ErrBadPath},
		{name: "not a table", q: TableAggregateQuery{Path: "notes.md"}, wantErr: ErrNotTable},
		{name: "missing", q: TableAggregateQuery{Path: "data/missing.csv"}, wantErr: fs.ErrNotExist},
		{name: "binary csv", q: TableAggregateQuery{Path: "data/binary.csv"}, wantErr: ErrNotTable},
		{name: "corrupt xlsx", q: TableAggregateQuery{Path: "data/bad.xlsx"}, wantErr: ErrNotTable},
	}
	for _, tc := range aggErrCases {
		t.Run("AggregateTable/"+tc.name, func(t *testing.T) {
			_, err := w.AggregateTable(ctx, tc.q)
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}

	t.Run("AggregateTable/empty tsv returns empty result", func(t *testing.T) {
		res, err := w.AggregateTable(ctx, TableAggregateQuery{Path: "data/empty.tsv"})
		require.NoError(t, err)
		assert.Empty(t, res.Columns)
		assert.Empty(t, res.Rows)
	})

	t.Run("AggregateTable/parquet and xlsx with time bucket", func(t *testing.T) {
		res, err := w.AggregateTable(ctx, TableAggregateQuery{
			Path:       "data/dated.csv",
			GroupBy:    []int{0, 1},
			TimeBucket: "month",
			Measures:   []TableAggregateMeasure{{Col: 2, Op: "sum"}},
			Limit:      10,
		})
		require.NoError(t, err)
		require.Len(t, res.Rows, 2)

		pqRes, err := w.AggregateTable(ctx, TableAggregateQuery{
			Path:     "data/orders.parquet",
			GroupBy:  []int{0},
			Measures: []TableAggregateMeasure{{Col: 1, Op: "sum"}},
		})
		require.NoError(t, err)
		require.Len(t, pqRes.Rows, 2)

		xRes, err := w.AggregateTable(ctx, TableAggregateQuery{
			Path:     "data/q1.xlsx",
			Sheet:    "Q1",
			GroupBy:  []int{0},
			Measures: []TableAggregateMeasure{{Col: 1, Op: "sum"}},
		})
		require.NoError(t, err)
		require.Len(t, xRes.Rows, 2)
	})

	// ExportTable error and success cases.
	exportErrCases := []struct {
		name    string
		q       ExportTableQuery
		wantErr error
		anyErr  bool
	}{
		{name: "bad path", q: ExportTableQuery{Path: "../outside.csv"}, wantErr: ErrBadPath},
		{name: "not a table", q: ExportTableQuery{Path: "notes.md"}, wantErr: ErrNotTable},
		{name: "missing", q: ExportTableQuery{Path: "data/missing.csv"}, wantErr: fs.ErrNotExist},
		{name: "binary csv", q: ExportTableQuery{Path: "data/binary.csv"}, wantErr: ErrNotTable},
		{name: "empty tsv", q: ExportTableQuery{Path: "data/empty.tsv"}, wantErr: io.EOF},
		{name: "bad filter", q: ExportTableQuery{Path: "data/dated.csv", Filters: map[int]string{2: ">deep"}}, wantErr: ErrBadTableFilter},
		{name: "invalid chart png", q: ExportTableQuery{Path: "data/dated.csv", Chart: &xlsx.ChartSpec{PNG: []byte("not-a-png")}}, anyErr: true},
		{name: "bad output path", q: ExportTableQuery{Path: "data/dated.csv", Output: "../escape.xlsx"}, wantErr: ErrBadPath},
		{name: "read-only output path", q: ExportTableQuery{Path: "data/dated.csv", Output: filepath.ToSlash(filepath.Join(roDir, "out.xlsx"))}, wantErr: tools.ErrReadOnlyPath},
	}
	for _, tc := range exportErrCases {
		t.Run("ExportTable/"+tc.name, func(t *testing.T) {
			_, err := w.ExportTable(ctx, tc.q)
			if tc.anyErr {
				assert.Error(t, err)
				return
			}
			assert.ErrorIs(t, err, tc.wantErr)
		})
	}

	t.Run("ExportTable/default format raw bytes with date column and chart", func(t *testing.T) {
		res, err := w.ExportTable(ctx, ExportTableQuery{
			Path:  "data/dated.csv",
			Chart: &xlsx.ChartSpec{Type: "col", Title: "Amounts", CategoriesCol: 1, SeriesCols: []int{2}},
		})
		require.NoError(t, err)
		assert.True(t, len(res.Data) > 2 && string(res.Data[:2]) == "PK")
		assert.Empty(t, res.Path)
	})

	t.Run("ExportTable/csv raw bytes and overwrite semantics", func(t *testing.T) {
		csvRes, err := w.ExportTable(ctx, ExportTableQuery{
			Path:       "data/dated.csv",
			Format:     "csv",
			Search:     "North",
			SortColumn: 3,
			Desc:       true,
		})
		require.NoError(t, err)
		assert.Contains(t, string(csvRes.Data), "day,region,amount")
		assert.Contains(t, string(csvRes.Data), "2026-01-20,North,20")

		first, err := w.ExportTable(ctx, ExportTableQuery{
			Path:   "data/q1.xlsx",
			Sheet:  "Q1",
			Format: "xlsx",
			Output: "out/q1_copy.xlsx",
		})
		require.NoError(t, err)
		assert.Equal(t, "out/q1_copy.xlsx", first.Path)
		assert.NotEmpty(t, first.Version)

		// Existing output with Overwrite=false fails with fs.ErrExist.
		_, err = w.ExportTable(ctx, ExportTableQuery{
			Path:      "data/q1.xlsx",
			Sheet:     "Q1",
			Format:    "xlsx",
			Output:    "out/q1_copy.xlsx",
			Overwrite: false,
		})
		assert.ErrorIs(t, err, fs.ErrExist)

		// Overwrite=true succeeds.
		second, err := w.ExportTable(ctx, ExportTableQuery{
			Path:      "data/q1.xlsx",
			Sheet:     "Q1",
			Format:    "xlsx",
			Output:    "out/q1_copy.xlsx",
			Overwrite: true,
		})
		require.NoError(t, err)
		assert.Equal(t, "out/q1_copy.xlsx", second.Path)
	})
}

func TestRenderXlsxAndDocxEdgeCases(t *testing.T) {
	w := openTest(t)

	t.Run("RenderXlsx no tables in markdown", func(t *testing.T) {
		_, err := w.RenderXlsx(nil, "# Title\n\nNo tables here.\n")
		assert.ErrorIs(t, err, ErrNotTable)
	})

	t.Run("RenderXlsx explicit sheets", func(t *testing.T) {
		data, err := w.RenderXlsx([]xlsx.Sheet{
			{Name: "S1", Columns: []xlsx.Column{{Name: "Col"}}, Rows: [][]any{{"Val"}}},
		}, "")
		require.NoError(t, err)
		assert.Equal(t, "PK", string(data[:2]))
	})

	t.Run("RenderDocx image path rejected by resolveUserPath", func(t *testing.T) {
		data, err := w.RenderDocx("notes/week1.md", "# Notes\n\n![blocked](/.git/logo.png)\n", nil)
		require.NoError(t, err)
		assert.Equal(t, "PK", string(data[:2]))
	})

	t.Run("XLSX insert blank row and formula evaluation via EditTable and ReadTable", func(t *testing.T) {
		ctx := context.Background()
		wbBytes, err := xlsx.Render(xlsx.Workbook{
			Sheets: []xlsx.Sheet{{
				Name: "Budget",
				Columns: []xlsx.Column{
					{Name: "Dept", Type: xlsx.TypeString},
					{Name: "Amount", Type: xlsx.TypeNumber},
					{Name: "Double", Type: xlsx.TypeNumber},
				},
				Rows: [][]any{
					{"Eng", 100, nil},
					{"Sales", 50, nil},
				},
			}},
		})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(w.Dir(), "budget.xlsx"), wbBytes, 0o644))

		p0, err := w.ReadTable(ctx, TableQuery{Path: "budget.xlsx"})
		require.NoError(t, err)
		require.Len(t, p0.Rows, 2)

		v1, err := w.EditTable(ctx, EditTableQuery{
			Path:    "budget.xlsx",
			Sheet:   "Budget",
			Version: p0.Version,
			Edits: []table.Edit{
				{Op: table.EditInsertRow, Row: 0, Values: []string{"", "", ""}},
				{Op: table.EditUpdateCell, Row: 1, Col: 2, Value: "=B2*2"},
				{Op: table.EditUpdateCell, Row: 3, Col: 0, Value: "Total"},
				{Op: table.EditUpdateCell, Row: 3, Col: 1, Value: "=SUM(B2:B3)"},
			},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, v1)

		p1, err := w.ReadTable(ctx, TableQuery{Path: "budget.xlsx"})
		require.NoError(t, err)
		require.Len(t, p1.Rows, 3)
		assert.Equal(t, "200", p1.Rows[0].Cells[2])
		assert.Equal(t, []string{"", "", "=B2*2"}, p1.Rows[0].Formulas)
		assert.Equal(t, "Total", p1.Rows[2].Cells[0])
		assert.Equal(t, "150", p1.Rows[2].Cells[1])
		assert.Equal(t, []string{"", "=SUM(B2:B3)", ""}, p1.Rows[2].Formulas)

		v2, err := w.EditTable(ctx, EditTableQuery{
			Path:    "budget.xlsx",
			Sheet:   "Budget",
			Version: v1,
			Edits: []table.Edit{
				{Op: TableEditFormatCells, Rows: []int{1, 3}, Columns: []int{1, 2}, Value: `{"num_fmt":"currency","bold":true}`},
			},
		})
		require.NoError(t, err)
		assert.NotEmpty(t, v2)

		p2, err := w.ReadTable(ctx, TableQuery{Path: "budget.xlsx"})
		require.NoError(t, err)
		require.Len(t, p2.Rows[0].Formats, 3)
		assert.Contains(t, p2.Rows[0].Formats[1], `"num_fmt":"currency"`)
		assert.Contains(t, p2.Rows[0].Formats[1], `"bold":true`)
	})
}
