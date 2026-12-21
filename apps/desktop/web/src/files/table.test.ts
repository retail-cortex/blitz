/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */
import { describe, expect, it } from "vitest";
import { activeFilters, nextSort, offsetFor, pageRange, rowOfLine } from "./table";

describe("table viewer rules", () => {
  it("cycles a column's sort: ascending, descending, off; another column starts ascending", () => {
    expect(nextSort(null, 2)).toEqual({ column: 2, desc: false });
    expect(nextSort({ column: 2, desc: false }, 2)).toEqual({ column: 2, desc: true });
    expect(nextSort({ column: 2, desc: true }, 2)).toBeNull();
    expect(nextSort({ column: 2, desc: true }, 0)).toEqual({ column: 0, desc: false });
  });
  it("opens a search hit's line at the page that holds its row", () => {
    expect(rowOfLine(undefined)).toBeUndefined();
    expect(rowOfLine(1)).toBeUndefined();
    expect(rowOfLine(2)).toBe(1);
    expect(offsetFor(1)).toBe(0);
    expect(offsetFor(100)).toBe(0);
    expect(offsetFor(101)).toBe(100);
    expect(offsetFor(0)).toBe(0);
  });
  it("names a page's range and keeps only the filters that say something", () => {
    expect(pageRange(100, 100)).toBe("101–200");
    expect(pageRange(0, 0)).toBe("0");
    expect(activeFilters({ 0: " >5 ", 2: "  ", 3: "north" })).toEqual([
      { column: 0, expr: ">5" },
      { column: 3, expr: "north" },
    ]);
  });
});
