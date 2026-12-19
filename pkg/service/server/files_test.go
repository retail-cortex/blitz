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

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFileService(t *testing.T) {
	_, s := serve(t, nil, text("hi"))
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()

	w, err := files.WriteFile(ctx, connect.NewRequest(&pb.WriteFileRequest{Workspace: dir, Path: "src/a.go", Text: "package a\n"}))
	require.NoError(t, err)
	l, err := files.ListDir(ctx, connect.NewRequest(&pb.ListDirRequest{Workspace: dir}))
	require.NoError(t, err, "list: %v", l)
	require.Len(t, l.Msg.Entries, 1, "list: %v %v", l, err)
	require.Equal(t, pb.FileKind_FILE_KIND_FOLDER, l.Msg.Entries[0].Kind, "list: %v %v", l, err)
	require.Equal(t, "src", l.Msg.Entries[0].Path, "list: %v %v", l, err)
	f, err := files.ReadFile(ctx, connect.NewRequest(&pb.ReadFileRequest{Workspace: dir, Path: "src/a.go"}))
	require.NoError(t, err, "read: %v", f)
	require.Equal(t, "package a\n", f.Msg.Text, "read: %v %v", f, err)
	require.Equal(t, w.Msg.Version, f.Msg.Version, "read: %v %v", f, err)

	// Changed elsewhere: FILE_CHANGED, with the current version.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "a.go"), []byte("package b\n"), 0o644))
	st, _ := files.StatFiles(ctx, connect.NewRequest(&pb.StatFilesRequest{Workspace: dir, Paths: []string{"src/a.go"}}))
	_, err = files.WriteFile(ctx, connect.NewRequest(&pb.WriteFileRequest{Workspace: dir, Path: "src/a.go", Text: "mine", Version: w.Msg.Version}))
	code, info := errorReason(t, err)
	assert.Equal(t, connect.CodeFailedPrecondition, code, "stale write: %v %v", code, info)
	assert.Equal(t, "FILE_CHANGED", info.Reason, "stale write: %v %v", code, info)
	assert.Equal(t, st.Msg.Versions["src/a.go"], info.Metadata["current_version"], "stale write: %v %v", code, info)

	// Bytes, as an exported PDF: created, then replaced at its version.
	pdf := []byte("%PDF-1.7\x00\xff")
	b, err := files.WriteBinaryFile(ctx, connect.NewRequest(&pb.WriteBinaryFileRequest{Workspace: dir, Path: "notes.pdf", Data: pdf}))
	require.NoError(t, err)
	got, _ := os.ReadFile(filepath.Join(dir, "notes.pdf"))
	assert.Equal(t, pdf, got)
	_, err = files.WriteBinaryFile(ctx, connect.NewRequest(&pb.WriteBinaryFileRequest{Workspace: dir, Path: "notes.pdf", Data: []byte("x")}))
	code, info = errorReason(t, err)
	assert.Equal(t, "FILE_CHANGED", info.Reason, "a new file over an existing one: %v %v", code, info)
	_, err = files.WriteBinaryFile(ctx, connect.NewRequest(&pb.WriteBinaryFileRequest{Workspace: dir, Path: "notes.pdf", Data: []byte("%PDF-2"), Version: b.Msg.Version}))
	require.NoError(t, err)

	// A dropped file, in two chunks (FIL-22).
	_, err = files.UploadFile(ctx, connect.NewRequest(&pb.UploadFileRequest{Workspace: filepath.Join(t.TempDir(), "gone"), Path: "x", Data: []byte("x")}))
	assert.Error(t, err, "no such workspace")
	up, err := files.UploadFile(ctx, connect.NewRequest(&pb.UploadFileRequest{Workspace: dir, Path: "drop/pic.png", Data: []byte("\x89PN")}))
	require.NoError(t, err)
	require.NotEmpty(t, up.Msg.UploadId)
	last, err := files.UploadFile(ctx, connect.NewRequest(&pb.UploadFileRequest{Workspace: dir, Path: "drop/pic.png", UploadId: up.Msg.UploadId, Data: []byte("G"), Done: true}))
	require.NoError(t, err)
	got, _ = os.ReadFile(filepath.Join(dir, "drop", "pic.png"))
	assert.Equal(t, []byte("\x89PNG"), got)
	assert.NotEmpty(t, last.Msg.Version)
	_, err = files.UploadFile(ctx, connect.NewRequest(&pb.UploadFileRequest{Workspace: dir, Path: "drop/pic.png", UploadId: up.Msg.UploadId, Done: true}))
	code, info = errorReason(t, err)
	assert.Equal(t, connect.CodeNotFound, code, "a finished upload: %v %v", code, info)
	assert.Equal(t, "NO_UPLOAD", info.Reason, "a finished upload: %v %v", code, info)
	_, err = files.UploadFile(ctx, connect.NewRequest(&pb.UploadFileRequest{Workspace: dir, Path: "drop/pic.png", Data: []byte("x"), Done: true}))
	code, info = errorReason(t, err)
	assert.Equal(t, "FILE_EXISTS", info.Reason, "over an existing file: %v %v", code, info)

	for name, call := range map[string]struct {
		err    error
		reason string
	}{
		"outside": {func() error {
			_, err := files.ReadFile(ctx, connect.NewRequest(&pb.ReadFileRequest{Workspace: dir, Path: "../x"}))
			return err
		}(), "BAD_PATH"},
		"missing": {func() error {
			_, err := files.ReadFile(ctx, connect.NewRequest(&pb.ReadFileRequest{Workspace: dir, Path: "nope.txt"}))
			return err
		}(), "FILE_NOT_FOUND"},
		"exists": {func() error {
			_, err := files.CreateFolder(ctx, connect.NewRequest(&pb.CreateFolderRequest{Workspace: dir, Path: "src"}))
			return err
		}(), "FILE_EXISTS"},
	} {
		t.Run(name, func(t *testing.T) {
			_, info := errorReason(t, call.err)
			assert.Equal(t, call.reason, info.Reason, "%s: %v", name, info)
		})
	}

	_, err = files.RenameFile(ctx, connect.NewRequest(&pb.RenameFileRequest{Workspace: dir, From: "src/a.go", To: "lib/a.go"}))
	require.NoError(t, err)
	found, _ := files.FindFiles(ctx, connect.NewRequest(&pb.FindFilesRequest{Workspace: dir, Query: "la"}))
	assert.Len(t, found.Msg.Paths, 1, "find: %v", found.Msg.Paths)
	assert.Equal(t, "lib/a.go", found.Msg.Paths[0], "find: %v", found.Msg.Paths)
	_, err = files.CopyFile(ctx, connect.NewRequest(&pb.CopyFileRequest{Workspace: dir, From: "lib", To: "lib2"}))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "lib2", "a.go"))
	assert.NoError(t, err, "not copied")
	_, err = files.CopyFile(ctx, connect.NewRequest(&pb.CopyFileRequest{Workspace: dir, From: "lib", To: "lib2"}))
	_, info = errorReason(t, err)
	assert.Equal(t, "FILE_EXISTS", info.Reason)

	// Undoable: to the trash, and back (FIL-37).
	del, err := files.DeleteFile(ctx, connect.NewRequest(&pb.DeleteFileRequest{Workspace: dir, Path: "lib2", Undoable: true}))
	require.NoError(t, err)
	require.NotEmpty(t, del.Msg.RestoreId)
	_, err = files.RestoreFile(ctx, connect.NewRequest(&pb.RestoreFileRequest{Workspace: dir, RestoreId: del.Msg.RestoreId, Path: "lib2"}))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "lib2", "a.go"))
	assert.NoError(t, err, "not restored")
	_, err = files.RestoreFile(ctx, connect.NewRequest(&pb.RestoreFileRequest{Workspace: dir, RestoreId: del.Msg.RestoreId, Path: "lib2"}))
	_, info = errorReason(t, err)
	assert.Equal(t, "NOT_IN_TRASH", info.Reason)
	_, err = files.DeleteFile(ctx, connect.NewRequest(&pb.DeleteFileRequest{Workspace: dir, Path: "missing", Undoable: true}))
	_, info = errorReason(t, err)
	assert.Equal(t, "FILE_NOT_FOUND", info.Reason, "nothing to put in the trash")

	_, err = files.DeleteFile(ctx, connect.NewRequest(&pb.DeleteFileRequest{Workspace: dir, Path: "lib"}))
	require.NoError(t, err)
	_, err = os.Stat(filepath.Join(dir, "lib"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "not deleted")
}

