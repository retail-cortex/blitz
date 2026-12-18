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

// Lazy-loaded Vega + Vega-Lite chart engine (VIZ-01, VIZ-02, VIZ-05).
// Kept out of the main entry chunk until a chart is displayed or exported.

import type { TopLevelSpec } from "vega-lite";
import { files } from "../api";
import { resolveLink } from "../files/mdlinks";
import type { ExternalRootInfo } from "../files/roots";
import { t } from "../i18n";
import { svgSize } from "../mermaid";
import type { Theme } from "../theme";
import { parseChartSpec } from "./spec";
import { chartTokens, lightPrintConfig, vegaConfig } from "./theme";

type VegaMod = typeof import("vega");
type VegaLiteMod = typeof import("vega-lite");

let enginePromise: Promise<{ vega: VegaMod; vegaLite: VegaLiteMod }> | null = null;

async function loadEngine() {
  enginePromise ??= Promise.all([import("vega"), import("vega-lite")]).then(([vega, vegaLite]) => ({ vega, vegaLite }));
  return enginePromise;
}

/** Blocked Vega loader: refuses any network or filesystem fetch (DSK-24, VIZ-02). */
const blockedLoader = {
  load: () => Promise.reject(new Error("external data loading is disabled")),
  http: () => Promise.reject(new Error("network loading is disabled")),
  file: () => Promise.reject(new Error("direct file loading is disabled")),
  sanitize: async (uri: string) => {
    throw new Error(`external URI blocked: ${uri}`);
  },
};

const cache = new Map<string, string>();
const cacheMax = 48;

/** Renders a chart JSON spec to SVG using lazy-loaded Vega-Lite with network loading disabled. */
export async function renderChartSVG(
  source: string,
  theme: Theme,
  resolvedRows?: Record<string, unknown>[],
  forPrint = false,
): Promise<string> {
  const cacheKey = forPrint || resolvedRows ? "" : `${theme}\0${source}`;
  if (cacheKey) {
    const hit = cache.get(cacheKey);
    if (hit) return hit;
  }

  const { spec } = parseChartSpec(source, resolvedRows);
  const { vega, vegaLite } = await loadEngine();

  let config: Record<string, unknown>;
  if (forPrint) {
    config = lightPrintConfig();
  } else {
    const style = typeof document !== "undefined" ? getComputedStyle(document.documentElement) : null;
    config = vegaConfig(theme, (name) => style?.getPropertyValue(name) ?? "");
  }

  const themedSpec: TopLevelSpec = {
    ...spec,
    config: {
      ...config,
      ...((spec as unknown as Record<string, unknown>).config as Record<string, unknown> | undefined),
    },
  } as TopLevelSpec;

  const compiled = vegaLite.compile(themedSpec);
  const runtime = vega.parse(compiled.spec);
  const view = new vega.View(runtime, {
    loader: blockedLoader as unknown as ReturnType<VegaMod["loader"]>,
    renderer: "none",
  });
  try {
    const svg = await view.toSVG();
    if (cacheKey) {
      if (cache.size >= cacheMax) cache.delete(cache.keys().next().value!);
      cache.set(cacheKey, svg);
    }
    return svg;
  } finally {
    view.finalize();
  }
}

/**
 * Resolves workspace-local `data.file` rows via FileService.ReadTable when a
 * chart spec references a tabular file, resolving relative to docPath first
 * and falling back to workspace-root-relative paths.
 */
export async function resolveChartRows(
  source: string,
  dir: string,
  docPath: string | null = null,
  externalRoots: readonly ExternalRootInfo[] = [],
): Promise<Record<string, unknown>[] | undefined> {
  const parsed = parseChartSpec(source);
  if (!parsed.localFile) return undefined;
  if (!dir) throw new Error(t("desktop.chart.no_workspace"));

  const candidates: string[] = [];
  const target = resolveLink(parsed.localFile, docPath, externalRoots, dir);
  if (target.kind === "outside") {
    throw new Error(`chart data.file outside workspace: ${parsed.localFile}`);
  }
  if (target.kind === "path" && !target.folder) {
    candidates.push(target.path);
  }
  if (!candidates.includes(parsed.localFile)) {
    candidates.push(parsed.localFile);
  }

  let page: Awaited<ReturnType<typeof files.readTable>> | undefined;
  let lastErr: unknown;
  for (const candidate of candidates) {
    try {
      page = await files.readTable({ workspace: dir, path: candidate, limit: 1000 });
      break;
    } catch (e) {
      lastErr = e;
    }
  }
  if (!page) throw lastErr ?? new Error(`cannot read ${parsed.localFile}`);

  return page.rows.map((r) => {
    const obj: Record<string, unknown> = {};
    page.columns.forEach((c, idx) => {
      const raw = r.cells[idx] ?? "";
      if ((c.kind === "number" || c.kind === "integer") && raw.trim() !== "") {
        const n = Number(raw);
        obj[c.name] = Number.isFinite(n) ? n : raw;
      } else {
        obj[c.name] = raw;
      }
    });
    return obj;
  });
}

/** Draws a chart in light print theme for Export as PDF (VIZ-05). */
export async function drawChartForPrint(source: string, resolvedRows?: Record<string, unknown>[]): Promise<string> {
  return renderChartSVG(source, "light", resolvedRows, true);
}

/** Rasterizes a chart to a 2x light-theme PNG for DOCX/XLSX export (VIZ-05). */
export async function drawChartAsPicture(
  source: string,
  resolvedRows?: Record<string, unknown>[],
): Promise<{ png: Uint8Array; width: number; height: number }> {
  const svg = await drawChartForPrint(source, resolvedRows);
  const { width, height } = svgSize(svg);
  const sized = svg.replace(
    /<svg\b([^>]*)>/,
    (_m, attrs: string) => `<svg${attrs.replace(/\s(width|height)="[^"]*"/g, "").replace(/\sstyle="[^"]*"/, "")} width="${width}" height="${height}">`,
  );
  const img = new Image();
  img.src = `data:image/svg+xml;charset=utf-8,${encodeURIComponent(sized)}`;
  await img.decode();
  const scale = 2;
  const canvas = document.createElement("canvas");
  canvas.width = Math.ceil(width * scale);
  canvas.height = Math.ceil(height * scale);
  const g = canvas.getContext("2d");
  if (!g) throw new Error("no canvas context");
  g.fillStyle = "#fff";
  g.fillRect(0, 0, canvas.width, canvas.height);
  g.drawImage(img, 0, 0, canvas.width, canvas.height);
  const blob = await new Promise<Blob | null>((done) => canvas.toBlob(done, "image/png"));
  if (!blob) throw new Error("could not encode chart PNG");
  return { png: new Uint8Array(await blob.arrayBuffer()), width: Math.round(width), height: Math.round(height) };
}

/** Extracts ```chart and ```vega-lite block sources from Markdown (VIZ-05). */
export function chartSources(markdown: string): string[] {
  const out: string[] = [];
  const fence = /^( {0,3})(`{3,}|~{3,})[ \t]*(?:chart|vega-lite)\b[^\n]*\n([\s\S]*?)^ {0,3}\2[`~]*[ \t]*$/gim;
  for (const m of markdown.matchAll(fence)) {
    const indent = m[1].length;
    const body = m[3]
      .split("\n")
      .map((l) => l.replace(new RegExp(`^ {0,${indent}}`), ""))
      .join("\n")
      .replace(/\n+$/, "");
    out.push(body);
  }
  return out;
}

export { chartTokens };
