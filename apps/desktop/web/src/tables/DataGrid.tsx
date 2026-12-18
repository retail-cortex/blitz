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

// Shared interactive data grid used across workspace table files (TableView),
// query results (DataTableView), and Markdown tables (TAB-04, TAB-09).

import { useCallback, useEffect, useMemo, useRef, useState, type ClipboardEvent, type CSSProperties, type KeyboardEvent } from "react";
import { mdiArrowDown, mdiArrowUp, mdiContentCopy, mdiDeleteOutline, mdiFunctionVariant, mdiPlus, mdiTableColumnPlusAfter } from "@mdi/js";
import { Icon, IconButton, useSnackbar } from "@blitz/webui";
import { nextSort, type Sort } from "../files/table";
import { t } from "../i18n";
import { columnLetter, parseClipboardBlock, serializeDelimited, serializeMarkdownTable } from "./clientTable";
import {
  applyFormulaSuggestion,
  formatCellWithStyle,
  generateFillValue,
  getFormulaSuggestions,
  parseCellFormat,
  serializeCellFormat,
  type CellFormat,
  type FormulaSuggestion,
} from "./formula";
import { FormatToolbar } from "./FormatToolbar";
import { FormulaSuggest } from "./FormulaSuggest";

/** Column definition and optional summary statistics for DataGrid. */
export interface GridColumn {
  name: string;
  kind: string;
  empty?: number;
  distinct?: number;
  min?: number;
  max?: number;
  sum?: number;
  mean?: number;
  intent?: string;
  length?: bigint;
}

/** One row displayed by DataGrid with its 1-based row number. */
export interface GridRow {
  number: number; // 1-based row number
  cells: string[];
  formulas?: readonly string[];
  formats?: readonly string[];
}

/** Batched table mutation emitted by inline editing in DataGrid. */
export type GridEdit =
  | { op: "update_cell"; row: number; col: number; value: string }
  | { op: "insert_row"; row: number; values: string[] }
  | { op: "delete_rows"; rows: number[] }
  | { op: "add_column"; name: string }
  | { op: "rename_column"; col: number; name: string }
  | { op: "format_cells"; rows: number[]; cols: number[]; value: string };

/** Props for the shared interactive DataGrid component. */
export interface DataGridProps {
  columns: readonly GridColumn[];
  rows: readonly GridRow[];
  sort: Sort | null;
  onSortChange?: (sort: Sort | null) => void;
  filters?: Record<number, string>;
  onFilterChange?: (col: number, expr: string) => void;
  showFilters?: boolean;
  showColumnLetters?: boolean;
  rowNumberOffset?: number;
  supportsFormatting?: boolean;
  focusRow?: number;
  editable?: boolean;
  onEdit?: (edits: GridEdit[]) => Promise<void> | void;
  emptyMessage?: string;
}

interface Coord {
  rIdx: number;
  cIdx: number;
}

interface Bounds {
  rMin: number;
  rMax: number;
  cMin: number;
  cMax: number;
}

const isNumericKind = (kind: string) => kind === "number" || kind === "integer";

function columnStatsTitle(c: GridColumn): string {
  const parts: string[] = [];
  if (c.intent) parts.push(c.intent);
  if (c.distinct !== undefined && c.distinct > 0) parts.push(t("desktop.table.stat.distinct", { count: c.distinct.toLocaleString() }));
  if (c.empty !== undefined && c.empty > 0) parts.push(t("desktop.table.stat.empty", { count: c.empty.toLocaleString() }));
  if (isNumericKind(c.kind) && c.min !== undefined && c.max !== undefined && (c.min !== 0 || c.max !== 0)) {
    parts.push(t("desktop.table.stat.range", { min: c.min.toLocaleString(), max: c.max.toLocaleString() }));
  }
  if (isNumericKind(c.kind) && c.mean !== undefined && c.mean !== 0) {
    parts.push(t("desktop.table.stat.mean", { mean: Number(c.mean.toFixed(2)).toLocaleString() }));
  }
  return parts.join(" · ");
}

