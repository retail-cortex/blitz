/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { chartGeometry, ringDash } from "./chartMath";
import { Bars, Columns, ScoreRing, Sparkline, gradeTone, type Bar, type Column } from "./charts";

describe("ringDash", () => {
  it.each([
    { name: "full score", score: 5, r: 10, ratio: 1 },
    { name: "zero score", score: 0, r: 10, ratio: 0 },
    { name: "mid score", score: 2.5, r: 10, ratio: 0.5 },
    { name: "clamps above 5", score: 9, r: 10, ratio: 1 },
    { name: "clamps below 0", score: -2, r: 10, ratio: 0 },
  ])("$name", ({ score, r, ratio }) => {
    const circ = 2 * Math.PI * r;
    const { dash, gap } = ringDash(score, r);
    expect(dash).toBeCloseTo(circ * ratio, 6);
    expect(gap).toBeCloseTo(circ * (1 - ratio), 6);
  });
});

describe("chartGeometry", () => {
  it("computes step, column scale and scaled line points", () => {
    const g = chartGeometry([10, 20], [5, 10], 200, 100);
    expect(g.step).toBe(100);
    expect(g.columnScale).toBeCloseTo(4.75, 6);
    expect(g.line).toBe("50.0,52.5 150.0,5.0");
  });

  it.each([
    { name: "empty inputs", totals: [] as number[], values: [] as number[], step: 100, scale: 0, line: "" },
    { name: "single value omits line", totals: [10], values: [5], step: 100, scale: 9.5, line: "" },
    { name: "all-zero line sits on baseline", totals: [0, 0], values: [0, 0], step: 50, scale: 0, line: "25.0,100.0 75.0,100.0" },
  ])("$name", ({ totals, values, step, scale, line }) => {
    const g = chartGeometry(totals, values, 100, 100);
    expect(g.step).toBe(step);
    expect(g.columnScale).toBeCloseTo(scale, 6);
    expect(g.line).toBe(line);
  });
});

describe("gradeTone", () => {
  it.each([
    { grade: "A", want: "grade-a" },
    { grade: "D", want: "grade-d" },
    { grade: "", want: "grade-none" },
  ])("maps $grade to $want", ({ grade, want }) => {
    expect(gradeTone(grade)).toBe(want);
  });
});

describe("ScoreRing", () => {
  it("renders a graded ring with score arc and subtitle", () => {
    const html = renderToStaticMarkup(<ScoreRing score={4.2} grade="A" label="Health A" sub="4.2/5" />);
    expect(html).toContain('class="score-ring grade-a"');
    expect(html).toContain('aria-label="Health A"');
    expect(html).toContain('class="score-ring-value"');
    expect(html).toContain(">A<");
    expect(html).toContain(">4.2/5<");
  });

  it("renders an empty ring when score is zero and grade is empty", () => {
    const html = renderToStaticMarkup(<ScoreRing score={0} grade="" label="Unscored" />);
    expect(html).toContain('class="score-ring grade-none"');
    expect(html).not.toContain('class="score-ring-value"');
    expect(html).toContain(">–<");
  });
});

describe("Bars", () => {
  it("renders labelled horizontal bars clamped to 0..100%", () => {
    const bars: Bar[] = [
      { label: "Tests", value: 0.75, text: "75%", tone: "ok" },
      { label: "Overflow", value: 1.5, text: "150%" },
      { label: "Negative", value: -0.2, text: "0%" },
    ];
    const html = renderToStaticMarkup(<Bars bars={bars} label="Checks" />);
    expect(html).toContain('role="list"');
    expect(html).toContain('aria-label="Tests: 75%"');
    expect(html).toContain("width:75%");
    expect(html).toContain("width:100%");
    expect(html).toContain("width:0%");
  });
});

describe("Columns", () => {
  it("renders stacked segments, titles, and line overlay", () => {
    const columns: Column[] = [
      {
        key: "2026-12-10",
        title: "Dec 10",
        line: 3,
        parts: [
          { value: 4, tone: "ok" },
          { value: 0, tone: "skip" },
          { value: 2, tone: "warn" },
        ],
      },
      {
        key: "2026-12-11",
        title: "Dec 11",
        line: 6,
        parts: [{ value: 6, tone: "ok" }],
      },
    ];
    const html = renderToStaticMarkup(<Columns columns={columns} label="Daily activity" />);
    expect(html).toContain('aria-label="Daily activity"');
    expect(html).toContain("<title>Dec 10</title>");
    expect(html).toContain("<title>Dec 11</title>");
    expect(html).toContain('class="chart-part ok"');
    expect(html).toContain('class="chart-part warn"');
    expect(html).not.toContain('class="chart-part skip"');
    expect(html).toContain('class="chart-line"');
  });
});

describe("Sparkline", () => {
  it("returns empty markup for fewer than two values", () => {
    expect(renderToStaticMarkup(<Sparkline values={[4]} label="Trend" />)).toBe("");
  });

  it("renders a polyline for two or more values", () => {
    const html = renderToStaticMarkup(<Sparkline values={[1, 3, 2]} label="Trend" />);
    expect(html).toContain('class="sparkline"');
    expect(html).toContain('aria-label="Trend"');
    expect(html).toContain("<polyline");
  });
});
