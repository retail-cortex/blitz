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
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/docx"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/engine/tools"
	"github.com/retail-cortex/blitz/pkg/ostrash"
	"github.com/retail-cortex/blitz/pkg/xlsx"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

// fileService implements FileService over the engine's files (spec_029_files).
type fileService struct{ s *Server }

// fileError maps the file operations' errors to Connect codes and reasons.
func fileError(err error) error {
	var changed *engine.FileChangedError
	switch {
	case errors.As(err, &changed):
		return apiError(connect.CodeFailedPrecondition, "FILE_CHANGED", err, "path", changed.Path, "current_version", changed.Current)
	case errors.Is(err, engine.ErrBadPath):
		return apiError(connect.CodeInvalidArgument, "BAD_PATH", err)
	case errors.Is(err, tools.ErrReadOnlyPath):
		return apiError(connect.CodeFailedPrecondition, "READ_ONLY", err)
	case errors.Is(err, tools.ErrCrossRootMove), errors.Is(err, ostrash.ErrUnavailable):
		return apiError(connect.CodeFailedPrecondition, "FAILED_PRECONDITION", err)
	case errors.Is(err, fs.ErrNotExist):
		return apiError(connect.CodeNotFound, "FILE_NOT_FOUND", err)
	case errors.Is(err, fs.ErrExist):
		return apiError(connect.CodeAlreadyExists, "FILE_EXISTS", err)
	case errors.Is(err, engine.ErrNotInTrash):
		return apiError(connect.CodeNotFound, "NOT_IN_TRASH", err)
	case errors.Is(err, engine.ErrNoUpload):
		return apiError(connect.CodeNotFound, "NO_UPLOAD", err)
	case errors.Is(err, engine.ErrUploadTooLarge):
		return apiError(connect.CodeResourceExhausted, "UPLOAD_TOO_LARGE", err)
	case errors.Is(err, engine.ErrNoPreview):
		return apiError(connect.CodeInvalidArgument, "NO_PREVIEW", err)
	case errors.Is(err, engine.ErrNotTable):
		return apiError(connect.CodeInvalidArgument, "NOT_A_TABLE", err)
	case errors.Is(err, engine.ErrBadTableFilter):
		return apiError(connect.CodeInvalidArgument, "BAD_FILTER", err)
	case errors.Is(err, engine.ErrNotARepository):
		return apiError(connect.CodeFailedPrecondition, "NOT_A_REPOSITORY", err)
	case errors.Is(err, engine.ErrBadRevision):
		return apiError(connect.CodeInvalidArgument, "BAD_REVISION", err)
	}
	var elsewhere *engine.IgnoredElsewhereError
	if errors.As(err, &elsewhere) {
		return apiError(connect.CodeFailedPrecondition, "IGNORED_ELSEWHERE", err, "pattern", elsewhere.Pattern, "source", elsewhere.Source)
	}
	return toAPI(err)
}

var fileKinds = map[engine.FileKind]pb.FileKind{
	engine.KindFile:    pb.FileKind_FILE_KIND_FILE,
	engine.KindFolder:  pb.FileKind_FILE_KIND_FOLDER,
	engine.KindSymlink: pb.FileKind_FILE_KIND_SYMLINK,
}