// WatchFiles says the watch is on, then streams the open folders that
// change, until the client goes (FIL-33b).
func TestWatchFilesOverTheAPI(t *testing.T) {
	_, s := serve(t, nil, text("hi"))
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "src"), 0o755))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stream, err := files.WatchFiles(ctx, connect.NewRequest(&pb.WatchFilesRequest{Workspace: dir, Folders: []string{"", "src"}}))
	require.NoError(t, err)
	defer stream.Close()
	got := make(chan *pb.WatchFilesResponse, 16)
	go func() {
		for stream.Receive() {
			got <- stream.Msg()
		}
		close(got)
	}()
	next := func() *pb.WatchFilesResponse {
		t.Helper()
		select {
		case m, ok := <-got:
			require.True(t, ok, "the stream ended: %v", stream.Err())
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("nothing streamed")
			return nil
		}
	}
	first := next()
	assert.Empty(t, first.Folders, "the watch is on")
	assert.False(t, first.Polling)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "src", "a.go"), []byte("package a\n"), 0o644))
	var changed []string
	for !slices.Contains(changed, "src") {
		changed = append(changed, next().Folders...)
	}
	cancel()
	for range got { // the client went away: the stream ends
	}
}

// Previews of images over the API, NO_PREVIEW for other files, and the
// file operations' failures as their reasons.
func TestFilePreviewsAndFailures(t *testing.T) {
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.png"), buf.Bytes(), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte("text"), 0o644))

	p, err := files.ReadPreview(ctx, connect.NewRequest(&pb.ReadPreviewRequest{Workspace: dir, Path: "a.png"}))
	require.NoError(t, err)
	assert.Equal(t, "image/png", p.Msg.Mime)
	assert.Equal(t, buf.Bytes(), p.Msg.Data)
	_, err = files.CreateFolder(ctx, connect.NewRequest(&pb.CreateFolderRequest{Workspace: dir, Path: "new"}))
	require.NoError(t, err)
	assert.DirExists(t, filepath.Join(dir, "new"))

	for name, tc := range map[string]struct {
		call   func() error
		reason string
	}{
		"preview of text": {func() error {
			return unary(files.ReadPreview, &pb.ReadPreviewRequest{Workspace: dir, Path: "a.txt"})
		}, "NO_PREVIEW"},
		"list a missing folder": {func() error {
			return unary(files.ListDir, &pb.ListDirRequest{Workspace: dir, Path: "nope"})
		}, "FILE_NOT_FOUND"},
		"rename a missing file": {func() error {
			return unary(files.RenameFile, &pb.RenameFileRequest{Workspace: dir, From: "nope", To: "b"})
		}, "FILE_NOT_FOUND"},
		"delete outside": {func() error {
			return unary(files.DeleteFile, &pb.DeleteFileRequest{Workspace: dir, Path: "../x"})
		}, "BAD_PATH"},
	} {
		t.Run(name, func(t *testing.T) {
			_, info := errorReason(t, tc.call())
			assert.Equal(t, tc.reason, info.Reason)
		})
	}
	assert.Equal(t, "INTERNAL", errorInfo(errors.New("disk on fire")).Reason, "an error with no reason of its own")
	assert.Equal(t, "INTERNAL", reasonOf(fileError(errors.New("disk on fire"))))
	assert.Equal(t, "READ_ONLY", reasonOf(fileError(fmt.Errorf("%w: plan.md: you're a Viewer", tools.ErrReadOnlyPath))), "a Viewer's clone (EN-60)")
}

