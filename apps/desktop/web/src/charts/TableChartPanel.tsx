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

// Interactive no-code chart builder for TableView and DataTableView (VIZ-04).

import { useEffect, useMemo, useRef, useState } from "react";
import { mdiContentCopy, mdiDownload, mdiMicrosoftExcel } from "@mdi/js";
import { Button, IconButton, useSnackbar } from "@blitz/webui";
import { files } from "../api";
import { message } from "../errors";
import { activeFilters } from "../files/table";
import { t } from "../i18n";
import { useApp } from "../state";
import type { GridColumn, GridRow } from "../tables/DataGrid";
import { drawChartAsPicture, renderChartSVG } from "./chartEngine";

/** Supported chart types in the interactive chart builder. */
export type ChartKind = "bar" | "line" | "area" | "scatter" | "pie" | "histogram";
/** Supported aggregation functions in the interactive chart builder. */
export type AggOp = "sum" | "avg" | "count" | "min" | "max";

/** Props for TableChartPanel. */
export interface TableChartPanelProps {
  columns: readonly GridColumn[];
  rows: readonly GridRow[];
  totalRows: number;
  // Server-side aggregation inputs (when reading from a workspace file > 1000 rows).
  dir?: string;
  path?: string;
  sheet?: string;
  search?: string;
  filters?: Record<number, string>;
  onExportWithChart?: (chart: { type: string; title: string; categoriesColumn: number; seriesColumns: number[]; png?: Uint8Array }) => void;
}

const isNum = (k: string) => k === "number" || k === "integer";

/** Persisted per-sheet chart configuration kept across tab/mode switches in session. */
export interface SavedChartConfig {
  chartType: ChartKind;
  xCol: number;
  yCol: number;
  seriesCol: number;
  aggOp: AggOp;
  timeBucket: string;
}

const sessionChartCache = new Map<string, SavedChartConfig>();
const sessionChartCacheMax = 64;

function chartStorageKey(dir: string | undefined, path: string | undefined, sheet: string | undefined, columns: readonly GridColumn[]): string {
  if (path) return `${dir ?? ""}::${path}::${sheet ?? ""}`;
  return `inline::${columns.map((c) => c.name).join("\0")}`;
}

function loadSavedChart(key: string, columns: readonly GridColumn[], defaults: { type: ChartKind; x: number; y: number; agg: AggOp }): SavedChartConfig {
  let saved = sessionChartCache.get(key);
  if (!saved && typeof sessionStorage !== "undefined") {
    try {
      const raw = sessionStorage.getItem(`blitz:chart:${key}`);
      if (raw) saved = JSON.parse(raw) as SavedChartConfig;
    } catch {
      // ignore storage errors
    }
  }
  if (!saved) {
    return { chartType: defaults.type, xCol: defaults.x, yCol: defaults.y, seriesCol: -1, aggOp: defaults.agg, timeBucket: "" };
  }
  const maxCol = columns.length - 1;
  return {
    chartType: saved.chartType || defaults.type,
    xCol: saved.xCol >= 0 && saved.xCol <= maxCol ? saved.xCol : defaults.x,
    yCol: saved.yCol === -1 || (saved.yCol >= 0 && saved.yCol <= maxCol) ? saved.yCol : defaults.y,
    seriesCol: saved.seriesCol === -1 || (saved.seriesCol >= 0 && saved.seriesCol <= maxCol) ? saved.seriesCol : -1,
    aggOp: saved.aggOp || defaults.agg,
    timeBucket: saved.timeBucket ?? "",
  };
}

function saveChartConfig(key: string, cfg: SavedChartConfig) {
  if (!sessionChartCache.has(key) && sessionChartCache.size >= sessionChartCacheMax) {
    sessionChartCache.delete(sessionChartCache.keys().next().value!);
  }
  sessionChartCache.set(key, cfg);
  if (typeof sessionStorage !== "undefined") {
    try {
      sessionStorage.setItem(`blitz:chart:${key}`, JSON.stringify(cfg));
    } catch {
      // ignore storage quota errors
    }
  }
}