function computeFillBounds(sel: Bounds, target: Coord): { axis: "row" | "col"; bounds: Bounds } | null {
  const drDown = target.rIdx - sel.rMax;
  const drUp = sel.rMin - target.rIdx;
  const dcRight = target.cIdx - sel.cMax;
  const dcLeft = sel.cMin - target.cIdx;
  const maxVert = Math.max(drDown, drUp);
  const maxHoriz = Math.max(dcRight, dcLeft);
  if (maxVert <= 0 && maxHoriz <= 0) return null;
  if (maxVert >= maxHoriz) {
    return drDown > 0
      ? { axis: "row", bounds: { rMin: sel.rMax + 1, rMax: target.rIdx, cMin: sel.cMin, cMax: sel.cMax } }
      : { axis: "row", bounds: { rMin: target.rIdx, rMax: sel.rMin - 1, cMin: sel.cMin, cMax: sel.cMax } };
  }
  return dcRight > 0
    ? { axis: "col", bounds: { rMin: sel.rMin, rMax: sel.rMax, cMin: sel.cMax + 1, cMax: target.cIdx } }
    : { axis: "col", bounds: { rMin: sel.rMin, rMax: sel.rMax, cMin: target.cIdx, cMax: sel.cMin - 1 } };
}

function inBounds(b: Bounds | null, rIdx: number, cIdx: number): boolean {
  return !!b && rIdx >= b.rMin && rIdx <= b.rMax && cIdx >= b.cMin && cIdx <= b.cMax;
}