// reasonOf is an API error's reason.
func reasonOf(err error) string { return errorInfo(err).GetReason() }

// A table file over the API: a page with its columns, filtered and
// sorted; what isn't a table, and a filter that can't be read, arrive as
// reasons.
func TestReadTableOverTheAPI(t *testing.T) {
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bottle.csv"), []byte("Sta_ID,Depthm\nA,0\nB,30\nC,10\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.md"), []byte("# x\n"), 0o644))

	res, err := files.ReadTable(ctx, connect.NewRequest(&pb.ReadTableRequest{Workspace: dir, Path: "bottle.csv", SortColumn: 2, Descending: true,
		Filters: []*pb.ColumnFilter{{Column: 1, Expr: ">0"}}}))
	require.NoError(t, err)
	require.Len(t, res.Msg.Columns, 2)
	assert.Equal(t, "number", res.Msg.Columns[1].Kind)
	require.Len(t, res.Msg.Rows, 2)
	assert.Equal(t, []string{"B", "30"}, res.Msg.Rows[0].Cells)
	assert.Equal(t, int32(2), res.Msg.Rows[0].Number)
	assert.Equal(t, int32(2), res.Msg.Matched)
	assert.Equal(t, int32(3), res.Msg.Total)
	assert.True(t, res.Msg.Sorted)

	for name, tc := range map[string]struct {
		req    *pb.ReadTableRequest
		reason string
	}{
		"not a table": {&pb.ReadTableRequest{Workspace: dir, Path: "notes.md"}, "NOT_A_TABLE"},
		"bad filter":  {&pb.ReadTableRequest{Workspace: dir, Path: "bottle.csv", Filters: []*pb.ColumnFilter{{Column: 1, Expr: ">deep"}}}, "BAD_FILTER"},
		"missing":     {&pb.ReadTableRequest{Workspace: dir, Path: "none.csv"}, "FILE_NOT_FOUND"},
	} {
		_, err := files.ReadTable(ctx, connect.NewRequest(tc.req))
		assert.Equal(t, tc.reason, reasonOf(err), name)
	}
	_, err = files.ReadTable(ctx, connect.NewRequest(&pb.ReadTableRequest{Workspace: "relative", Path: "bottle.csv"}))
	assert.Error(t, err)
}

