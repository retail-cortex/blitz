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

import { describe, expect, it, vi } from "vitest";

const { mockReadTable } = vi.hoisted(() => ({
  mockReadTable: vi.fn(),
}));

vi.mock("../api", () => ({
  files: { readTable: mockReadTable },
}));

import { chartSources, renderChartSVG, resolveChartRows } from "./chartEngine";
import { parseChartSpec } from "./spec";

describe("chart spec & rendering", () => {
  it("blocks remote data.url per DSK-24 and VIZ-02", () => {
    expect(() =>
      parseChartSpec(
        JSON.stringify({
          mark: "bar",
          data: { url: "https://evil.example/data.csv" },
        }),
      ),
    ).toThrow(/remote data\.url/i);
  });

  it("compiles compact shorthand specs and renders SVG", async () => {
    const raw = JSON.stringify({
      type: "bar",
      title: "Sales by Region",
      x: "region",
      y: "amount",
      data: [
        { region: "North", amount: 30 },
        { region: "South", amount: 45 },
      ],
    });
    const parsed = parseChartSpec(raw);
    expect((parsed.spec as unknown as { mark: { type: string } }).mark.type).toBe("bar");

    const svg = await renderChartSVG(raw, "light");
    expect(svg).toContain("<svg");
    expect(svg).toContain("Sales by Region");
  });

  it("extracts chart and vega-lite fenced blocks from markdown", () => {
    const md = [
      "# Report",
      "```chart",
      '{"type":"line","x":"d","y":"v","data":[]}',
      "```",
      "```vega-lite",
      '{"mark":"point","data":{"values":[]}}',
      "```",
    ].join("\n");
    expect(chartSources(md)).toHaveLength(2);
  });

  it("resolves relative data.file against docPath and falls back to workspace root", async () => {
    const fixtures: Record<string, unknown> = {
      ".agents/scratch/v161-demo/sales.csv": {
        columns: [
          { name: "date", kind: "date" },
          { name: "region", kind: "text" },
          { name: "revenue", kind: "number" },
        ],
        rows: [
          { number: 1, cells: ["2026-01-05", "North", "48000"] },
          { number: 2, cells: ["2026-02-03", "East", "22800"] },
        ],
      },
    };
    mockReadTable.mockImplementation(async (req: { path: string }) => {
      const hit = fixtures[req.path];
      if (!hit) throw new Error("not found");
      return hit;
    });

    try {
      const source = JSON.stringify({
        type: "line",
        title: "Sales Revenue Over Time",
        x: "date",
        y: "revenue",
        series: "region",
        data: { file: "sales.csv" },
      });
      const rows = await resolveChartRows(source, "/workspace", ".agents/scratch/v161-demo/report.md");
      expect(rows).toEqual([
        { date: "2026-01-05", region: "North", revenue: 48000 },
        { date: "2026-02-03", region: "East", revenue: 22800 },
      ]);
      const svg = await renderChartSVG(source, "light", rows);
      expect(svg).toContain("<svg");
      expect(svg).toContain("Sales Revenue Over Time");
    } finally {
      mockReadTable.mockReset();
    }
  });
});
