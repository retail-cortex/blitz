/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { afterClosing, tabsToClose, type CloseWhich } from "./tabMenu";

const tabs = [
  { path: "a", dirty: false },
  { path: "b", dirty: true },
  { path: "c", dirty: false },
  { path: "d", dirty: true },
];

describe("tabsToClose", () => {
  it.each<[CloseWhich, string, string[]]>([
    ["this", "b", ["b"]],
    ["others", "b", ["a", "c", "d"]],
    ["right", "b", ["c", "d"]],
    ["right", "d", []],
    ["right", "missing", []],
    ["saved", "b", ["a", "c"]],
    ["all", "c", ["a", "b", "c", "d"]],
  ])("%s on %s", (which, path, want) => {
    expect(tabsToClose(tabs, path, which).map((t) => t.path)).toEqual(want);
  });
});

describe("afterClosing", () => {
  it.each<[string, string | null, string[], string[], string | null]>([
    ["keeps an open active tab", "a", ["b", "c"], ["a", "d"], "a"],
    ["moves to the next tab that stays", "b", ["b", "c"], ["a", "d"], "d"],
    ["else the one before", "d", ["c", "d"], ["a", "b"], "b"],
    ["none when all close", "a", ["a", "b", "c", "d"], [], null],
    ["none active stays none", null, ["a"], ["b", "c", "d"], null],
    ["no tabs, no active", null, ["a", "b", "c", "d"], [], null],
  ])("%s", (_, active, closed, left, want) => {
    const r = afterClosing(tabs, active, new Set(closed));
    expect(r.tabs.map((t) => t.path)).toEqual(left);
    expect(r.active).toBe(want);
  });
});