// Export as Word over the API: the document's bytes, or why not.
func TestRenderDocxOverTheAPI(t *testing.T) {
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()
	res, err := files.RenderDocx(ctx, connect.NewRequest(&pb.RenderDocxRequest{Workspace: dir, Path: "notes.md", Markdown: "# Notes"}))
	require.NoError(t, err)
	assert.Equal(t, "PK", string(res.Msg.Data[:2]), "a zip")
	_, err = files.RenderDocx(ctx, connect.NewRequest(&pb.RenderDocxRequest{Workspace: dir, Markdown: "\x00"}))
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = files.RenderDocx(ctx, connect.NewRequest(&pb.RenderDocxRequest{Workspace: dir, Path: "../x.md", Markdown: "# X"}))
	assert.Equal(t, "BAD_PATH", reasonOf(err))
}

func TestTableEditAggregateExportRenderXlsx(t *testing.T) {
	// Implements: TAB-03, TAB-08, XLS-04
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sales.csv"), []byte("region,amount\nNorth,10\nNorth,20\nSouth,30\n"), 0o644))

	page, err := files.ReadTable(ctx, connect.NewRequest(&pb.ReadTableRequest{Workspace: dir, Path: "sales.csv"}))
	require.NoError(t, err)
	assert.True(t, page.Msg.Editable)
	require.NotEmpty(t, page.Msg.Version)

	ed, err := files.EditTable(ctx, connect.NewRequest(&pb.EditTableRequest{
		Workspace: dir,
		Path:      "sales.csv",
		Version:   page.Msg.Version,
		Edits: []*pb.TableEdit{{
			Op:     pb.TableEditOp_TABLE_EDIT_OP_UPDATE_CELL,
			Row:    1,
			Column: 1,
			Value:  "15",
		}},
	}))
	require.NoError(t, err)
	assert.NotEqual(t, page.Msg.Version, ed.Msg.Version)

	agg, err := files.AggregateTable(ctx, connect.NewRequest(&pb.AggregateTableRequest{
		Workspace: dir,
		Path:      "sales.csv",
		GroupBy:   []int32{0},
		Measures:  []*pb.AggregateMeasure{{Column: 1, Op: "sum"}},
	}))
	require.NoError(t, err)
	require.Len(t, agg.Msg.Rows, 2)
	assert.Equal(t, []string{"North", "35"}, agg.Msg.Rows[0].Cells)

	exp, err := files.ExportTable(ctx, connect.NewRequest(&pb.ExportTableRequest{
		Workspace: dir,
		Path:      "sales.csv",
		Search:    "North",
		Format:    "xlsx",
		Output:    "north.xlsx",
	}))
	require.NoError(t, err)
	assert.Equal(t, "north.xlsx", exp.Msg.Path)

	rx, err := files.RenderXlsx(ctx, connect.NewRequest(&pb.RenderXlsxRequest{
		Workspace: dir,
		Markdown:  "| Region | Total |\n| --- | --- |\n| North | 35 |\n",
	}))
	require.NoError(t, err)
	assert.Equal(t, "PK", string(rx.Msg.Data[:2]))
}