/** Picks a sensible initial chart type and axes from profiled column kinds. */
export function suggestChartDefaults(columns: readonly GridColumn[]): { type: ChartKind; x: number; y: number; agg: AggOp } {
  const numIdx = columns.findIndex((c) => isNum(c.kind));
  const dateIdx = columns.findIndex((c) => c.kind === "date" || c.kind === "timestamp");
  const catIdx = columns.findIndex((c) => c.kind === "text" || c.kind === "string");
  if (dateIdx >= 0 && numIdx >= 0) return { type: "line", x: dateIdx, y: numIdx, agg: "sum" };
  if (catIdx >= 0 && numIdx >= 0) return { type: "bar", x: catIdx, y: numIdx, agg: "sum" };
  const secondNum = columns.findIndex((c, i) => i !== numIdx && isNum(c.kind));
  if (numIdx >= 0 && secondNum >= 0) return { type: "scatter", x: numIdx, y: secondNum, agg: "sum" };
  if (numIdx >= 0) return { type: "histogram", x: numIdx, y: numIdx, agg: "count" };
  return { type: "bar", x: 0, y: -1, agg: "count" };
}

/** Interactive no-code chart builder panel for TableView and DataTableView. */
export function TableChartPanel({
  columns,
  rows,
  totalRows,
  dir,
  path,
  sheet,
  search = "",
  filters = {},
  onExportWithChart,
}: TableChartPanelProps) {
  const { theme } = useApp();
  const snack = useSnackbar();
  const defaults = useMemo(() => suggestChartDefaults(columns), [columns]);
  const storeKey = chartStorageKey(dir, path, sheet, columns);
  const [config, setConfig] = useState<SavedChartConfig>(() => loadSavedChart(storeKey, columns, defaults));
  const { chartType, xCol, yCol, seriesCol, aggOp, timeBucket } = config;
  const [svg, setSvg] = useState("");
  const [error, setError] = useState("");
  const [specJSON, setSpecJSON] = useState("");
  const host = useRef<HTMLDivElement>(null);
  const prevKeyRef = useRef(storeKey);

  // Restore saved picks only when switching to a different file/sheet (not on data reload).
  useEffect(() => {
    if (prevKeyRef.current !== storeKey) {
      prevKeyRef.current = storeKey;
      setConfig(loadSavedChart(storeKey, columns, defaults));
    }
  }, [storeKey, columns, defaults]);

  const updateConfig = (patch: Partial<SavedChartConfig>) => {
    setConfig((prev) => {
      const next = { ...prev, ...patch };
      saveChartConfig(storeKey, next);
      return next;
    });
  };

  const useServerAgg = !!dir && !!path && totalRows > rows.length;

  useEffect(() => {
    if (columns.length === 0) return;
    let live = true;
    const build = async () => {
      try {
        const xName = columns[xCol]?.name ?? "";
        const yName = yCol >= 0 ? columns[yCol]?.name : undefined;
        const sName = seriesCol >= 0 ? columns[seriesCol]?.name : undefined;
        let dataRows: Record<string, unknown>[] = [];

        if (useServerAgg && chartType !== "scatter" && chartType !== "histogram") {
          const groupBy = [xCol];
          if (seriesCol >= 0 && seriesCol !== xCol) groupBy.push(seriesCol);
          const measures = yCol >= 0 && aggOp !== "count" ? [{ column: yCol, op: aggOp }] : [{ column: -1, op: "count" }];
          const res = await files.aggregateTable({
            workspace: dir,
            path,
            sheet: sheet ?? "",
            search,
            filters: activeFilters(filters),
            groupBy,
            timeBucket,
            measures,
            limit: 100,
          });
          const measureField = yName && aggOp !== "count" ? yName : "count";
          dataRows = res.rows.map((r) => {
            const obj: Record<string, unknown> = {};
            obj[xName] = r.cells[0] ?? "";
            let valIdx = 1;
            if (seriesCol >= 0 && seriesCol !== xCol && sName) {
              obj[sName] = r.cells[1] ?? "";
              valIdx = 2;
            }
            const rawVal = r.cells[valIdx] ?? "0";
            const n = Number(rawVal);
            obj[measureField] = Number.isFinite(n) ? n : 0;
            return obj;
          });
          const chartHeading = yName
            ? t("desktop.chart.title_by", { metric: `${aggOp.toUpperCase()}(${yName})`, group: xName })
            : t("desktop.chart.title_count", { group: xName });
          const specObj = {
            type: chartType,
            title: chartHeading,
            x: xName,
            y: measureField,
            ...(sName && seriesCol !== xCol ? { series: sName } : {}),
            data: dataRows,
          };
          const json = JSON.stringify(specObj, null, 2);
          const rendered = await renderChartSVG(json, theme);
          if (live) {
            setSpecJSON(json);
            setSvg(rendered);
            setError("");
          }
          return;
        }

        // In-memory data rows (DataTableView or small TableView files).
        dataRows = rows.slice(0, 1000).map((r) => {
          const obj: Record<string, unknown> = {};
          columns.forEach((c, idx) => {
            const raw = r.cells[idx] ?? "";
            if (isNum(c.kind) && raw.trim() !== "") {
              const n = Number(raw);
              obj[c.name] = Number.isFinite(n) ? n : raw;
            } else {
              obj[c.name] = raw;
            }
          });
          return obj;
        });

        const inlineHeading = yName ? t("desktop.chart.title_by", { metric: yName, group: xName }) : xName;
        const specObj = {
          type: chartType,
          title: inlineHeading,
          x: xName,
          ...(yName && chartType !== "histogram" ? { y: yName } : {}),
          ...(sName ? { series: sName } : {}),
          ...(chartType !== "scatter" && chartType !== "histogram" ? { aggregate: yName ? aggOp : "count" } : {}),
          data: dataRows,
        };
        const json = JSON.stringify(specObj, null, 2);
        const rendered = await renderChartSVG(json, theme);
        if (live) {
          setSpecJSON(json);
          setSvg(rendered);
          setError("");
        }
      } catch (e: unknown) {
        if (live) {
          setSvg("");
          setError(message(e));
        }
      }
    };
    void build();
    return () => {
      live = false;
    };
  }, [columns, rows, useServerAgg, dir, path, sheet, search, filters, chartType, xCol, yCol, seriesCol, aggOp, timeBucket, theme]);

  useEffect(() => {
    if (host.current) host.current.innerHTML = svg;
  }, [svg]);

  const xIsDate = columns[xCol]?.kind === "date" || columns[xCol]?.kind === "timestamp";

  const copyMarkdown = () => {
    const fenced = "```chart\n" + specJSON + "\n```";
    void navigator.clipboard?.writeText(fenced).then(() => snack(t("desktop.copied")));
  };

  const downloadPNG = async () => {
    if (!specJSON) return;
    const pic = await drawChartAsPicture(specJSON);
    const blob = new Blob([new Uint8Array(pic.png)], { type: "image/png" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = "chart.png";
    a.click();
    URL.revokeObjectURL(url);
  };

  const exportExcel = async () => {
    if (!onExportWithChart || !specJSON) return;
    let png: Uint8Array | undefined;
    try {
      png = (await drawChartAsPicture(specJSON)).png;
    } catch {
      // fall back to native chart spec without PNG
    }
    const excelType = chartType === "line" || chartType === "area" || chartType === "pie" || chartType === "scatter" ? chartType : "col";
    const excelHeading = columns[yCol]?.name
      ? t("desktop.chart.title_by", { metric: columns[yCol].name, group: columns[xCol]?.name ?? "" })
      : (columns[xCol]?.name ?? "");
    onExportWithChart({
      type: excelType,
      title: excelHeading,
      categoriesColumn: Math.max(0, xCol),
      seriesColumns: yCol >= 0 ? [yCol] : [],
      png,
    });
  };

  return (
    <div className="table-chart-panel">
      <div className="table-chart-controls row">
        <label className="t-body-sm">
          {t("desktop.chart.type")}
          <select className="select" value={chartType} onChange={(e) => updateConfig({ chartType: e.target.value as ChartKind })}>
            <option value="bar">{t("desktop.chart.kind.bar")}</option>
            <option value="line">{t("desktop.chart.kind.line")}</option>
            <option value="area">{t("desktop.chart.kind.area")}</option>
            <option value="scatter">{t("desktop.chart.kind.scatter")}</option>
            <option value="pie">{t("desktop.chart.kind.pie")}</option>
            <option value="histogram">{t("desktop.chart.kind.histogram")}</option>
          </select>
        </label>
        <label className="t-body-sm">
          {t("desktop.chart.x_axis")}
          <select className="select" value={xCol} onChange={(e) => updateConfig({ xCol: Number(e.target.value) })}>
            {columns.map((c, i) => (
              <option key={i} value={i}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
        {chartType !== "histogram" && (
          <label className="t-body-sm">
            {t("desktop.chart.y_axis")}
            <select className="select" value={yCol} onChange={(e) => updateConfig({ yCol: Number(e.target.value) })}>
              <option value={-1}>{t("desktop.chart.agg.count")}</option>
              {columns.map((c, i) => (
                <option key={i} value={i}>
                  {c.name}
                </option>
              ))}
            </select>
          </label>
        )}
        {chartType !== "scatter" && chartType !== "histogram" && yCol >= 0 && (
          <label className="t-body-sm">
            {t("desktop.chart.aggregate")}
            <select className="select" value={aggOp} onChange={(e) => updateConfig({ aggOp: e.target.value as AggOp })}>
              <option value="sum">{t("desktop.chart.agg.sum")}</option>
              <option value="avg">{t("desktop.chart.agg.avg")}</option>
              <option value="count">{t("desktop.chart.agg.count")}</option>
              <option value="min">{t("desktop.chart.agg.min")}</option>
              <option value="max">{t("desktop.chart.agg.max")}</option>
            </select>
          </label>
        )}
        <label className="t-body-sm">
          {t("desktop.chart.series")}
          <select className="select" value={seriesCol} onChange={(e) => updateConfig({ seriesCol: Number(e.target.value) })}>
            <option value={-1}>{t("desktop.chart.none")}</option>
            {columns.map((c, i) => (
              <option key={i} value={i}>
                {c.name}
              </option>
            ))}
          </select>
        </label>
        {useServerAgg && xIsDate && (
          <label className="t-body-sm">
            {t("desktop.chart.bucket")}
            <select className="select" value={timeBucket} onChange={(e) => updateConfig({ timeBucket: e.target.value })}>
              <option value="">{t("desktop.chart.none")}</option>
              <option value="day">{t("desktop.chart.bucket_day")}</option>
              <option value="week">{t("desktop.chart.bucket_week")}</option>
              <option value="month">{t("desktop.chart.bucket_month")}</option>
              <option value="year">{t("desktop.chart.bucket_year")}</option>
            </select>
          </label>
        )}
        <span className="spacer" />
        <IconButton icon={mdiContentCopy} label={t("desktop.chart.copy_block")} small disabled={!specJSON} onClick={copyMarkdown} />
        <IconButton icon={mdiDownload} label={t("desktop.chart.download_png")} small disabled={!svg} onClick={() => void downloadPNG()} />
        {onExportWithChart && (
          <Button small variant="tonal" icon={mdiMicrosoftExcel} disabled={!specJSON} onClick={() => void exportExcel()}>
            {t("desktop.table.export_xlsx")}
          </Button>
        )}
      </div>
      {error && <p className="error-text t-body-sm table-note">{error}</p>}
      <div className="table-chart-host" ref={host} />
    </div>
  );
}
