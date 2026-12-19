/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

import { lazy, Suspense, useCallback, useEffect, useMemo, useState } from "react";
import {
  mdiAlertCircleOutline,
  mdiChevronLeft,
  mdiChevronRight,
  mdiExport,
  mdiFileDelimitedOutline,
  mdiFileExcelBoxOutline,
  mdiFilterRemoveOutline,
  mdiMagnify,
  mdiRedo,
  mdiUndo,
} from "@mdi/js";
import { create } from "@bufbuild/protobuf";
import { Button, Icon, IconButton, Menu, Segmented, useSnackbar } from "@blitz/webui";
import { files } from "../api";
import { message, reason } from "../errors";
import { TableEditOp, TableEditSchema, type ReadTableResponse, type TableEdit } from "../gen/blitz/v1/file_pb";
import { t } from "../i18n";
import { DataGrid, type GridColumn, type GridEdit } from "../tables/DataGrid";
import { activeFilters, offsetFor, pageRange, pageSize, rowOfLine, type Sort } from "./table";

const TableChartPanel = lazy(() => import("../charts/TableChartPanel").then((m) => ({ default: m.TableChartPanel })));

const tableViewCache = new Map<string, { sheet: string; mode: "table" | "chart" }>();
const tableViewCacheMax = 64;

function saveTableViewCache(key: string, val: { sheet: string; mode: "table" | "chart" }) {
  if (!tableViewCache.has(key) && tableViewCache.size >= tableViewCacheMax) {
    tableViewCache.delete(tableViewCache.keys().next().value!);
  }
  tableViewCache.set(key, val);
}

function toProtoEdit(e: GridEdit): TableEdit {
  switch (e.op) {
    case "update_cell":
      return create(TableEditSchema, { op: TableEditOp.UPDATE_CELL, row: e.row, column: e.col, value: e.value });
    case "insert_row":
      return create(TableEditSchema, { op: TableEditOp.INSERT_ROW, row: e.row, values: e.values });
    case "delete_rows":
      return create(TableEditSchema, { op: TableEditOp.DELETE_ROWS, rows: e.rows });
    case "add_column":
      return create(TableEditSchema, { op: TableEditOp.ADD_COLUMN, name: e.name });
    case "rename_column":
      return create(TableEditSchema, { op: TableEditOp.RENAME_COLUMN, column: e.col, name: e.name });
    case "format_cells":
      return create(TableEditSchema, { op: TableEditOp.FORMAT_CELLS, rows: e.rows, columns: e.cols, value: e.value });
  }
}

