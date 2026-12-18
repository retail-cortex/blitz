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
  columnLetter,
  formatCellDisplay,
  parseClipboardBlock,
  parseFilter,
  profileClientColumns,
  queryClientRows,
  serializeDelimited,
  serializeMarkdownTable,
} from "./clientTable";

describe("clientTable", () => {
  it("parses and applies column filters", () => {
    expect(parseFilter("empty")?.("")).toBe(true);
    expect(parseFilter("!empty")?.("x")).toBe(true);
    expect(parseFilter("10..20")?.("15")).toBe(true);
    expect(parseFilter("10..20")?.("25")).toBe(false);
    expect(parseFilter(">5")?.("6")).toBe(true);
    expect(parseFilter("<=5")?.("5")).toBe(true);
    expect(parseFilter("=north")?.("NORTH")).toBe(true);
    expect(parseFilter("!=north")?.("south")).toBe(true);
    expect(parseFilter("abc")?.("xAbCy")).toBe(true);
  });

  it("queries, sorts, and profiles rows", () => {
    const rows = [
      { number: 1, cells: ["North", "10", "2026-01-01"] },
      { number: 2, cells: ["South", "30", "2026-02-01"] },
      { number: 3, cells: ["North", "", "2026-01-15"] },
    ];
    const matched = queryClientRows(rows, "north", { 1: "!empty" }, { column: 1, desc: true });
    expect(matched).toHaveLength(1);
    expect(matched[0].number).toBe(1);

    const cols = profileClientColumns(["region", "amount", "day"], rows.map((r) => r.cells));
    expect(cols[0].distinct).toBe(2);
    expect(cols[1].kind).toBe("number");
    expect(cols[1].empty).toBe(1);
    expect(cols[1].sum).toBe(40);
    expect(cols[1].mean).toBe(20);
    expect(cols[2].kind).toBe("date");
  });

  it("serializes CSV/Markdown and parses pasted spreadsheet blocks", () => {
    expect(serializeDelimited(["a", "b"], [["hello, world", 'say "hi"']])).toBe('a,b\n"hello, world","say ""hi"""');
    expect(serializeMarkdownTable(["a", "b"], [["1", "x|y"]])).toBe("| a | b |\n| --- | --- |\n| 1 | x\\|y |");
    expect(parseClipboardBlock("1\t2\n3\t4\n")).toEqual([
      ["1", "2"],
      ["3", "4"],
    ]);
    expect(formatCellDisplay("12500", "integer")).toBe((12500).toLocaleString());
    expect(columnLetter(0)).toBe("A");
    expect(columnLetter(25)).toBe("Z");
    expect(columnLetter(26)).toBe("AA");
    expect(columnLetter(701)).toBe("ZZ");
    expect(columnLetter(702)).toBe("AAA");
  });
});