func (h fileService) ListDir(ctx context.Context, r req[pb.ListDirRequest]) (*connect.Response[pb.ListDirResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	l, err := w.ListDirUpTo(ctx, r.Msg.Path, r.Msg.ShowHidden, int(r.Msg.Limit))
	if err != nil {
		return nil, fileError(err)
	}
	res := &pb.ListDirResponse{Truncated: l.Truncated, Repo: l.Repo, ReadOnly: l.ReadOnly}
	for _, ext := range l.ExternalRoots {
		res.ExternalRoots = append(res.ExternalRoots, &pb.MountedRoot{
			Path:     filepath.ToSlash(ext.Dir),
			ReadOnly: !ext.Writable,
		})
	}
	for _, e := range l.Entries {
		res.Entries = append(res.Entries, &pb.FileEntry{
			Name: e.Name, Path: e.Path, Kind: fileKinds[e.Kind], Size: e.Size, Modified: timestamp(e.Modified),
			Git: e.Git, Staged: e.Staged, Hidden: e.Hidden, Ignored: e.Ignored, AgentRule: e.AgentRule,
			ReadOnly: e.ReadOnly,
		})
	}
	return ok(res)
}

func (h fileService) ReadFile(ctx context.Context, r req[pb.ReadFileRequest]) (*connect.Response[pb.ReadFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	f, err := w.ReadFile(r.Msg.Path)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.ReadFileResponse{Path: f.Path, Text: f.Text, Version: f.Version, Size: f.Size, Binary: f.Binary, TooLarge: f.TooLarge, AgentRule: f.AgentRule, ReadOnly: f.ReadOnly})
}

func (h fileService) ReadPreview(ctx context.Context, r req[pb.ReadPreviewRequest]) (*connect.Response[pb.ReadPreviewResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	mime, data, err := w.ReadPreview(r.Msg.Path)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.ReadPreviewResponse{Path: r.Msg.Path, Mime: mime, Data: data})
}

func (h fileService) WriteFile(ctx context.Context, r req[pb.WriteFileRequest]) (*connect.Response[pb.WriteFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	v, err := w.WriteFile(ctx, r.Msg.Path, r.Msg.Text, r.Msg.Version)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.WriteFileResponse{Version: v})
}

func (h fileService) WriteBinaryFile(ctx context.Context, r req[pb.WriteBinaryFileRequest]) (*connect.Response[pb.WriteBinaryFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	v, err := w.WriteBinaryFile(ctx, r.Msg.Path, r.Msg.Data, r.Msg.Version)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.WriteBinaryFileResponse{Version: v})
}

func (h fileService) UploadFile(ctx context.Context, r req[pb.UploadFileRequest]) (*connect.Response[pb.UploadFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	id, v, err := w.UploadFile(ctx, r.Msg.Path, r.Msg.UploadId, r.Msg.Data, r.Msg.Done, r.Msg.Replace)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.UploadFileResponse{UploadId: id, Version: v})
}

func (h fileService) CreateFolder(ctx context.Context, r req[pb.CreateFolderRequest]) (*connect.Response[pb.CreateFolderResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.CreateFolder(r.Msg.Path); err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.CreateFolderResponse{})
}

func (h fileService) RenameFile(ctx context.Context, r req[pb.RenameFileRequest]) (*connect.Response[pb.RenameFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.RenameFile(ctx, r.Msg.From, r.Msg.To); err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.RenameFileResponse{})
}

func (h fileService) DeleteFile(ctx context.Context, r req[pb.DeleteFileRequest]) (*connect.Response[pb.DeleteFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if r.Msg.Undoable {
		id, err := w.TrashFile(ctx, r.Msg.Path)
		if err != nil {
			return nil, fileError(err)
		}
		return ok(&pb.DeleteFileResponse{RestoreId: id})
	}
	if err := w.DeleteFile(ctx, r.Msg.Path); err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.DeleteFileResponse{})
}

func (h fileService) RestoreFile(ctx context.Context, r req[pb.RestoreFileRequest]) (*connect.Response[pb.RestoreFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.RestoreFile(ctx, r.Msg.RestoreId, r.Msg.Path); err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.RestoreFileResponse{})
}

func (h fileService) CopyFile(ctx context.Context, r req[pb.CopyFileRequest]) (*connect.Response[pb.CopyFileResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	if err := w.CopyFile(ctx, r.Msg.From, r.Msg.To); err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.CopyFileResponse{})
}

var gitActions = map[pb.GitAction]engine.GitAction{
	pb.GitAction_GIT_ACTION_STAGE:    engine.GitStage,
	pb.GitAction_GIT_ACTION_UNSTAGE:  engine.GitUnstage,
	pb.GitAction_GIT_ACTION_DISCARD:  engine.GitDiscard,
	pb.GitAction_GIT_ACTION_IGNORE:   engine.GitIgnore,
	pb.GitAction_GIT_ACTION_UNIGNORE: engine.GitUnignore,
}

func (h fileService) GitFileAction(ctx context.Context, r req[pb.GitFileActionRequest]) (*connect.Response[pb.GitFileActionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	action, known := gitActions[r.Msg.Action]
	if !known {
		return nil, invalid(errors.New("action is required"))
	}
	if err := w.GitFileAction(ctx, r.Msg.Path, action); err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.GitFileActionResponse{})
}

func (h fileService) GetFileHistory(ctx context.Context, r req[pb.GetFileHistoryRequest]) (*connect.Response[pb.GetFileHistoryResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	revs, more, err := w.History(ctx, r.Msg.Path, int(r.Msg.Limit), int(r.Msg.Skip))
	if err != nil {
		return nil, fileError(err)
	}
	out := &pb.GetFileHistoryResponse{More: more}
	for _, rev := range revs {
		out.Revisions = append(out.Revisions, &pb.FileRevision{
			Commit: rev.Commit, Short: rev.Short, Author: rev.Author, Email: rev.Email, When: timestamp(rev.When), Subject: rev.Subject, Path: rev.Path,
			Parents: rev.Parents, Added: int32(rev.Added), Removed: int32(rev.Removed), Files: int32(rev.Files),
		})
	}
	return ok(out)
}

func (h fileService) GetFileRevisionDiff(ctx context.Context, r req[pb.GetFileRevisionDiffRequest]) (*connect.Response[pb.GetFileRevisionDiffResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	against := map[pb.RevisionDiff]engine.DiffAgainst{
		pb.RevisionDiff_REVISION_DIFF_UNSPECIFIED: engine.AgainstNow,
		pb.RevisionDiff_REVISION_DIFF_NOW:         engine.AgainstNow,
		pb.RevisionDiff_REVISION_DIFF_PARENT:      engine.AgainstParent,
		pb.RevisionDiff_REVISION_DIFF_OTHER:       engine.AgainstOther,
	}[r.Msg.Against]
	diff, truncated, err := w.RevisionDiff(ctx, r.Msg.Path, r.Msg.Commit, r.Msg.OtherCommit, against)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.GetFileRevisionDiffResponse{Diff: diff, Truncated: truncated})
}

func (h fileService) RestoreFileRevision(ctx context.Context, r req[pb.RestoreFileRevisionRequest]) (*connect.Response[pb.RestoreFileRevisionResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	version, files, err := w.Restore(ctx, r.Msg.Path, r.Msg.Commit, r.Msg.Version, r.Msg.Preview)
	if err != nil {
		return nil, fileError(err)
	}
	out := &pb.RestoreFileRevisionResponse{Version: version}
	for _, f := range files {
		out.Files = append(out.Files, &pb.RestoredFile{Path: f.Path, Recreated: f.Recreated})
	}
	return ok(out)
}

func (h fileService) RenderDocx(ctx context.Context, r req[pb.RenderDocxRequest]) (*connect.Response[pb.RenderDocxResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	diagrams := map[string]engine.Diagram{}
	for _, d := range r.Msg.Diagrams {
		diagrams[strings.TrimSpace(d.Source)] = engine.Diagram{PNG: d.Png, Width: int(d.Width)}
	}
	data, err := w.RenderDocx(r.Msg.Path, r.Msg.Markdown, diagrams)
	if errors.Is(err, docx.ErrNotText) {
		return nil, invalid(err)
	}
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.RenderDocxResponse{Data: data})
}

func (h fileService) FindFiles(ctx context.Context, r req[pb.FindFilesRequest]) (*connect.Response[pb.FindFilesResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	paths, err := w.FindPaths(ctx, r.Msg.Query, int(r.Msg.Limit), r.Msg.Folders, r.Msg.Extensions...)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.FindFilesResponse{Paths: paths, Truncated: w.FilesTruncated()})
}

func (h fileService) ReadTable(ctx context.Context, r req[pb.ReadTableRequest]) (*connect.Response[pb.ReadTableResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	q := engine.TableQuery{Path: r.Msg.Path, Sheet: r.Msg.Sheet, Search: r.Msg.Search, SortColumn: int(r.Msg.SortColumn), Desc: r.Msg.Descending, Offset: int(r.Msg.Offset), Limit: int(r.Msg.Limit), Filters: map[int]string{}}
	for _, f := range r.Msg.Filters {
		q.Filters[int(f.Column)] = f.Expr
	}
	page, err := w.ReadTable(ctx, q)
	if err != nil {
		return nil, fileError(err)
	}
	out := &pb.ReadTableResponse{
		Matched:     int32(page.Matched),
		Total:       int32(page.Total),
		Sorted:      page.Sorted,
		Latin1:      page.Latin1,
		Sheets:      page.Sheets,
		ActiveSheet: page.ActiveSheet,
		Version:     page.Version,
		Editable:    page.Editable,
	}
	for _, c := range page.Columns {
		out.Columns = append(out.Columns, &pb.TableColumn{
			Name:     c.Name,
			Kind:     c.Kind,
			Empty:    int32(c.Empty),
			Min:      c.Min,
			Max:      c.Max,
			Intent:   c.Intent,
			Distinct: int32(c.Distinct),
			Sum:      c.Sum,
			Mean:     c.Mean,
		})
	}
	for _, row := range page.Rows {
		out.Rows = append(out.Rows, &pb.TableRow{Number: int32(row.Number), Cells: row.Cells, Formulas: row.Formulas, Formats: row.Formats})
	}
	return ok(out)
}

var tableEditOps = map[pb.TableEditOp]engine.TableEditOp{
	pb.TableEditOp_TABLE_EDIT_OP_UPDATE_CELL:   engine.TableEditUpdateCell,
	pb.TableEditOp_TABLE_EDIT_OP_INSERT_ROW:    engine.TableEditInsertRow,
	pb.TableEditOp_TABLE_EDIT_OP_DELETE_ROWS:   engine.TableEditDeleteRows,
	pb.TableEditOp_TABLE_EDIT_OP_ADD_COLUMN:    engine.TableEditAddColumn,
	pb.TableEditOp_TABLE_EDIT_OP_RENAME_COLUMN: engine.TableEditRenameColumn,
	pb.TableEditOp_TABLE_EDIT_OP_FORMAT_CELLS:  engine.TableEditFormatCells,
}

func (h fileService) EditTable(ctx context.Context, r req[pb.EditTableRequest]) (*connect.Response[pb.EditTableResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	edits := make([]engine.TableEdit, 0, len(r.Msg.Edits))
	for _, e := range r.Msg.Edits {
		op, known := tableEditOps[e.Op]
		if !known {
			return nil, invalid(errors.New("edit op is required"))
		}
		rows := make([]int, len(e.Rows))
		for i, rn := range e.Rows {
			rows[i] = int(rn)
		}
		cols := make([]int, len(e.Columns))
		for i, cn := range e.Columns {
			cols[i] = int(cn)
		}
		edits = append(edits, engine.TableEdit{
			Op:      op,
			Row:     int(e.Row),
			Col:     int(e.Column),
			Value:   e.Value,
			Values:  e.Values,
			Rows:    rows,
			Columns: cols,
			Name:    e.Name,
		})
	}
	v, err := w.EditTable(ctx, engine.EditTableQuery{
		Path:    r.Msg.Path,
		Sheet:   r.Msg.Sheet,
		Version: r.Msg.Version,
		Edits:   edits,
	})
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.EditTableResponse{Version: v})
}

func (h fileService) AggregateTable(ctx context.Context, r req[pb.AggregateTableRequest]) (*connect.Response[pb.AggregateTableResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	q := engine.TableAggregateQuery{
		Path:       r.Msg.Path,
		Sheet:      r.Msg.Sheet,
		Search:     r.Msg.Search,
		Filters:    map[int]string{},
		TimeBucket: r.Msg.TimeBucket,
		Limit:      int(r.Msg.Limit),
	}
	for _, f := range r.Msg.Filters {
		q.Filters[int(f.Column)] = f.Expr
	}
	for _, g := range r.Msg.GroupBy {
		q.GroupBy = append(q.GroupBy, int(g))
	}
	for _, m := range r.Msg.Measures {
		q.Measures = append(q.Measures, engine.TableAggregateMeasure{Col: int(m.Column), Op: m.Op})
	}
	res, err := w.AggregateTable(ctx, q)
	if err != nil {
		return nil, fileError(err)
	}
	out := &pb.AggregateTableResponse{
		Columns:   res.Columns,
		Total:     int32(res.Total),
		Matched:   int32(res.Matched),
		Truncated: res.Truncated,
	}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, &pb.AggregateRow{Cells: row})
	}
	return ok(out)
}

func toXlsxChart(c *pb.XlsxChart) *xlsx.ChartSpec {
	if c == nil {
		return nil
	}
	series := make([]int, len(c.SeriesColumns))
	for i, s := range c.SeriesColumns {
		series[i] = int(s)
	}
	return &xlsx.ChartSpec{
		Type:          c.Type,
		Title:         c.Title,
		CategoriesCol: int(c.CategoriesColumn),
		SeriesCols:    series,
		PNG:           c.Png,
	}
}

func (h fileService) ExportTable(ctx context.Context, r req[pb.ExportTableRequest]) (*connect.Response[pb.ExportTableResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	q := engine.ExportTableQuery{
		Path:       r.Msg.Path,
		Sheet:      r.Msg.Sheet,
		Search:     r.Msg.Search,
		Filters:    map[int]string{},
		SortColumn: int(r.Msg.SortColumn),
		Desc:       r.Msg.Descending,
		Format:     r.Msg.Format,
		Output:     r.Msg.Output,
		Overwrite:  r.Msg.Overwrite,
		Chart:      toXlsxChart(r.Msg.Chart),
	}
	for _, f := range r.Msg.Filters {
		q.Filters[int(f.Column)] = f.Expr
	}
	res, err := w.ExportTable(ctx, q)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.ExportTableResponse{Data: res.Data, Path: res.Path, Version: res.Version})
}

func (h fileService) RenderXlsx(ctx context.Context, r req[pb.RenderXlsxRequest]) (*connect.Response[pb.RenderXlsxResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	var sheets []xlsx.Sheet
	for _, s := range r.Msg.Sheets {
		cols := make([]xlsx.Column, len(s.Columns))
		for i, c := range s.Columns {
			cols[i] = xlsx.Column{Name: c.Name, Type: xlsx.ColumnType(c.Type)}
		}
		rows := make([][]any, len(s.Rows))
		for i, row := range s.Rows {
			cells := make([]any, len(row.Cells))
			for j, v := range row.Cells {
				cells[j] = v
			}
			rows[i] = cells
		}
		var charts []xlsx.ChartSpec
		for _, ch := range s.Charts {
			if xc := toXlsxChart(ch); xc != nil {
				charts = append(charts, *xc)
			}
		}
		sheets = append(sheets, xlsx.Sheet{
			Name:         s.Name,
			Columns:      cols,
			Rows:         rows,
			FreezeHeader: s.FreezeHeader,
			AutoFilter:   s.AutoFilter,
			Charts:       charts,
		})
	}
	data, err := w.RenderXlsx(sheets, r.Msg.Markdown)
	if err != nil {
		return nil, fileError(err)
	}
	return ok(&pb.RenderXlsxResponse{Data: data})
}

func (h fileService) StatFiles(ctx context.Context, r req[pb.StatFilesRequest]) (*connect.Response[pb.StatFilesResponse], error) {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return nil, err
	}
	return ok(&pb.StatFilesResponse{Versions: w.StatFiles(r.Msg.Paths)})
}

func (h fileService) WatchFiles(ctx context.Context, r req[pb.WatchFilesRequest], stream *connect.ServerStream[pb.WatchFilesResponse]) error {
	w, err := h.s.workspace(ctx, r.Msg.Workspace)
	if err != nil {
		return err
	}
	return w.WatchFolders(ctx, r.Msg.Folders, func(c engine.FolderChanges) error {
		return stream.Send(&pb.WatchFilesResponse{Folders: c.Folders, Polling: c.Polling})
	})
}