function downloadBytes(data: Uint8Array, filename: string, mime: string) {
  const blob = new Blob([new Uint8Array(data)], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

/**
 * Interactive workspace table viewer & inline editor (TAB-01..TAB-09, XLS-04, VIZ-04).
 */
export function TableView({
  dir,
  path,
  line,
  dirtySource = false,
  onEdited,
}: {
  dir: string;
  path: string;
  line?: number;
  dirtySource?: boolean;
  onEdited?: () => void;
}) {
  const snack = useSnackbar();
  const focus = rowOfLine(line);
  const viewKey = `${dir}::${path}`;
  const initialView = tableViewCache.get(viewKey);
  const [sheet, setSheetState] = useState(initialView?.sheet ?? "");
  const [search, setSearch] = useState("");
  const [filters, setFilters] = useState<Record<number, string>>({});
  const [sort, setSort] = useState<Sort | null>(null);
  const [offset, setOffset] = useState(focus ? offsetFor(focus) : 0);
  const [page, setPage] = useState<ReadTableResponse>();
  const [error, setError] = useState("");
  const [conflict, setConflict] = useState(false);
  const [busy, setBusy] = useState(false);
  const [mode, setModeState] = useState<"table" | "chart">(initialView?.mode ?? "table");
  const [reloadTick, setReloadTick] = useState(0);
  const [undoStack, setUndoStack] = useState<GridEdit[][]>([]);
  const [redoStack, setRedoStack] = useState<GridEdit[][]>([]);

  const setSheet = useCallback(
    (next: string) => {
      setSheetState(next);
      const cur = tableViewCache.get(viewKey) ?? { sheet: "", mode: "table" as const };
      saveTableViewCache(viewKey, { ...cur, sheet: next });
    },
    [viewKey],
  );
  const setMode = useCallback(
    (next: "table" | "chart") => {
      setModeState(next);
      const cur = tableViewCache.get(viewKey) ?? { sheet: "", mode: "table" as const };
      saveTableViewCache(viewKey, { ...cur, mode: next });
    },
    [viewKey],
  );

  // Restore sheet/mode and reset undo stacks when switching files.
  useEffect(() => {
    const saved = tableViewCache.get(viewKey);
    setSheetState(saved?.sheet ?? "");
    setModeState(saved?.mode ?? "table");
    setUndoStack([]);
    setRedoStack([]);
    setConflict(false);
  }, [viewKey]);

  useEffect(() => {
    let live = true;
    const timer = setTimeout(() => {
      setBusy(true);
      files
        .readTable({
          workspace: dir,
          path,
          sheet,
          search,
          filters: activeFilters(filters),
          sortColumn: sort ? sort.column + 1 : 0,
          descending: sort?.desc ?? false,
          offset,
          limit: pageSize,
        })
        .then(
          (r) => {
            if (!live) return;
            setPage(r);
            setError("");
            setConflict(false);
          },
          (e) => live && setError(message(e)),
        )
        .finally(() => live && setBusy(false));
    }, 200);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [dir, path, sheet, search, filters, sort, offset, reloadTick]);

  const ask = <T,>(set: (v: T) => void) => (v: T) => (set(v), setOffset(0));
  const setSearchAt = ask(setSearch);
  const setFilter = (col: number, expr: string) => ask(setFilters)({ ...filters, [col]: expr });

  const columns: GridColumn[] = useMemo(
    () =>
      (page?.columns ?? []).map((c) => ({
        name: c.name,
        kind: c.kind || "text",
        empty: c.empty,
        distinct: c.distinct,
        min: c.min,
        max: c.max,
        sum: c.sum,
        mean: c.mean,
        intent: c.intent,
      })),
    [page?.columns],
  );
  const rows = page?.rows ?? [];
  const matched = page?.matched ?? 0;
  const filtered = !!search.trim() || activeFilters(filters).length > 0;
  const editable = !!page?.editable && !dirtySource && !conflict;

  const inverseOf = useCallback(
    (edits: GridEdit[]): GridEdit[] | null => {
      const inv: GridEdit[] = [];
      for (const e of edits) {
        if (e.op === "update_cell") {
          const row = rows.find((r) => r.number === e.row);
          if (!row) return null;
          inv.unshift({ op: "update_cell", row: e.row, col: e.col, value: row.formulas?.[e.col] || row.cells[e.col] || "" });
        } else if (e.op === "rename_column") {
          const col = columns[e.col];
          if (!col) return null;
          inv.unshift({ op: "rename_column", col: e.col, name: col.name });
        } else if (e.op === "format_cells") {
          for (const rn of e.rows) {
            const row = rows.find((r) => r.number === rn);
            if (!row) return null;
            for (const c of e.cols) {
              const prevFmt = row.formats?.[c] || '{"num_fmt":"general","bold":false,"italic":false,"align":"default"}';
              inv.unshift({ op: "format_cells", rows: [rn], cols: [c], value: prevFmt });
            }
          }
        } else {
          return null;
        }
      }
      return inv;
    },
    [rows, columns],
  );

  const commitEdits = useCallback(
    async (edits: GridEdit[], recordHistory = true) => {
      if (!page) return;
      const inv = recordHistory ? inverseOf(edits) : null;
      try {
        await files.editTable({
          workspace: dir,
          path,
          sheet: page.activeSheet || sheet,
          version: page.version,
          edits: edits.map(toProtoEdit),
        });
        if (recordHistory) {
          if (inv) setUndoStack((s) => [...s.slice(-24), inv]);
          else setUndoStack([]);
          setRedoStack([]);
        }
        if (edits.some((e) => e.op === "insert_row" && e.row < 1) && page.total >= pageSize) {
          setOffset(Math.floor(page.total / pageSize) * pageSize);
        }
        setReloadTick((n) => n + 1);
        onEdited?.();
      } catch (e) {
        if (reason(e) === "FILE_CHANGED") {
          setConflict(true);
        } else {
          snack(message(e), { error: true });
        }
      }
    },
    [page, dir, path, sheet, inverseOf, onEdited, snack],
  );

  const undo = async () => {
    const last = undoStack[undoStack.length - 1];
    if (!last) return;
    const inv = inverseOf(last);
    setUndoStack((s) => s.slice(0, -1));
    if (inv) setRedoStack((s) => [...s, inv]);
    await commitEdits(last, false);
  };

  const redo = async () => {
    const next = redoStack[redoStack.length - 1];
    if (!next) return;
    const inv = inverseOf(next);
    setRedoStack((s) => s.slice(0, -1));
    if (inv) setUndoStack((s) => [...s, inv]);
    await commitEdits(next, false);
  };

  const exportFile = async (
    format: "xlsx" | "csv",
    chart?: { type: string; title: string; categoriesColumn: number; seriesColumns: number[]; png?: Uint8Array },
  ) => {
    try {
      const res = await files.exportTable({
        workspace: dir,
        path,
        sheet: page?.activeSheet || sheet,
        search,
        filters: activeFilters(filters),
        sortColumn: sort ? sort.column + 1 : 0,
        descending: sort?.desc ?? false,
        format,
        ...(chart ? { chart } : {}),
      });
      const base = path.slice(path.lastIndexOf("/") + 1).replace(/\.[^.]+$/, "");
      downloadBytes(res.data, `${base}.${format}`, format === "xlsx" ? "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" : "text/csv");
      snack(t("desktop.table.exported", { format: format.toUpperCase() }));
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  return (
    <div className="preview table-view" aria-busy={busy}>
      {conflict && (
        <div className="editor-bar warn" role="alert">
          <Icon path={mdiAlertCircleOutline} size="sm" />
          <span className="spacer">{t("desktop.files.conflict")}</span>
          <Button small onClick={() => setReloadTick((n) => n + 1)}>
            {t("desktop.files.reload")}
          </Button>
        </div>
      )}
      {dirtySource && (
        <div className="editor-bar warn" role="status">
          <Icon path={mdiAlertCircleOutline} size="sm" />
          <span className="spacer">{t("desktop.table.dirty_source")}</span>
        </div>
      )}
      <div className="table-bar">
        <span className="table-search">
          <Icon path={mdiMagnify} size="sm" />
          <input className="input" value={search} placeholder={t("desktop.table.search")} aria-label={t("desktop.table.search")} onChange={(e) => setSearchAt(e.target.value)} />
        </span>
        <span className="t-body-sm muted">
          {page && (filtered ? t("desktop.table.matched", { matched: matched.toLocaleString(), total: page.total.toLocaleString() }) : t("desktop.table.rows", { total: page.total.toLocaleString() }))}
          {page?.latin1 && <span className="chip static table-badge">{t("desktop.table.latin1")}</span>}
        </span>
        {filtered && <IconButton icon={mdiFilterRemoveOutline} label={t("desktop.table.clear")} small onClick={() => (setSearch(""), setFilters({}), setOffset(0))} />}
        <span className="spacer" />
        {editable && (
          <>
            <IconButton icon={mdiUndo} label={t("desktop.table.undo")} small disabled={undoStack.length === 0} onClick={() => void undo()} />
            <IconButton icon={mdiRedo} label={t("desktop.table.redo")} small disabled={redoStack.length === 0} onClick={() => void redo()} />
          </>
        )}
        <Segmented<"table" | "chart">
          small
          label={t("desktop.table.mode")}
          value={mode}
          onChange={setMode}
          options={[
            { value: "table", label: t("desktop.table.mode_table") },
            { value: "chart", label: t("desktop.table.mode_chart") },
          ]}
        />
        <Menu
          trigger={(props) => <IconButton {...props} icon={mdiExport} label={t("desktop.files.export")} small />}
          placement="down end"
          items={[
            { label: t("desktop.table.export_xlsx"), icon: mdiFileExcelBoxOutline, onSelect: () => void exportFile("xlsx") },
            { label: t("desktop.table.export_csv"), icon: mdiFileDelimitedOutline, onSelect: () => void exportFile("csv") },
          ]}
        />
        {mode === "table" && (
          <span className="table-pages t-body-sm">
            <IconButton icon={mdiChevronLeft} label={t("desktop.table.previous")} small disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - pageSize))} />
            <span className="muted">{pageRange(offset, rows.length)}</span>
            <IconButton icon={mdiChevronRight} label={t("desktop.table.next")} small disabled={offset + rows.length >= matched} onClick={() => setOffset(offset + pageSize)} />
          </span>
        )}
      </div>
      {error && <p className="error-text t-body-sm table-note">{error}</p>}
      {page && sort && !page.sorted && <p className="t-body-sm muted table-note">{t("desktop.table.too_many_to_sort")}</p>}
      {mode === "chart" ? (
        <Suspense fallback={<p className="t-body-sm muted table-note">{t("desktop.checking")}</p>}>
          <TableChartPanel
            columns={columns}
            rows={rows}
            totalRows={page?.total ?? rows.length}
            dir={dir}
            path={path}
            sheet={page?.activeSheet || sheet}
            search={search}
            filters={filters}
            onExportWithChart={(ch) => void exportFile("xlsx", ch)}
          />
        </Suspense>
      ) : (
        <DataGrid
          columns={columns}
          rows={rows}
          sort={sort}
          onSortChange={(s) => (setSort(s), setOffset(0))}
          filters={filters}
          onFilterChange={setFilter}
          showColumnLetters
          rowNumberOffset={page && page.sheets.length > 0 ? 1 : 0}
          supportsFormatting={page ? page.sheets.length > 0 : false}
          focusRow={focus}
          editable={editable}
          onEdit={(edits) => commitEdits(edits, true)}
        />
      )}
      {page && page.sheets.length > 0 && (
        <div className="table-sheets row" role="tablist" aria-label={t("desktop.table.sheet_tabs")}>
          {page.sheets.map((s) => (
            <button
              key={s}
              type="button"
              role="tab"
              aria-selected={(page.activeSheet || sheet) === s}
              className={`sheet-tab ${(page.activeSheet || sheet) === s ? "active" : ""}`}
              onClick={() => {
                setSheet(s);
                setOffset(0);
                setUndoStack([]);
                setRedoStack([]);
              }}
            >
              {s}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
