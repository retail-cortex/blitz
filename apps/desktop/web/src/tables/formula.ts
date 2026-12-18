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

// Spreadsheet formula autocomplete, relative reference shifting for series
// fill-with-increment, and cell formatting helpers.

import { columnLetter, formatCellDisplay } from "./clientTable";

/** Supported Excel formula function entry for autocomplete. */
export interface FormulaFunction {
  name: string;
  signature: string;
  summary: string;
}

/** Built-in Excel functions supported by excelize's formula engine. */
export const FORMULA_CATALOG: readonly FormulaFunction[] = [
  { name: "SUM", signature: "SUM(number1, [number2], ...)", summary: "Sum numbers or a cell range" },
  { name: "AVERAGE", signature: "AVERAGE(number1, [number2], ...)", summary: "Arithmetic mean of values" },
  { name: "COUNT", signature: "COUNT(value1, [value2], ...)", summary: "Count cells containing numbers" },
  { name: "COUNTA", signature: "COUNTA(value1, [value2], ...)", summary: "Count non-empty cells" },
  { name: "MIN", signature: "MIN(number1, [number2], ...)", summary: "Smallest value in range" },
  { name: "MAX", signature: "MAX(number1, [number2], ...)", summary: "Largest value in range" },
  { name: "MEDIAN", signature: "MEDIAN(number1, ...)", summary: "Median of numeric values" },
  { name: "PRODUCT", signature: "PRODUCT(number1, ...)", summary: "Multiply values in range" },
  { name: "IF", signature: "IF(test, value_if_true, [value_if_false])", summary: "Conditional branch" },
  { name: "SUMIF", signature: "SUMIF(range, criteria, [sum_range])", summary: "Sum cells matching criteria" },
  { name: "COUNTIF", signature: "COUNTIF(range, criteria)", summary: "Count cells matching criteria" },
  { name: "VLOOKUP", signature: "VLOOKUP(lookup, range, col_index, [approx])", summary: "Look up value in leftmost column" },
  { name: "ROUND", signature: "ROUND(number, num_digits)", summary: "Round to decimal places" },
  { name: "ABS", signature: "ABS(number)", summary: "Absolute value" },
  { name: "LEN", signature: "LEN(text)", summary: "Length of text string" },
  { name: "CONCAT", signature: "CONCAT(text1, ...)", summary: "Join text values" },
  { name: "UPPER", signature: "UPPER(text)", summary: "Convert text to uppercase" },
  { name: "LOWER", signature: "LOWER(text)", summary: "Convert text to lowercase" },
  { name: "TRIM", signature: "TRIM(text)", summary: "Remove extra spaces" },
  { name: "TODAY", signature: "TODAY()", summary: "Current date" },
  { name: "NOW", signature: "NOW()", summary: "Current date and time" },
];

/** Single autocomplete suggestion item for a formula editor. */
export interface FormulaSuggestion {
  kind: "fn" | "range";
  label: string;
  insertText: string;
  detail: string;
  cursorOffset: number;
}

/** Extracts the active token immediately preceding cursorPos in a formula string. */
export function activeFormulaToken(draft: string, cursorPos: number): { token: string; start: number } | null {
  if (!draft.startsWith("=")) return null;
  const pos = Math.max(1, Math.min(cursorPos, draft.length));
  const before = draft.slice(1, pos);
  const m = before.match(/[A-Za-z_][A-Za-z0-9_]*$/);
  if (!m) {
    // Immediately after "(" or "," or "=" suggest top functions + column ranges.
    const tail = before.slice(-1);
    if (before === "" || tail === "(" || tail === "," || tail === "+" || tail === "-" || tail === "*" || tail === "/") {
      return { token: "", start: pos };
    }
    return null;
  }
  return { token: m[0], start: pos - m[0].length };
}

/** Returns matching formula functions and column range suggestions at cursorPos. */
export function getFormulaSuggestions(
  draft: string,
  cursorPos: number,
  columnNames: readonly string[],
  rowCount: number,
  rowNumberOffset: number,
): FormulaSuggestion[] {
  const tok = activeFormulaToken(draft, cursorPos);
  if (!tok) return [];
  const q = tok.token.toUpperCase();
  const out: FormulaSuggestion[] = [];

  for (const fn of FORMULA_CATALOG) {
    if (!q || fn.name.startsWith(q) || fn.name.includes(q)) {
      const insertText = fn.name === "TODAY" || fn.name === "NOW" ? `${fn.name}()` : `${fn.name}(`;
      out.push({
        kind: "fn",
        label: fn.signature,
        insertText,
        detail: fn.summary,
        cursorOffset: insertText.length,
      });
    }
  }

  if (rowCount > 0) {
    const startRow = 1 + rowNumberOffset;
    const endRow = rowCount + rowNumberOffset;
    for (let i = 0; i < columnNames.length; i++) {
      const letter = columnLetter(i);
      const name = columnNames[i] ?? "";
      if (!q || letter.startsWith(q) || name.toUpperCase().includes(q)) {
        const range = startRow === endRow ? `${letter}${startRow}` : `${letter}${startRow}:${letter}${endRow}`;
        out.push({
          kind: "range",
          label: range,
          insertText: range,
          detail: name,
          cursorOffset: range.length,
        });
      }
    }
  }
  return out.slice(0, 8);
}

/** Applies a chosen FormulaSuggestion into draft and returns updated text and cursor position. */
export function applyFormulaSuggestion(
  draft: string,
  cursorPos: number,
  suggestion: FormulaSuggestion,
): { text: string; cursor: number } {
  const tok = activeFormulaToken(draft, cursorPos);
  if (!tok) return { text: draft, cursor: cursorPos };
  const head = draft.slice(0, tok.start);
  const tail = draft.slice(cursorPos);
  const text = head + suggestion.insertText + tail;
  return { text, cursor: tok.start + suggestion.cursorOffset };
}

