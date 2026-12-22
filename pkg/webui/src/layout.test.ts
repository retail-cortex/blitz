/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


import { describe, expect, it } from "vitest";
import { panelWidth } from "./layout";

describe("panelWidth", () => {
  it.each([
    { name: "the saved width", saved: 500, fallback: 420, min: 340, max: 800, want: 500 },
    { name: "the fallback when unset", saved: 0, fallback: 420, min: 340, max: 800, want: 420 },
    { name: "a wide display's width on a narrow one", saved: 1400, fallback: 420, min: 340, max: 700, want: 700 },
    { name: "never below the minimum", saved: 100, fallback: 420, min: 340, max: 800, want: 340 },
    { name: "a window too small for the maximum", saved: 500, fallback: 420, min: 340, max: 200, want: 340 },
  ])("$name", ({ saved, fallback, min, max, want }) => expect(panelWidth(saved, fallback, min, max)).toBe(want));
});