/** Shared interactive data grid with sorting, filtering, stats, copy, and inline editing. */
export function DataGrid({
  columns,
  rows,
  sort,
  onSortChange,
  filters,
  onFilterChange,
  showFilters = true,
  showColumnLetters = false,
  rowNumberOffset = 0,
  supportsFormatting = false,
  focusRow,
  editable = false,
  onEdit,
  emptyMessage,
}: DataGridProps) {
  const snack = useSnackbar();
  const focusedRef = useRef<HTMLTableRowElement>(null);
  const cellInputRef = useRef<HTMLInputElement>(null);
  const formulaInputRef = useRef<HTMLInputElement>(null);
  const pendingSelectEndRef = useRef(false);

  const [selected, setSelected] = useState<Coord | null>(null);
  const [rangeEnd, setRangeEnd] = useState<Coord | null>(null);
  const [editing, setEditing] = useState<{ rIdx: number; cIdx: number; draft: string; cursor: number } | null>(null);
  const [formulaDraft, setFormulaDraft] = useState("");
  const [formulaCursor, setFormulaCursor] = useState(0);
  const [formulaFocused, setFormulaFocused] = useState(false);
  const [suggestIdx, setSuggestIdx] = useState(0);
  const [suggestDismissed, setSuggestDismissed] = useState(false);
  const [fillTarget, setFillTarget] = useState<Coord | null>(null);
  const [addingCol, setAddingCol] = useState(false);
  const [newColName, setNewColName] = useState("");
  const [renamingCol, setRenamingCol] = useState<{ col: number; draft: string } | null>(null);

  useEffect(() => {
    focusedRef.current?.scrollIntoView({ block: "center" });
  }, [rows, focusRow]);

  useEffect(() => {
    if (pendingSelectEndRef.current && rows.length > 0) {
      pendingSelectEndRef.current = false;
      const coord = { rIdx: rows.length - 1, cIdx: 0 };
      setSelected(coord);
      setRangeEnd(null);
    }
  }, [rows]);

  const cellInputValue = useCallback(
    (rIdx: number, cIdx: number) => {
      const row = rows[rIdx];
      if (!row) return "";
      return row.formulas?.[cIdx] || row.cells[cIdx] || "";
    },
    [rows],
  );

  useEffect(() => {
    if (!selected) {
      setFormulaDraft("");
      return;
    }
    const v = cellInputValue(selected.rIdx, selected.cIdx);
    setFormulaDraft(v);
    setFormulaCursor(v.length);
  }, [selected, cellInputValue]);

  const selBounds: Bounds | null = useMemo(() => {
    if (!selected) return null;
    const end = rangeEnd ?? selected;
    return {
      rMin: Math.min(selected.rIdx, end.rIdx),
      rMax: Math.max(selected.rIdx, end.rIdx),
      cMin: Math.min(selected.cIdx, end.cIdx),
      cMax: Math.max(selected.cIdx, end.cIdx),
    };
  }, [selected, rangeEnd]);

  const fillInfo = useMemo(() => {
    if (!selBounds || !fillTarget) return null;
    return computeFillBounds(selBounds, fillTarget);
  }, [selBounds, fillTarget]);

  const executeFill = useCallback(
    async (bounds: Bounds, axis: "row" | "col") => {
      if (!selBounds || !onEdit) return;
      const edits: GridEdit[] = [];
      const srcRows = selBounds.rMax - selBounds.rMin + 1;
      const srcCols = selBounds.cMax - selBounds.cMin + 1;

      if (axis === "row") {
        const down = bounds.rMin > selBounds.rMax;
        for (let r = bounds.rMin; r <= bounds.rMax; r++) {
          const targetRow = rows[r];
          if (!targetRow) continue;
          const dist = down ? r - selBounds.rMax : r - selBounds.rMin;
          const srcOffset = ((dist % srcRows) + srcRows) % srcRows;
          const srcR = selBounds.rMin + srcOffset;
          const step = r - srcR;
          for (let c = bounds.cMin; c <= bounds.cMax; c++) {
            const srcVal = cellInputValue(srcR, c);
            edits.push({ op: "update_cell", row: targetRow.number, col: c, value: generateFillValue(srcVal, step, "row") });
          }
        }
      } else {
        const right = bounds.cMin > selBounds.cMax;
        for (let c = bounds.cMin; c <= bounds.cMax; c++) {
          const dist = right ? c - selBounds.cMax : c - selBounds.cMin;
          const srcOffset = ((dist % srcCols) + srcCols) % srcCols;
          const srcC = selBounds.cMin + srcOffset;
          const step = c - srcC;
          for (let r = bounds.rMin; r <= bounds.rMax; r++) {
            const targetRow = rows[r];
            if (!targetRow) continue;
            const srcVal = cellInputValue(r, srcC);
            edits.push({ op: "update_cell", row: targetRow.number, col: c, value: generateFillValue(srcVal, step, "col") });
          }
        }
      }
      if (edits.length > 0) {
        setRangeEnd({
          rIdx: Math.max(selBounds.rMax, bounds.rMax),
          cIdx: Math.max(selBounds.cMax, bounds.cMax),
        });
        await onEdit(edits);
      }
    },
    [selBounds, onEdit, rows, cellInputValue],
  );

  useEffect(() => {
    if (!fillTarget) return;
    const onUp = () => {
      const info = fillInfo;
      setFillTarget(null);
      if (info) void executeFill(info.bounds, info.axis);
    };
    window.addEventListener("mouseup", onUp);
    return () => window.removeEventListener("mouseup", onUp);
  }, [fillTarget, fillInfo, executeFill]);

  const columnNames = useMemo(() => columns.map((c) => c.name), [columns]);
  const cellSuggestions = useMemo(() => {
    if (!editing || suggestDismissed) return [];
    return getFormulaSuggestions(editing.draft, editing.cursor, columnNames, rows.length, rowNumberOffset);
  }, [editing, suggestDismissed, columnNames, rows.length, rowNumberOffset]);

  const barSuggestions = useMemo(() => {
    if (!formulaFocused || editing || suggestDismissed) return [];
    return getFormulaSuggestions(formulaDraft, formulaCursor, columnNames, rows.length, rowNumberOffset);
  }, [formulaFocused, editing, suggestDismissed, formulaDraft, formulaCursor, columnNames, rows.length, rowNumberOffset]);

  const acceptCellSuggestion = (s: FormulaSuggestion) => {
    if (!editing) return;
    const applied = applyFormulaSuggestion(editing.draft, editing.cursor, s);
    setEditing({ ...editing, draft: applied.text, cursor: applied.cursor });
    setSuggestIdx(0);
    setSuggestDismissed(false);
    requestAnimationFrame(() => cellInputRef.current?.setSelectionRange(applied.cursor, applied.cursor));
  };

  const acceptBarSuggestion = (s: FormulaSuggestion) => {
    const applied = applyFormulaSuggestion(formulaDraft, formulaCursor, s);
    setFormulaDraft(applied.text);
    setFormulaCursor(applied.cursor);
    setSuggestIdx(0);
    setSuggestDismissed(false);
    requestAnimationFrame(() => formulaInputRef.current?.setSelectionRange(applied.cursor, applied.cursor));
  };

  const commitCell = useCallback(async () => {
    if (!editing || !onEdit) {
      setEditing(null);
      return;
    }
    const row = rows[editing.rIdx];
    const prev = cellInputValue(editing.rIdx, editing.cIdx);
    const next = editing.draft;
    setEditing(null);
    setSuggestDismissed(false);
    if (!row || next === prev) return;
    await onEdit([{ op: "update_cell", row: row.number, col: editing.cIdx, value: next }]);
  }, [editing, onEdit, rows, cellInputValue]);

  const commitFormulaBar = useCallback(async () => {
    if (!selected || !onEdit) return;
    const row = rows[selected.rIdx];
    if (!row) return;
    const prev = cellInputValue(selected.rIdx, selected.cIdx);
    if (formulaDraft === prev) return;
    await onEdit([{ op: "update_cell", row: row.number, col: selected.cIdx, value: formulaDraft }]);
  }, [selected, onEdit, rows, cellInputValue, formulaDraft]);

  const applyFormat = useCallback(
    async (patch: CellFormat) => {
      if (!selBounds || !onEdit) return;
      const targetRows: number[] = [];
      for (let r = selBounds.rMin; r <= selBounds.rMax; r++) {
        if (rows[r]) targetRows.push(rows[r].number);
      }
      const targetCols: number[] = [];
      for (let c = selBounds.cMin; c <= selBounds.cMax; c++) {
        targetCols.push(c);
      }
      if (targetRows.length === 0 || targetCols.length === 0) return;
      await onEdit([{ op: "format_cells", rows: targetRows, cols: targetCols, value: serializeCellFormat(patch) }]);
    },
    [selBounds, onEdit, rows],
  );

  const handlePaste = useCallback(
    async (e: ClipboardEvent<HTMLTableElement>) => {
      if (!editable || !onEdit || !selected || editing) return;
      const text = e.clipboardData?.getData("text/plain");
      if (!text) return;
      const block = parseClipboardBlock(text);
      if (block.length === 0) return;
      if (block.length === 1 && block[0].length === 1 && document.activeElement?.tagName === "INPUT") return;
      e.preventDefault();
      const edits: GridEdit[] = [];
      for (let dr = 0; dr < block.length; dr++) {
        const targetRow = rows[selected.rIdx + dr];
        if (!targetRow) break;
        for (let dc = 0; dc < block[dr].length; dc++) {
          const targetCol = selected.cIdx + dc;
          if (targetCol >= columns.length) break;
          edits.push({ op: "update_cell", row: targetRow.number, col: targetCol, value: block[dr][dc] });
        }
      }
      if (edits.length > 0) await onEdit(edits);
    },
    [editable, onEdit, selected, editing, rows, columns.length],
  );

  const handleKeyDown = useCallback(
    async (e: KeyboardEvent<HTMLTableElement>) => {
      if (editing) return;
      if (!selected) return;
      const cur = e.shiftKey ? rangeEnd ?? selected : selected;
      const move = (next: Coord) => {
        if (e.shiftKey) {
          setRangeEnd(next);
        } else {
          setSelected(next);
          setRangeEnd(null);
        }
      };
      if (e.key === "ArrowDown") {
        e.preventDefault();
        move({ rIdx: Math.min(rows.length - 1, cur.rIdx + 1), cIdx: cur.cIdx });
      } else if (e.key === "ArrowUp") {
        e.preventDefault();
        move({ rIdx: Math.max(0, cur.rIdx - 1), cIdx: cur.cIdx });
      } else if (e.key === "ArrowRight" || e.key === "Tab") {
        e.preventDefault();
        const nextC = e.shiftKey && e.key === "Tab" ? Math.max(0, cur.cIdx - 1) : Math.min(columns.length - 1, cur.cIdx + 1);
        if (e.key === "Tab") {
          setSelected({ rIdx: selected.rIdx, cIdx: nextC });
          setRangeEnd(null);
        } else {
          move({ rIdx: cur.rIdx, cIdx: nextC });
        }
      } else if (e.key === "ArrowLeft") {
        e.preventDefault();
        move({ rIdx: cur.rIdx, cIdx: Math.max(0, cur.cIdx - 1) });
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "c") {
        const val = cellInputValue(selected.rIdx, selected.cIdx);
        void navigator.clipboard?.writeText(val).then(() => snack(t("desktop.copied")));
      } else if (editable && (e.key === "Enter" || e.key === "F2")) {
        e.preventDefault();
        const val = cellInputValue(selected.rIdx, selected.cIdx);
        setSuggestDismissed(false);
        setSuggestIdx(0);
        setEditing({ rIdx: selected.rIdx, cIdx: selected.cIdx, draft: val, cursor: val.length });
      }
    },
    [editing, selected, rangeEnd, rows.length, columns.length, editable, snack, cellInputValue],
  );

  const copyAll = (format: "csv" | "md") => {
    const headers = columns.map((c) => c.name);
    const body = rows.map((r) => r.cells);
    const text = format === "csv" ? serializeDelimited(headers, body, ",") : serializeMarkdownTable(headers, body);
    void navigator.clipboard?.writeText(text).then(() => snack(t("desktop.copied")));
  };

  const selectedRow = selected ? rows[selected.rIdx] : undefined;
  const currentFormat = useMemo(
    () => (selected && selectedRow ? parseCellFormat(selectedRow.formats?.[selected.cIdx]) : {}),
    [selected, selectedRow],
  );
  const selectedRef = useMemo(() => {
    if (!selBounds) return "";
    const rA = rows[selBounds.rMin];
    const rB = rows[selBounds.rMax];
    if (!rA || !rB) return "";
    const a = `${columnLetter(selBounds.cMin)}${rA.number + rowNumberOffset}`;
    if (selBounds.rMin === selBounds.rMax && selBounds.cMin === selBounds.cMax) return a;
    const b = `${columnLetter(selBounds.cMax)}${rB.number + rowNumberOffset}`;
    return `${a}:${b}`;
  }, [selBounds, rows, rowNumberOffset]);

  return (
    <div className="datagrid-wrap">
      {editable && onEdit && (
        <div className="datagrid-editbar row">
          <IconButton
            icon={mdiPlus}
            label={t("desktop.table.add_row")}
            small
            onClick={() => {
              pendingSelectEndRef.current = true;
              void onEdit([{ op: "insert_row", row: 0, values: columns.map(() => "") }]);
            }}
          />
          {selBounds && selectedRow && (
            <IconButton
              icon={mdiDeleteOutline}
              label={t("desktop.table.delete_row")}
              small
              onClick={() => {
                const delRows: number[] = [];
                for (let r = selBounds.rMin; r <= selBounds.rMax; r++) {
                  if (rows[r]) delRows.push(rows[r].number);
                }
                if (delRows.length > 0) void onEdit([{ op: "delete_rows", rows: delRows }]);
              }}
            />
          )}
          {!addingCol ? (
            <IconButton icon={mdiTableColumnPlusAfter} label={t("desktop.table.add_column")} small onClick={() => setAddingCol(true)} />
          ) : (
            <span className="row" style={{ gap: 4 }}>
              <input
                className="input table-filter"
                autoFocus
                value={newColName}
                placeholder={t("desktop.table.column_name")}
                aria-label={t("desktop.table.column_name")}
                onChange={(e) => setNewColName(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter" && newColName.trim()) {
                    const name = newColName.trim();
                    setNewColName("");
                    setAddingCol(false);
                    void onEdit([{ op: "add_column", name }]);
                  } else if (e.key === "Escape") {
                    setAddingCol(false);
                    setNewColName("");
                  }
                }}
              />
            </span>
          )}
          {supportsFormatting && <FormatToolbar current={currentFormat} disabled={!selBounds} onApply={(p) => void applyFormat(p)} />}
          {selectedRef && (
            <span className="datagrid-formulabar row">
              <span className="cell-ref-badge mono t-body-sm">{selectedRef}</span>
              <Icon path={mdiFunctionVariant} size="sm" />
              <div className="formula-input-wrap">
                <input
                  ref={formulaInputRef}
                  className="input formula-input mono"
                  value={formulaDraft}
                  placeholder={t("desktop.table.formula_placeholder")}
                  aria-label={selectedRef}
                  onFocus={() => {
                    setFormulaFocused(true);
                    setSuggestDismissed(false);
                  }}
                  onChange={(e) => {
                    setFormulaDraft(e.target.value);
                    setFormulaCursor(e.target.selectionStart ?? e.target.value.length);
                    setSuggestDismissed(false);
                    setSuggestIdx(0);
                  }}
                  onBlur={() => {
                    setFormulaFocused(false);
                    void commitFormulaBar();
                  }}
                  onKeyDown={(e) => {
                    if (barSuggestions.length > 0) {
                      if (e.key === "ArrowDown") {
                        e.preventDefault();
                        setSuggestIdx((i) => (i + 1) % barSuggestions.length);
                        return;
                      }
                      if (e.key === "ArrowUp") {
                        e.preventDefault();
                        setSuggestIdx((i) => (i - 1 + barSuggestions.length) % barSuggestions.length);
                        return;
                      }
                      if (e.key === "Tab" || e.key === "Enter") {
                        e.preventDefault();
                        acceptBarSuggestion(barSuggestions[suggestIdx] ?? barSuggestions[0]);
                        return;
                      }
                      if (e.key === "Escape") {
                        e.preventDefault();
                        setSuggestDismissed(true);
                        return;
                      }
                    }
                    if (e.key === "Enter") {
                      e.preventDefault();
                      void commitFormulaBar();
                    } else if (e.key === "Escape" && selected) {
                      setFormulaDraft(cellInputValue(selected.rIdx, selected.cIdx));
                    }
                  }}
                />
                {barSuggestions.length > 0 && (
                  <FormulaSuggest items={barSuggestions} activeIndex={suggestIdx} onSelect={acceptBarSuggestion} />
                )}
              </div>
            </span>
          )}
          <span className="spacer" />
          <IconButton icon={mdiContentCopy} label={t("desktop.table.copy_csv")} small onClick={() => copyAll("csv")} />
        </div>
      )}
      <div className="table-scroll">
        <table className="table-grid" tabIndex={0} onKeyDown={(e) => void handleKeyDown(e)} onPaste={(e) => void handlePaste(e)}>
          <thead>
            <tr>
              <th className="table-rownum" aria-label={t("desktop.table.row")}>
                {rowNumberOffset === 1 ? "1" : "#"}
              </th>
              {columns.map((c, i) => {
                const stats = columnStatsTitle(c);
                const sub = c.intent || (c.length !== undefined ? `${c.kind} (${c.length})` : t(`desktop.table.kind.${c.kind || "text"}`));
                return (
                  <th key={i} title={stats || undefined} className={isNumericKind(c.kind) ? "num" : ""}>
                    {showColumnLetters && <span className="table-col-letter mono muted">{columnLetter(i)}</span>}
                    {renamingCol?.col === i ? (
                      <input
                        className="input table-filter"
                        autoFocus
                        value={renamingCol.draft}
                        aria-label={t("desktop.table.rename_column")}
                        onChange={(e) => setRenamingCol({ col: i, draft: e.target.value })}
                        onBlur={() => setRenamingCol(null)}
                        onKeyDown={(e) => {
                          if (e.key === "Enter" && renamingCol.draft.trim() && onEdit) {
                            const name = renamingCol.draft.trim();
                            setRenamingCol(null);
                            void onEdit([{ op: "rename_column", col: i, name }]);
                          } else if (e.key === "Escape") {
                            setRenamingCol(null);
                          }
                        }}
                      />
                    ) : (
                      <button
                        type="button"
                        className="table-head"
                        onClick={() => onSortChange?.(nextSort(sort, i))}
                        onDoubleClick={() => editable && onEdit && setRenamingCol({ col: i, draft: c.name })}
                        aria-sort={sort?.column === i ? (sort.desc ? "descending" : "ascending") : "none"}
                      >
                        <span className="ellipsis">{c.name}</span>
                        {sort?.column === i && <Icon path={sort.desc ? mdiArrowDown : mdiArrowUp} size="sm" />}
                      </button>
                    )}
                    <span className="table-kind t-body-sm muted ellipsis">{sub}</span>
                    {showFilters && onFilterChange && (
                      <input
                        className="input table-filter mono"
                        value={filters?.[i] ?? ""}
                        placeholder={isNumericKind(c.kind) ? ">5, 10..20" : t("desktop.table.filter")}
                        aria-label={t("desktop.table.filter_on", { column: c.name })}
                        onChange={(e) => onFilterChange(i, e.target.value)}
                      />
                    )}
                  </th>
                );
              })}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, rIdx) => (
              <tr key={r.number} ref={r.number === focusRow ? focusedRef : undefined} className={r.number === focusRow ? "focus" : ""}>
                <td className="table-rownum muted">{(r.number + rowNumberOffset).toLocaleString()}</td>
                {columns.map((c, cIdx) => {
                  const raw = r.cells[cIdx] ?? "";
                  const formula = r.formulas?.[cIdx] ?? "";
                  const fmt = parseCellFormat(r.formats?.[cIdx]);
                  const isAnchor = selected?.rIdx === rIdx && selected?.cIdx === cIdx;
                  const isInSel = inBounds(selBounds, rIdx, cIdx);
                  const isFillPreview = inBounds(fillInfo?.bounds ?? null, rIdx, cIdx);
                  const isHandleHost =
                    editable && !!onEdit && !editing && !!selBounds && rIdx === selBounds.rMax && cIdx === selBounds.cMax;
                  const isEdit = editing?.rIdx === rIdx && editing?.cIdx === cIdx;
                  const cls = [
                    isNumericKind(c.kind) ? "num mono" : "mono",
                    formula ? "cell-formula" : "",
                    isAnchor ? "cell-selected" : isInSel ? "cell-in-range" : "",
                    isFillPreview ? "cell-fill-preview" : "",
                  ]
                    .filter(Boolean)
                    .join(" ");

                  if (isEdit) {
                    return (
                      <td key={cIdx} className={`${cls} cell-editing`}>
                        <div className="formula-input-wrap">
                          <input
                            ref={cellInputRef}
                            className="input cell-editor mono"
                            autoFocus
                            value={editing.draft}
                            aria-label={c.name}
                            onChange={(e) => {
                              setEditing({ rIdx, cIdx, draft: e.target.value, cursor: e.target.selectionStart ?? e.target.value.length });
                              setSuggestDismissed(false);
                              setSuggestIdx(0);
                            }}
                            onBlur={() => void commitCell()}
                            onKeyDown={(e) => {
                              if (cellSuggestions.length > 0) {
                                if (e.key === "ArrowDown") {
                                  e.preventDefault();
                                  setSuggestIdx((i) => (i + 1) % cellSuggestions.length);
                                  return;
                                }
                                if (e.key === "ArrowUp") {
                                  e.preventDefault();
                                  setSuggestIdx((i) => (i - 1 + cellSuggestions.length) % cellSuggestions.length);
                                  return;
                                }
                                if (e.key === "Tab" || e.key === "Enter") {
                                  e.preventDefault();
                                  acceptCellSuggestion(cellSuggestions[suggestIdx] ?? cellSuggestions[0]);
                                  return;
                                }
                                if (e.key === "Escape") {
                                  e.preventDefault();
                                  setSuggestDismissed(true);
                                  return;
                                }
                              }
                              if (e.key === "Enter") {
                                e.preventDefault();
                                void commitCell();
                              } else if (e.key === "Escape") {
                                e.preventDefault();
                                setEditing(null);
                              }
                            }}
                          />
                          {cellSuggestions.length > 0 && (
                            <FormulaSuggest items={cellSuggestions} activeIndex={suggestIdx} onSelect={acceptCellSuggestion} />
                          )}
                        </div>
                      </td>
                    );
                  }
                  const display = formatCellWithStyle(raw, c.kind, fmt);
                  const cellTitle = formula ? `${formula} = ${raw}` : raw.length > 48 ? raw : undefined;
                  const cellStyle: CSSProperties | undefined =
                    fmt.bold || fmt.italic || (fmt.align && fmt.align !== "default")
                      ? {
                          fontWeight: fmt.bold ? 700 : undefined,
                          fontStyle: fmt.italic ? "italic" : undefined,
                          textAlign: fmt.align && fmt.align !== "default" ? fmt.align : undefined,
                        }
                      : undefined;
                  return (
                    <td
                      key={cIdx}
                      className={cls}
                      style={cellStyle}
                      title={cellTitle}
                      onMouseEnter={() => {
                        if (fillTarget) setFillTarget({ rIdx, cIdx });
                      }}
                      onClick={(e) => {
                        if (e.shiftKey && selected) {
                          setRangeEnd({ rIdx, cIdx });
                        } else {
                          setSelected({ rIdx, cIdx });
                          setRangeEnd(null);
                        }
                      }}
                      onDoubleClick={() => {
                        if (!editable || !onEdit) return;
                        const val = formula || raw;
                        setSuggestDismissed(false);
                        setSuggestIdx(0);
                        setEditing({ rIdx, cIdx, draft: val, cursor: val.length });
                      }}
                    >
                      {c.kind === "boolean" && raw !== "" ? (
                        <span className={`chip static small ${raw === "true" ? "bool-true" : "bool-false"}`}>{raw}</span>
                      ) : raw === "" ? (
                        <span className="muted cell-empty" aria-hidden="true">
                          —
                        </span>
                      ) : (
                        display
                      )}
                      {isHandleHost && (
                        <div
                          role="button"
                          tabIndex={-1}
                          className="cell-fill-handle"
                          title={t("desktop.table.fill_handle")}
                          aria-label={t("desktop.table.fill_handle")}
                          onMouseDown={(e) => {
                            e.stopPropagation();
                            e.preventDefault();
                            setFillTarget({ rIdx, cIdx });
                          }}
                          onDoubleClick={(e) => {
                            e.stopPropagation();
                            if (!selBounds || selBounds.rMax >= rows.length - 1) return;
                            void executeFill(
                              { rMin: selBounds.rMax + 1, rMax: rows.length - 1, cMin: selBounds.cMin, cMax: selBounds.cMax },
                              "row",
                            );
                          }}
                        />
                      )}
                    </td>
                  );
                })}
              </tr>
            ))}
          </tbody>
        </table>
        {rows.length === 0 && <p className="t-body-sm muted table-note">{emptyMessage ?? t("desktop.table.none")}</p>}
      </div>
    </div>
  );
}
