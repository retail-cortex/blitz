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

// Client-side search, filtering, sorting, profiling, and serialization for
// in-memory tables (DataTableView, MarkdownTable, small charts). Mirrors the
// filter syntax of pkg/engine/table/query.go.

import type { Sort } from "../files/table";

/** Semantic column kind used for client-side formatting and profiling. */
export type ColumnKind = "number" | "integer" | "boolean" | "date" | "timestamp" | "json" | "text" | "empty" | "string" | "other";

/** Profiled summary metadata for a column in an in-memory table. */
export interface ClientColumn {
  name: string;
  kind: ColumnKind;
  empty: number;
  distinct: number;
  min?: number;
  max?: number;
  sum?: number;
  mean?: number;
  intent?: string;
}

/** One row in an in-memory table with its 1-based original row number. */
export interface ClientRow {
  number: number; // 1-based original row number
  cells: string[];
}

/** Predicate function matching a cell's raw text against a filter expression. */
export type FilterMatcher = (cell: string) => boolean;

/** Parses a filter expression matching pkg/engine/table/query.go syntax. */
export function parseFilter(expr: string): FilterMatcher | null {
  const e = expr.trim();
  if (!e) return null;
  const low = e.toLowerCase();
  if (low === "empty") return (cell) => cell.trim() === "";
  if (low === "!empty") return (cell) => cell.trim() !== "";

  const dots = e.indexOf("..");
  if (dots >= 0) {
    const a = Number(e.slice(0, dots).trim());
    const b = Number(e.slice(dots + 2).trim());
    if (e.slice(0, dots).trim() !== "" && e.slice(dots + 2).trim() !== "" && Number.isFinite(a) && Number.isFinite(b)) {
      const lo = Math.min(a, b);
      const hi = Math.max(a, b);
      return (cell) => {
        const s = cell.trim();
        if (s === "") return false;
        const n = Number(s);
        return Number.isFinite(n) && n >= lo && n <= hi;
      };
    }
  }

  for (const op of [">=", "<=", "!=", ">", "<", "="] as const) {
    if (!e.startsWith(op)) continue;
    const rest = e.slice(op.length).trim();
    const restLow = rest.toLowerCase();
    const num = Number(rest);
    const isNum = rest !== "" && Number.isFinite(num);
    if (!isNum && op !== "=" && op !== "!=") return null;
    if (op === "=" || op === "!=") {
      return (cell) => {
        const s = cell.trim();
        let eq = s.toLowerCase() === restLow;
        if (isNum && s !== "") {
          const n = Number(s);
          if (Number.isFinite(n)) eq = n === num;
        }
        return op === "=" ? eq : !eq;
      };
    }
    return (cell) => {
      const s = cell.trim();
      if (s === "") return false;
      const n = Number(s);
      if (!Number.isFinite(n)) return false;
      if (op === ">") return n > num;
      if (op === ">=") return n >= num;
      if (op === "<") return n < num;
      return n <= num;
    };
  }

  return (cell) => cell.toLowerCase().includes(low);
}

/** Filters and sorts rows in memory without mutating the source array. */
export function queryClientRows(
  rows: readonly ClientRow[],
  search: string,
  filters: Record<number, string>,
  sort: Sort | null,
): ClientRow[] {
  const s = search.trim().toLowerCase();
  const matchers: [number, FilterMatcher][] = [];
  for (const [k, v] of Object.entries(filters)) {
    const m = parseFilter(v);
    if (m) matchers.push([Number(k), m]);
  }

  const out = rows.filter((r) => {
    for (const [col, m] of matchers) {
      if (!m(r.cells[col] ?? "")) return false;
    }
    if (s && !r.cells.some((c) => c.toLowerCase().includes(s))) return false;
    return true;
  });

  if (sort) {
    const { column, desc } = sort;
    out.sort((a, b) => {
      const av = (a.cells[column] ?? "").trim();
      const bv = (b.cells[column] ?? "").trim();
      if (av === "" && bv === "") return a.number - b.number;
      if (av === "") return 1;
      if (bv === "") return -1;
      const an = Number(av);
      const bn = Number(bv);
      let cmp: number;
      if (Number.isFinite(an) && Number.isFinite(bn)) {
        cmp = an - bn;
      } else {
        cmp = av.localeCompare(bv, undefined, { sensitivity: "base" });
      }
      if (cmp === 0) return a.number - b.number;
      return desc ? -cmp : cmp;
    });
  }
  return out;
}

