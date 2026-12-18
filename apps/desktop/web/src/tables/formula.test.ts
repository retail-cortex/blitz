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

import { describe, expect, it } from "vitest";
import {
  applyFormulaSuggestion,
  formatCellWithStyle,
  generateFillValue,
  getFormulaSuggestions,
  parseCellFormat,
  serializeCellFormat,
  shiftFormula,
} from "./formula";

describe("spreadsheet formulas, fill series, and cell formatting", () => {
  it("shifts relative references while respecting $ locks and string literals", () => {
    expect(shiftFormula("=B2*2", 1, 0)).toBe("=B3*2");
    expect(shiftFormula("=B2+C2", 2, 1)).toBe("=C4+D4");
    expect(shiftFormula("=SUM($B$2:B5)", 2, 1)).toBe("=SUM($B$2:C7)");
    expect(shiftFormula('=IF(B2>0,"B2","C3")', 1, 0)).toBe('=IF(B3>0,"B2","C3")');
    expect(shiftFormula("=$B2+B$2", 3, 2)).toBe("=$B5+D$2");
  });

  it("generates series copy with increment for formulas, dates, numbers, and labeled counters", () => {
    expect(generateFillValue("=B2*C2", 1, "row")).toBe("=B3*C3");
    expect(generateFillValue("=B2*C2", 1, "col")).toBe("=C2*D2");
    expect(generateFillValue("2026-01-30", 3, "row")).toBe("2026-02-02");
    expect(generateFillValue("10", 2, "row")).toBe("12");
    expect(generateFillValue("1.5", 1, "row")).toBe("2.5");
    expect(generateFillValue("Q1", 1, "row")).toBe("Q2");
    expect(generateFillValue("Item-08", 3, "row")).toBe("Item-11");
    expect(generateFillValue("North", 2, "row")).toBe("North");
  });

  it("autocompletes Excel functions and column ranges", () => {
    const items = getFormulaSuggestions("=su", 3, ["Department", "Budget", "Actual"], 4, 1);
    expect(items.some((s) => s.kind === "fn" && s.insertText === "SUM(")).toBe(true);
    expect(items.some((s) => s.kind === "fn" && s.insertText === "SUMIF(")).toBe(true);

    const applied = applyFormulaSuggestion("=su", 3, items[0]);
    expect(applied.text).toBe("=SUM(");
    expect(applied.cursor).toBe(5);

    const rangeItems = getFormulaSuggestions("=SUM(bud", 8, ["Department", "Budget", "Actual"], 4, 1);
    expect(rangeItems.some((s) => s.kind === "range" && s.insertText === "B2:B5")).toBe(true);
  });

  it("parses and formats currency, percent, number, and integer cells", () => {
    const fmt = parseCellFormat(serializeCellFormat({ num_fmt: "currency", bold: true, align: "right" }));
    expect(fmt.bold).toBe(true);
    expect(formatCellWithStyle("1234.5", "number", fmt)).toContain("1,234.50");
    expect(formatCellWithStyle("1234.5", "number", fmt)).toContain("$");
    expect(formatCellWithStyle("0.425", "number", { num_fmt: "percent" })).toBe("42.5%");
    expect(formatCellWithStyle("1234.5", "number", { num_fmt: "number" })).toBe((1234.5).toLocaleString(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 }));
    expect(formatCellWithStyle("1234.6", "number", { num_fmt: "integer" })).toBe((1235).toLocaleString());
  });
});