function colIndexFromLetters(letters: string): number {
  let idx = 0;
  const up = letters.toUpperCase();
  for (let i = 0; i < up.length; i++) {
    idx = idx * 26 + (up.charCodeAt(i) - 64);
  }
  return idx - 1;
}

/**
 * Shifts relative cell references (e.g. B2, A2:C5) in an Excel formula by (dRow, dCol),
 * preserving "$" absolute anchors and ignoring string literals or sheet names.
 */
export function shiftFormula(formula: string, dRow: number, dCol: number): string {
  if (!formula.startsWith("=") || (dRow === 0 && dCol === 0)) return formula;
  // Tokenize string literals ("...") so we don't mutate quoted text.
  let out = "";
  let i = 0;
  while (i < formula.length) {
    if (formula[i] === '"') {
      let j = i + 1;
      while (j < formula.length) {
        if (formula[j] === '"' && formula[j + 1] === '"') {
          j += 2;
          continue;
        }
        if (formula[j] === '"') {
          j++;
          break;
        }
        j++;
      }
      out += formula.slice(i, j);
      i = j;
      continue;
    }
    const rest = formula.slice(i);
    const m = rest.match(/^(\$?)([A-Za-z]{1,3})(\$?)([1-9][0-9]{0,6})(?![A-Za-z0-9_(])/);
    if (m) {
      const prevChar = i > 0 ? formula[i - 1] : "";
      if (/[A-Za-z0-9_.]/.test(prevChar)) {
        out += formula[i];
        i++;
        continue;
      }
      const [, colLock, colStr, rowLock, rowStr] = m;
      let nextCol = colIndexFromLetters(colStr);
      if (!colLock) nextCol = Math.max(0, nextCol + dCol);
      let nextRow = Number(rowStr);
      if (!rowLock) nextRow = Math.max(1, nextRow + dRow);
      out += `${colLock}${columnLetter(nextCol)}${rowLock}${nextRow}`;
      i += m[0].length;
      continue;
    }
    out += formula[i];
    i++;
  }
  return out;
}

/**
 * Generates the next filled cell value for series copy with increment:
 * shifts formulas, increments ISO dates by days, increments numbers & trailing
 * numeric labels (e.g. "Q1" -> "Q2"), and repeats plain text.
 */
export function generateFillValue(sourceInput: string, step: number, axis: "row" | "col"): string {
  if (step === 0 || sourceInput === "") return sourceInput;
  if (sourceInput.startsWith("=")) {
    return shiftFormula(sourceInput, axis === "row" ? step : 0, axis === "col" ? step : 0);
  }
  const trimmed = sourceInput.trim();
  // ISO date YYYY-MM-DD: increment by step days.
  if (/^\d{4}-\d{2}-\d{2}$/.test(trimmed)) {
    const [y, m, d] = trimmed.split("-").map(Number);
    const dt = new Date(Date.UTC(y, m - 1, d + step));
    if (!Number.isNaN(dt.getTime())) {
      return dt.toISOString().slice(0, 10);
    }
  }
  // Pure number: increment by step.
  if (/^-?\d+(?:\.\d+)?$/.test(trimmed)) {
    const n = Number(trimmed);
    if (Number.isFinite(n)) {
      return String(Number((n + step).toFixed(10)));
    }
  }
  // Text with trailing integer (e.g. "Q1", "Item 3", "Week-10").
  const trail = sourceInput.match(/^(.*?)(\d+)$/);
  if (trail) {
    const [, prefix, digits] = trail;
    const next = Math.max(0, Number(digits) + step);
    const padded = digits.length > 1 && digits.startsWith("0") ? String(next).padStart(digits.length, "0") : String(next);
    return `${prefix}${padded}`;
  }
  return sourceInput;
}

/** Display formatting specification persisted in .xlsx cells. */
export interface CellFormat {
  num_fmt?: "general" | "number" | "currency" | "percent" | "integer" | "date";
  bold?: boolean;
  italic?: boolean;
  align?: "left" | "center" | "right" | "default";
}

/** Parses a JSON CellFormat string returned by the backend (empty -> {}). */
export function parseCellFormat(raw: string | undefined): CellFormat {
  if (!raw) return {};
  try {
    const parsed = JSON.parse(raw) as CellFormat;
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch {
    return {};
  }
}

/** Encodes a CellFormat patch as compact JSON. */
export function serializeCellFormat(fmt: CellFormat): string {
  return JSON.stringify(fmt);
}

/** Formats a cell string according to its explicit CellFormat or column kind. */
export function formatCellWithStyle(value: string, kind: string, fmt?: CellFormat): string {
  const s = value.trim();
  if (s === "") return "";
  const nf = fmt?.num_fmt;
  if (!nf || nf === "general") {
    return formatCellDisplay(value, kind);
  }
  const n = Number(s);
  if (nf === "date") return value;
  if (!Number.isFinite(n)) return value;
  switch (nf) {
    case "currency":
      return n.toLocaleString(undefined, { style: "currency", currency: "USD", minimumFractionDigits: 2, maximumFractionDigits: 2 });
    case "percent":
      return `${(n * 100).toLocaleString(undefined, { minimumFractionDigits: 1, maximumFractionDigits: 1 })}%`;
    case "number":
      return n.toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
    case "integer":
      return Math.round(n).toLocaleString();
    default:
      return formatCellDisplay(value, kind);
  }
}
