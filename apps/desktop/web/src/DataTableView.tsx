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

import { lazy, Suspense, useMemo, useState } from "react";
import {
  mdiChevronLeft,
  mdiChevronRight,
  mdiContentCopy,
  mdiExport,
  mdiFileExcelBoxOutline,
  mdiFilterRemoveOutline,
  mdiMagnify,
} from "@mdi/js";
import { Icon, IconButton, Menu, Segmented, useSnackbar } from "@blitz/webui";
import { files } from "./api";
import { message } from "./errors";
import { pageRange, pageSize, type Sort } from "./files/table";
import type { DataTable } from "./gen/blitz/v1/workspace_pb";
import { t } from "./i18n";
import { tableRows } from "./studio/dataStep";
import { profileClientColumns, queryClientRows, serializeDelimited, serializeMarkdownTable } from "./tables/clientTable";
import { DataGrid, type GridColumn } from "./tables/DataGrid";

const TableChartPanel = lazy(() => import("./charts/TableChartPanel").then((m) => ({ default: m.TableChartPanel })));

/**
 * Interactive query result viewer (spec_059_data DAT-01, TAB-04, XLS-04, VIZ-04).
 */
export function DataTableView({ table, dir = "" }: { table: DataTable; dir?: string }) {
  const snack = useSnackbar();
  const rawRows = useMemo(() => tableRows(table.rowsJson), [table.rowsJson]);
  const [search, setSearch] = useState("");
  const [filters, setFilters] = useState<Record<number, string>>({});
  const [sort, setSort] = useState<Sort | null>(null);
  const [offset, setOffset] = useState(0);
  const [mode, setMode] = useState<"table" | "chart">("table");

  const profiled = useMemo(
    () =>
      profileClientColumns(
        table.columns.map((c) => c.name),
        rawRows,
        table.columns.map((c) => c.type),
      ),
    [table.columns, rawRows],
  );

  const columns: GridColumn[] = useMemo(
    () =>
      table.columns.map((c, i) => ({
        name: c.name,
        kind: c.type || profiled[i]?.kind || "text",
        length: c.length,
        intent: c.description || undefined,
        empty: profiled[i]?.empty,
        distinct: profiled[i]?.distinct,
        min: profiled[i]?.min,
        max: profiled[i]?.max,
        sum: profiled[i]?.sum,
        mean: profiled[i]?.mean,
      })),
    [table.columns, profiled],
  );

  const indexedRows = useMemo(() => rawRows.map((cells, i) => ({ number: i + 1, cells })), [rawRows]);
  const matchedRows = useMemo(() => queryClientRows(indexedRows, search, filters, sort), [indexedRows, search, filters, sort]);
  const pagedRows = useMemo(() => matchedRows.slice(offset, offset + pageSize), [matchedRows, offset]);
  const filtered = !!search.trim() || Object.values(filters).some((v) => v.trim() !== "");

  const exportXlsx = async (chart?: { type: string; title: string; categoriesColumn: number; seriesColumns: number[]; png?: Uint8Array }) => {
    try {
      const res = await files.renderXlsx({
        workspace: dir,
        sheets: [
          {
            name: "Query",
            columns: columns.map((c) => ({ name: c.name, type: c.kind })),
            rows: matchedRows.map((r) => ({ cells: r.cells })),
            freezeHeader: true,
            autoFilter: true,
            charts: chart ? [chart] : [],
          },
        ],
      });
      const blob = new Blob([new Uint8Array(res.data)], { type: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "query.xlsx";
      a.click();
      URL.revokeObjectURL(url);
      snack(t("desktop.table.exported", { format: "XLSX" }));
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const copyAs = (fmt: "csv" | "md") => {
    const headers = columns.map((c) => c.name);
    const body = matchedRows.map((r) => r.cells);
    const txt = fmt === "csv" ? serializeDelimited(headers, body, ",") : serializeMarkdownTable(headers, body);
    void navigator.clipboard?.writeText(txt).then(() => snack(t("desktop.copied")));
  };

  return (
    <div className="preview table-view">
      <div className="table-bar">
        <span className="table-search">
          <Icon path={mdiMagnify} size="sm" />
          <input
            className="input"
            value={search}
            placeholder={t("desktop.table.search")}
            aria-label={t("desktop.table.search")}
            onChange={(e) => {
              setSearch(e.target.value);
              setOffset(0);
            }}
          />
        </span>
        <span className="t-body-sm muted">
          {filtered
            ? t("desktop.table.matched", { matched: matchedRows.length.toLocaleString(), total: table.total.toLocaleString() })
            : t("desktop.flows.data.total", { total: table.total.toLocaleString() })}
          {table.truncated && ` · ${t("desktop.flows.data.cut")}`}
        </span>
        {filtered && <IconButton icon={mdiFilterRemoveOutline} label={t("desktop.table.clear")} small onClick={() => (setSearch(""), setFilters({}), setOffset(0))} />}
        <span className="spacer" />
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
            { label: t("desktop.table.export_xlsx"), icon: mdiFileExcelBoxOutline, onSelect: () => void exportXlsx() },
            { label: t("desktop.table.copy_csv"), icon: mdiContentCopy, onSelect: () => copyAs("csv") },
            { label: t("desktop.table.copy_markdown"), icon: mdiContentCopy, onSelect: () => copyAs("md") },
          ]}
        />
        {mode === "table" && (
          <span className="table-pages t-body-sm">
            <IconButton icon={mdiChevronLeft} label={t("desktop.table.previous")} small disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - pageSize))} />
            <span className="muted">{pageRange(offset, pagedRows.length)}</span>
            <IconButton icon={mdiChevronRight} label={t("desktop.table.next")} small disabled={offset + pagedRows.length >= matchedRows.length} onClick={() => setOffset(offset + pageSize)} />
          </span>
        )}
      </div>
      {mode === "chart" ? (
        <Suspense fallback={<p className="t-body-sm muted table-note">{t("desktop.checking")}</p>}>
          <TableChartPanel columns={columns} rows={matchedRows} totalRows={matchedRows.length} onExportWithChart={(ch) => void exportXlsx(ch)} />
        </Suspense>
      ) : (
        <DataGrid
          columns={columns}
          rows={pagedRows}
          sort={sort}
          onSortChange={(s) => (setSort(s), setOffset(0))}
          filters={filters}
          onFilterChange={(c, expr) => {
            setFilters({ ...filters, [c]: expr });
            setOffset(0);
          }}
          showColumnLetters
          emptyMessage={t("desktop.flows.data.no_rows")}
        />
      )}
    </div>
  );
}