/** Profiles columns from in-memory rows (distinct, empty, numeric range/sum/mean). */
export function profileClientColumns(headers: readonly string[], rows: readonly string[][], types?: readonly string[]): ClientColumn[] {
  return headers.map((name, colIdx) => {
    let empty = 0;
    let nums = 0;
    let dates = 0;
    let texts = 0;
    let min = Infinity;
    let max = -Infinity;
    let sum = 0;
    const distinct = new Set<string>();
    for (const row of rows) {
      const v = (row[colIdx] ?? "").trim();
      if (v === "") {
        empty++;
        continue;
      }
      if (distinct.size < 10_000) distinct.add(v);
      const n = Number(v);
      if (Number.isFinite(n)) {
        nums++;
        if (n < min) min = n;
        if (n > max) max = n;
        sum += n;
      } else if (/^\d{4}-\d{2}-\d{2}/.test(v) && !Number.isNaN(Date.parse(v))) {
        dates++;
      } else {
        texts++;
      }
    }
    let kind: ColumnKind = (types?.[colIdx] as ColumnKind) || "text";
    if (!types?.[colIdx]) {
      if (nums + dates + texts === 0) kind = "empty";
      else if (texts === 0 && dates === 0) kind = "number";
      else if (texts === 0 && nums === 0) kind = "date";
      else kind = "text";
    }
    const isNum = kind === "number" || kind === "integer";
    return {
      name,
      kind,
      empty,
      distinct: distinct.size,
      min: isNum && nums > 0 ? min : undefined,
      max: isNum && nums > 0 ? max : undefined,
      sum: isNum && nums > 0 ? sum : undefined,
      mean: isNum && nums > 0 ? sum / nums : undefined,
    };
  });
}

/** Escapes and formats columns + rows as RFC 4180 CSV or TSV. */
export function serializeDelimited(headers: readonly string[], rows: readonly string[][], delimiter: "," | "\t" = ","): string {
  const esc = (cell: string) => {
    if (delimiter === "\t") return cell.replace(/[\t\r\n]/g, " ");
    if (/[",\r\n]/.test(cell)) return `"${cell.replace(/"/g, '""')}"`;
    return cell;
  };
  return [headers.map(esc).join(delimiter), ...rows.map((r) => headers.map((_, i) => esc(r[i] ?? "")).join(delimiter))].join("\n");
}

/** Formats columns + rows as a GitHub-Flavored Markdown table. */
export function serializeMarkdownTable(headers: readonly string[], rows: readonly string[][]): string {
  const esc = (cell: string) => cell.replace(/\|/g, "\\|").replace(/\r?\n/g, " ");
  const head = `| ${headers.map(esc).join(" | ")} |`;
  const sep = `| ${headers.map(() => "---").join(" | ")} |`;
  const body = rows.map((r) => `| ${headers.map((_, i) => esc(r[i] ?? "")).join(" | ")} |`);
  return [head, sep, ...body].join("\n");
}

/** Parses a pasted TSV/CSV block from a spreadsheet or clipboard. */
export function parseClipboardBlock(text: string): string[][] {
  const trimmed = text.replace(/\r\n/g, "\n").replace(/\n$/, "");
  if (!trimmed) return [];
  const delim = trimmed.includes("\t") ? "\t" : ",";
  return trimmed.split("\n").map((line) => line.split(delim));
}

/** Formats numeric strings nicely with locale separators while keeping non-numbers intact. */
export function formatCellDisplay(value: string, kind: string): string {
  const s = value.trim();
  if (s === "") return "";
  if (kind === "number" || kind === "integer") {
    const n = Number(s);
    if (Number.isFinite(n) && !/[eE]/.test(s) && Math.abs(n) >= 1000 && Number.isInteger(n)) {
      return n.toLocaleString();
    }
  }
  return value;
}

/** Converts a 0-based column index to its Excel column letter designation (0 -> "A", 26 -> "AA"). */
export function columnLetter(index: number): string {
  if (index < 0 || !Number.isFinite(index)) return "";
  let n = Math.floor(index);
  let out = "";
  while (n >= 0) {
    out = String.fromCharCode(65 + (n % 26)) + out;
    n = Math.floor(n / 26) - 1;
  }
  return out;
}
