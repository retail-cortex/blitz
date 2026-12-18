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

// Validates, sanitizes, and compiles ```chart / ```vega-lite JSON specs
// (VIZ-02, VIZ-03). Blocks remote URLs per DSK-24.

import type { TopLevelSpec } from "vega-lite";

/** Normalized Vega-Lite chart specification and optional workspace-local file path. */
export interface ParsedChartSpec {
  spec: TopLevelSpec;
  localFile?: string;
}

const allowedAggregates = new Set(["count", "sum", "mean", "average", "min", "max", "median"]);

function assertNoRemoteURLs(node: unknown): void {
  if (!node || typeof node !== "object") return;
  if (Array.isArray(node)) {
    for (const item of node) assertNoRemoteURLs(item);
    return;
  }
  const obj = node as Record<string, unknown>;
  if ("data" in obj && obj.data && typeof obj.data === "object" && !Array.isArray(obj.data)) {
    const dataObj = obj.data as Record<string, unknown>;
    if (typeof dataObj.url === "string" && dataObj.url.trim() !== "") {
      throw new Error("remote data.url is not allowed in charts");
    }
  }
  for (const key of ["layer", "hconcat", "vconcat", "concat"] as const) {
    if (key in obj) assertNoRemoteURLs(obj[key]);
  }
  if ("spec" in obj) assertNoRemoteURLs(obj.spec);
}

function isPlainObject(v: unknown): v is Record<string, unknown> {
  return !!v && typeof v === "object" && !Array.isArray(v);
}

function guessFieldType(rows: Record<string, unknown>[], field: string): "quantitative" | "temporal" | "nominal" {
  let numCount = 0;
  let dateCount = 0;
  let seen = 0;
  for (let i = 0; i < rows.length && i < 50; i++) {
    const v = rows[i]?.[field];
    if (v === null || v === undefined || v === "") continue;
    seen++;
    if (typeof v === "number" && Number.isFinite(v)) {
      numCount++;
    } else if (typeof v === "string") {
      const n = Number(v);
      if (v.trim() !== "" && Number.isFinite(n)) {
        numCount++;
      } else if (/^\d{4}-\d{2}-\d{2}/.test(v) && !Number.isNaN(Date.parse(v))) {
        dateCount++;
      }
    }
  }
  if (seen === 0) return "nominal";
  if (numCount === seen) return "quantitative";
  if (dateCount === seen) return "temporal";
  return "nominal";
}

function compileShorthand(obj: Record<string, unknown>, resolvedRows?: Record<string, unknown>[]): TopLevelSpec {
  const kind = String(obj.type ?? "bar").toLowerCase();
  const title = typeof obj.title === "string" ? obj.title : undefined;
  const xField = typeof obj.x === "string" ? obj.x : undefined;
  const yField = typeof obj.y === "string" ? obj.y : undefined;
  const seriesField = typeof obj.series === "string" ? obj.series : typeof obj.color === "string" ? obj.color : undefined;
  const aggRaw = typeof obj.aggregate === "string" ? obj.aggregate.toLowerCase() : undefined;
  const aggregate = aggRaw && allowedAggregates.has(aggRaw) ? (aggRaw === "avg" ? "mean" : aggRaw) : undefined;

  let values: Record<string, unknown>[] = resolvedRows ?? [];
  if (Array.isArray(obj.data)) {
    values = obj.data.filter(isPlainObject);
  } else if (isPlainObject(obj.data) && Array.isArray(obj.data.values)) {
    values = obj.data.values.filter(isPlainObject);
  }

  const width = typeof obj.width === "number" ? obj.width : 540;
  const height = typeof obj.height === "number" ? obj.height : 300;
  const base: Record<string, unknown> = {
    $schema: "https://vega.github.io/schema/vega-lite/v5.json",
    ...(title ? { title } : {}),
    width,
    height,
    data: { values },
  };

  if (kind === "pie") {
    const thetaField = yField || xField;
    const colorField = seriesField || xField;
    return {
      ...base,
      mark: { type: "arc", innerRadius: obj.donut ? 50 : 0, tooltip: true },
      encoding: {
        ...(thetaField ? { theta: { field: thetaField, type: "quantitative", ...(aggregate ? { aggregate } : {}) } } : {}),
        ...(colorField ? { color: { field: colorField, type: "nominal" } } : {}),
      },
    } as unknown as TopLevelSpec;
  }

  if (kind === "histogram") {
    const field = xField || yField;
    return {
      ...base,
      mark: { type: "bar", tooltip: true },
      encoding: {
        ...(field ? { x: { field, bin: true } } : {}),
        y: { aggregate: "count" },
        ...(seriesField ? { color: { field: seriesField, type: "nominal" } } : {}),
      },
    } as unknown as TopLevelSpec;
  }

  const markType = kind === "scatter" ? "point" : kind === "line" || kind === "area" ? kind : "bar";
  const xType = xField ? guessFieldType(values, xField) : "nominal";
  const yType = yField ? guessFieldType(values, yField) : "quantitative";

  const encoding: Record<string, unknown> = {};
  if (xField) {
    encoding.x = { field: xField, type: xType };
  }
  if (yField) {
    encoding.y = { field: yField, type: yType, ...(aggregate ? { aggregate } : {}) };
  } else if (aggregate === "count") {
    encoding.y = { aggregate: "count" };
  }
  if (seriesField) {
    encoding.color = { field: seriesField, type: "nominal" };
  }

  return {
    ...base,
    mark: { type: markType, tooltip: true },
    encoding,
  } as unknown as TopLevelSpec;
}

/**
 * Parses and validates a ```chart or ```vega-lite JSON source string.
 * Throws when JSON is invalid or remote URLs are referenced.
 */
export function parseChartSpec(raw: string, resolvedRows?: Record<string, unknown>[]): ParsedChartSpec {
  const parsed: unknown = JSON.parse(raw);
  if (!isPlainObject(parsed)) {
    throw new Error("chart spec must be a JSON object");
  }
  assertNoRemoteURLs(parsed);

  let localFile: string | undefined;
  if (isPlainObject(parsed.data) && typeof parsed.data.file === "string" && parsed.data.file.trim() !== "") {
    localFile = parsed.data.file.trim();
  }

  // Shorthand form when `type` is present and no full Vega-Lite `mark`/`layer`/`vconcat`/`hconcat`.
  if (
    typeof parsed.type === "string" &&
    !("mark" in parsed) &&
    !("layer" in parsed) &&
    !("vconcat" in parsed) &&
    !("hconcat" in parsed)
  ) {
    return { spec: compileShorthand(parsed, resolvedRows), localFile };
  }

  // Full Vega-Lite spec: inject resolved workspace rows if data.file was used.
  const clone: Record<string, unknown> = { ...parsed };
  if (localFile && resolvedRows) {
    clone.data = { values: resolvedRows };
  }
  if (!("width" in clone) && !("hconcat" in clone) && !("vconcat" in clone)) {
    clone.width = 540;
  }
  if (!("height" in clone) && !("hconcat" in clone) && !("vconcat" in clone)) {
    clone.height = 300;
  }
  return { spec: clone as unknown as TopLevelSpec, localFile };
}
