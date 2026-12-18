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

// Material 3 theme mapping for Vega-Lite charts (VIZ-03).

import type { Theme } from "../theme";

/** CSS design tokens consumed by Vega-Lite chart theming. */
export const chartTokens = [
  "--md-surface-container-lowest",
  "--md-surface-container",
  "--md-primary",
  "--md-secondary",
  "--md-tertiary",
  "--md-error",
  "--md-on-surface",
  "--md-on-surface-variant",
  "--md-outline-variant",
  "--md-font",
] as const;

/** Builds a Vega-Lite config object mapped to Blitz's Material 3 theme tokens. */
export function vegaConfig(theme: Theme, token: (name: (typeof chartTokens)[number]) => string): Record<string, unknown> {
  const get = (name: (typeof chartTokens)[number], fallback: string) => token(name).trim() || fallback;
  const dark = theme === "dark";
  const bg = get("--md-surface-container-lowest", dark ? "#141218" : "#ffffff");
  const fg = get("--md-on-surface", dark ? "#e6e0e9" : "#1d1b20");
  const muted = get("--md-on-surface-variant", dark ? "#cac4d0" : "#49454f");
  const grid = get("--md-outline-variant", dark ? "#49454f" : "#cac4d0");
  const primary = get("--md-primary", dark ? "#d0bcff" : "#6750a4");
  const secondary = get("--md-secondary", dark ? "#ccc2dc" : "#625b71");
  const tertiary = get("--md-tertiary", dark ? "#efb8c8" : "#7d5260");
  const err = get("--md-error", dark ? "#f2b8b5" : "#b3261e");
  const font = get("--md-font", "system-ui, sans-serif");

  return {
    background: bg,
    font,
    title: { color: fg, fontSize: 14, fontWeight: 600, anchor: "start", offset: 10 },
    axis: {
      domainColor: grid,
      gridColor: grid,
      gridOpacity: 0.35,
      tickColor: grid,
      labelColor: muted,
      titleColor: fg,
      labelFontSize: 11,
      titleFontSize: 12,
    },
    legend: {
      labelColor: fg,
      titleColor: fg,
      labelFontSize: 11,
      titleFontSize: 12,
    },
    view: { stroke: "transparent" },
    range: {
      category: [primary, "#0ea5e9", "#10b981", "#f59e0b", tertiary, secondary, err, "#6366f1"],
    },
    mark: { color: primary, tooltip: true },
    bar: { cornerRadiusTopLeft: 3, cornerRadiusTopRight: 3 },
    line: { strokeWidth: 2.2 },
    point: { filled: true, size: 55 },
  };
}

/** Returns a light-mode Vega-Lite config for PDF, DOCX, and XLSX exports. */
export function lightPrintConfig(): Record<string, unknown> {
  return vegaConfig("light", (name) => {
    switch (name) {
      case "--md-surface-container-lowest":
        return "#ffffff";
      case "--md-on-surface":
        return "#1d1b20";
      case "--md-on-surface-variant":
        return "#49454f";
      case "--md-outline-variant":
        return "#d1d5db";
      case "--md-primary":
        return "#4f46e5";
      case "--md-secondary":
        return "#0284c7";
      case "--md-tertiary":
        return "#0d9488";
      case "--md-error":
        return "#dc2626";
      default:
        return "system-ui, sans-serif";
    }
  });
}
