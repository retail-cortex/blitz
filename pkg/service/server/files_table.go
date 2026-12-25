// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/engine"
	"github.com/retail-cortex/blitz/pkg/xlsx"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
)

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
