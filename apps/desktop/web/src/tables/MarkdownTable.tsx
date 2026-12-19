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

// Upgraded GFM <table> wrapper for Markdown.tsx (TAB-05): adds copy as
// CSV/Markdown, Excel (.xlsx) export, interactive sort/filter grid, and
// inline charting without disturbing default static rendering or PDF prints.

import { lazy, Suspense, useCallback, useContext, useMemo, useRef, useState, type ReactNode } from "react";
import { mdiChartBar, mdiContentCopy, mdiFileExcelBoxOutline, mdiTableEdit, mdiTableSearch } from "@mdi/js";
import { IconButton, useSnackbar } from "@blitz/webui";
import { files } from "../api";
import { message } from "../errors";
import type { Sort } from "../files/table";
import { t } from "../i18n";
import { useFileLinks } from "../files/links";
import { DocContext } from "../Markdown";
import { profileClientColumns, queryClientRows, serializeDelimited, serializeMarkdownTable } from "./clientTable";
import { DataGrid, type GridColumn } from "./DataGrid";

const TableChartPanel = lazy(() => import("../charts/TableChartPanel").then((m) => ({ default: m.TableChartPanel })));

function extractDomTable(el: HTMLTableElement | null): { headers: string[]; rows: string[][] } {
  if (!el) return { headers: [], rows: [] };
  const headers = Array.from(el.querySelectorAll("thead th")).map((th) => (th.textContent ?? "").trim());
  const bodyRows = Array.from(el.querySelectorAll("tbody tr")).map((tr) =>
    Array.from(tr.querySelectorAll("td, th")).map((td) => (td.textContent ?? "").trim()),
  );
  if (headers.length === 0 && bodyRows.length > 0) {
    return { headers: bodyRows[0], rows: bodyRows.slice(1) };
  }
  return { headers, rows: bodyRows };
}

/** Interactive GFM table wrapper adding CSV/Markdown copy, Excel export, sort/filter, and charting. */
export function MarkdownTable({ children }: { children?: ReactNode }) {
  const snack = useSnackbar();
  const doc = useContext(DocContext);
  const links = useFileLinks();
  const dir = doc?.dir ?? links?.dir ?? "";
  const tableRef = useRef<HTMLTableElement>(null);
  const [view, setView] = useState<"plain" | "grid" | "chart">("plain");
  const [snapshot, setSnapshot] = useState<{ headers: string[]; rows: string[][] } | null>(null);
  const [search, setSearch] = useState("");
  const [filters, setFilters] = useState<Record<number, string>>({});
  const [sort, setSort] = useState<Sort | null>(null);

  const capture = useCallback(() => {
    const data = extractDomTable(tableRef.current);
    setSnapshot(data);
    return data;
  }, []);

  const currentData = snapshot ?? { headers: [], rows: [] };
  const columns: GridColumn[] = useMemo(
    () => profileClientColumns(currentData.headers, currentData.rows),
    [currentData.headers, currentData.rows],
  );
  const indexed = useMemo(() => currentData.rows.map((cells, i) => ({ number: i + 1, cells })), [currentData.rows]);
  const matched = useMemo(() => queryClientRows(indexed, search, filters, sort), [indexed, search, filters, sort]);

  const copyAs = (fmt: "csv" | "md") => {
    const data = snapshot ?? capture();
    const text = fmt === "csv" ? serializeDelimited(data.headers, data.rows, ",") : serializeMarkdownTable(data.headers, data.rows);
    void navigator.clipboard?.writeText(text).then(() => snack(t("desktop.copied")));
  };

  const exportXlsx = async () => {
    const data = snapshot ?? capture();
    if (data.headers.length === 0) return;
    try {
      const cols = profileClientColumns(data.headers, data.rows);
      const res = await files.renderXlsx({
        workspace: dir,
        sheets: [
          {
            name: "Table",
            columns: cols.map((c) => ({ name: c.name, type: c.kind === "number" ? "number" : "string" })),
            rows: data.rows.map((cells) => ({ cells })),
            freezeHeader: true,
            autoFilter: true,
            charts: [],
          },
        ],
      });
      const blob = new Blob([new Uint8Array(res.data)], { type: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = "table.xlsx";
      a.click();
      URL.revokeObjectURL(url);
      snack(t("desktop.table.exported", { format: "XLSX" }));
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const toggle = (next: "grid" | "chart") => {
    if (view === next) {
      setView("plain");
      return;
    }
    capture();
    setView(next);
  };

  return (
    <div className="md-table-box">
      <div className="md-table-bar">
        <IconButton icon={mdiContentCopy} label={t("desktop.table.copy_csv")} small onClick={() => copyAs("csv")} />
        <IconButton icon={mdiTableEdit} label={t("desktop.table.copy_markdown")} small onClick={() => copyAs("md")} />
        <IconButton icon={mdiFileExcelBoxOutline} label={t("desktop.table.export_xlsx")} small onClick={() => void exportXlsx()} />
        <IconButton icon={mdiTableSearch} label={t("desktop.table.interactive")} small selected={view === "grid"} onClick={() => toggle("grid")} />
        <IconButton icon={mdiChartBar} label={t("desktop.table.mode_chart")} small selected={view === "chart"} onClick={() => toggle("chart")} />
      </div>
      <div className="table-wrap" hidden={view !== "plain"}>
        <table ref={tableRef}>{children}</table>
      </div>
      {view === "grid" && snapshot && (
        <div className="md-table-interactive">
          <div className="table-bar">
            <input
              className="input"
              value={search}
              placeholder={t("desktop.table.search")}
              aria-label={t("desktop.table.search")}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          <DataGrid
            columns={columns}
            rows={matched}
            sort={sort}
            onSortChange={setSort}
            filters={filters}
            onFilterChange={(c, expr) => setFilters({ ...filters, [c]: expr })}
          />
        </div>
      )}
      {view === "chart" && snapshot && (
        <Suspense fallback={<p className="t-body-sm muted table-note">{t("desktop.checking")}</p>}>
          <TableChartPanel columns={columns} rows={indexed} totalRows={indexed.length} />
        </Suspense>
      )}
    </div>
  );
}
