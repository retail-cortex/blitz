/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { sampleParams, tableRows, templated } from "./dataStep";

describe("a data step's Try it", () => {
  it("asks for the templates' samples and types what's typed", () => {
    expect(templated("{{ input }}")).toBe(true);
    expect(templated("42")).toBe(false);
    expect(sampleParams([["n", "3"], ["who", "Ada"], ["paid", "true"]])).toEqual({ n: 3, who: "Ada", paid: true });
  });

  it("shows a table's rows as text", () => {
    expect(tableRows('[[1, "Ada", null, {"a": 1}], [2.5, true]]')).toEqual([
      ["1", "Ada", "", '{"a":1}'],
      ["2.5", "true"],
    ]);
    expect(tableRows("")).toEqual([]);
    expect(tableRows("{")).toEqual([]);
    expect(tableRows('{"rows": 1}')).toEqual([]);
    expect(tableRows("[1]")).toEqual([[]]);
  });
});