func TestFileTableHandlers(t *testing.T) {
	_, s := serve(t, nil)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	files := pb.NewFileServiceClient(http.DefaultClient, srv.URL)
	ctx := context.Background()
	dir := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(dir, "sales.csv"), []byte("region,amount\nNorth,10\nNorth,20\nSouth,30\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "notes.md"), []byte("# Notes\n"), 0o644))

	// Invalid workspace rejection across all table/XLSX RPCs.
	badWS := []struct {
		name string
		call func() error
	}{
		{"EditTable", func() error {
			return unary(files.EditTable, &pb.EditTableRequest{Workspace: "relative", Path: "sales.csv"})
		}},
		{"AggregateTable", func() error {
			return unary(files.AggregateTable, &pb.AggregateTableRequest{Workspace: "relative", Path: "sales.csv"})
		}},
		{"ExportTable", func() error {
			return unary(files.ExportTable, &pb.ExportTableRequest{Workspace: "relative", Path: "sales.csv"})
		}},
		{"RenderXlsx", func() error {
			return unary(files.RenderXlsx, &pb.RenderXlsxRequest{Workspace: "relative", Markdown: "| a |\n| - |\n| 1 |"})
		}},
	}
	for _, tc := range badWS {
		t.Run("bad_workspace/"+tc.name, func(t *testing.T) {
			code, info := errorReason(t, tc.call())
			assert.Equal(t, connect.CodeInvalidArgument, code)
			assert.Equal(t, "INVALID_WORKSPACE", info.Reason)
		})
	}

	// EditTable: unspecified op -> InvalidArgument; delete rows + insert + add/rename column; stale version & non-table errors.
	t.Run("EditTable", func(t *testing.T) {
		_, err := files.EditTable(ctx, connect.NewRequest(&pb.EditTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Edits:     []*pb.TableEdit{{Op: pb.TableEditOp_TABLE_EDIT_OP_UNSPECIFIED}},
		}))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))

		page, err := files.ReadTable(ctx, connect.NewRequest(&pb.ReadTableRequest{Workspace: dir, Path: "sales.csv"}))
		require.NoError(t, err)

		ed, err := files.EditTable(ctx, connect.NewRequest(&pb.EditTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Version:   page.Msg.Version,
			Edits: []*pb.TableEdit{
				{Op: pb.TableEditOp_TABLE_EDIT_OP_UPDATE_CELL, Row: 1, Column: 1, Value: "15"},
				{Op: pb.TableEditOp_TABLE_EDIT_OP_INSERT_ROW, Row: 2, Values: []string{"West", "25"}},
				{Op: pb.TableEditOp_TABLE_EDIT_OP_DELETE_ROWS, Rows: []int32{4}},
				{Op: pb.TableEditOp_TABLE_EDIT_OP_ADD_COLUMN, Name: "note"},
				{Op: pb.TableEditOp_TABLE_EDIT_OP_RENAME_COLUMN, Column: 0, Name: "area"},
			},
		}))
		require.NoError(t, err)
		assert.NotEqual(t, page.Msg.Version, ed.Msg.Version)

		// Stale version fails with FILE_CHANGED.
		_, err = files.EditTable(ctx, connect.NewRequest(&pb.EditTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Version:   page.Msg.Version,
			Edits:     []*pb.TableEdit{{Op: pb.TableEditOp_TABLE_EDIT_OP_UPDATE_CELL, Row: 1, Column: 1, Value: "99"}},
		}))
		assert.Equal(t, "FILE_CHANGED", reasonOf(err))

		// Non-table fails with NOT_A_TABLE.
		_, err = files.EditTable(ctx, connect.NewRequest(&pb.EditTableRequest{
			Workspace: dir,
			Path:      "notes.md",
			Edits:     []*pb.TableEdit{{Op: pb.TableEditOp_TABLE_EDIT_OP_ADD_COLUMN, Name: "x"}},
		}))
		assert.Equal(t, "NOT_A_TABLE", reasonOf(err))
	})

	// AggregateTable: with filters and error mappings.
	t.Run("AggregateTable", func(t *testing.T) {
		agg, err := files.AggregateTable(ctx, connect.NewRequest(&pb.AggregateTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Filters:   []*pb.ColumnFilter{{Column: 1, Expr: ">=15"}},
			GroupBy:   []int32{0},
			Measures:  []*pb.AggregateMeasure{{Column: 1, Op: "sum"}},
			Limit:     10,
		}))
		require.NoError(t, err)
		assert.NotEmpty(t, agg.Msg.Rows)

		_, err = files.AggregateTable(ctx, connect.NewRequest(&pb.AggregateTableRequest{
			Workspace: dir,
			Path:      "notes.md",
		}))
		assert.Equal(t, "NOT_A_TABLE", reasonOf(err))

		_, err = files.AggregateTable(ctx, connect.NewRequest(&pb.AggregateTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Filters:   []*pb.ColumnFilter{{Column: 1, Expr: ">notnum"}},
		}))
		assert.Equal(t, "BAD_FILTER", reasonOf(err))
	})

	// ExportTable: filters + native chart returning bytes, CSV format, and error mappings.
	t.Run("ExportTable", func(t *testing.T) {
		exp, err := files.ExportTable(ctx, connect.NewRequest(&pb.ExportTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Filters:   []*pb.ColumnFilter{{Column: 1, Expr: ">0"}},
			Format:    "xlsx",
			Chart: &pb.XlsxChart{
				Type:             "col",
				Title:            "Sales by Area",
				CategoriesColumn: 0,
				SeriesColumns:    []int32{1},
			},
		}))
		require.NoError(t, err)
		require.Greater(t, len(exp.Msg.Data), 2)
		assert.Equal(t, "PK", string(exp.Msg.Data[:2]))

		csvExp, err := files.ExportTable(ctx, connect.NewRequest(&pb.ExportTableRequest{
			Workspace: dir,
			Path:      "sales.csv",
			Format:    "csv",
		}))
		require.NoError(t, err)
		assert.Contains(t, string(csvExp.Msg.Data), "area,amount,note")

		_, err = files.ExportTable(ctx, connect.NewRequest(&pb.ExportTableRequest{
			Workspace: dir,
			Path:      "notes.md",
		}))
		assert.Equal(t, "NOT_A_TABLE", reasonOf(err))
	})

	// RenderXlsx: explicit sheets with columns, rows, native & PNG charts, and error mapping.
	t.Run("RenderXlsx", func(t *testing.T) {
		var pngBuf bytes.Buffer
		require.NoError(t, png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 2, 2))))

		rx, err := files.RenderXlsx(ctx, connect.NewRequest(&pb.RenderXlsxRequest{
			Workspace: dir,
			Sheets: []*pb.XlsxSheet{{
				Name: "Summary",
				Columns: []*pb.XlsxColumn{
					{Name: "Region", Type: "string"},
					{Name: "Total", Type: "integer"},
				},
				Rows: []*pb.XlsxRow{
					{Cells: []string{"North", "35"}},
					{Cells: []string{"West", "25"}},
				},
				FreezeHeader: true,
				AutoFilter:   true,
				Charts: []*pb.XlsxChart{
					{Type: "bar", Title: "Totals", CategoriesColumn: 0, SeriesColumns: []int32{1}},
					{Type: "line", Title: "Snapshot", Png: pngBuf.Bytes()},
				},
			}},
		}))
		require.NoError(t, err)
		require.Greater(t, len(rx.Msg.Data), 2)
		assert.Equal(t, "PK", string(rx.Msg.Data[:2]))

		_, err = files.RenderXlsx(ctx, connect.NewRequest(&pb.RenderXlsxRequest{
			Workspace: dir,
			Markdown:  "# No tables\n",
		}))
		assert.Equal(t, "NOT_A_TABLE", reasonOf(err))
	})

	// Extra fileError mappings.
	assert.Equal(t, "UPLOAD_TOO_LARGE", reasonOf(fileError(engine.ErrUploadTooLarge)))
	assert.Equal(t, "NOT_A_REPOSITORY", reasonOf(fileError(engine.ErrNotARepository)))
}
