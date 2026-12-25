/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


import { describe, expect, it } from "vitest";
import { filterMenu, keyedMenuEntries, menuPosition, nudge, type MenuEntry } from "./controls";

describe("menuPosition", () => {
  const anchor = { top: 800, bottom: 826, left: 1200, right: 1300 };
  it.each([
    { placement: "down start", want: { bottom: 104, left: 1200, maxHeight: 788 } }, // no room below: flipped
    { placement: "up start", want: { bottom: 104, left: 1200, maxHeight: 788 } },
    { placement: "up end", want: { bottom: 104, right: 140, maxHeight: 788 } },
  ])("$placement", ({ placement, want }) => expect(menuPosition(anchor, placement, 1440, 900)).toEqual(want));

  it("keeps its side when that has room", () => {
    expect(menuPosition({ top: 40, bottom: 66, left: 0, right: 10 }, "down start", 1440, 900)).toEqual({ top: 70, left: 0, maxHeight: 822 });
  });
  it("flips up to down near the top", () => {
    expect(menuPosition({ top: 40, bottom: 66, left: 0, right: 10 }, "up start", 1440, 900)).toEqual({ top: 70, left: 0, maxHeight: 822 });
  });
  it("leaves a menu some height where there's hardly room", () => {
    expect(menuPosition({ top: 50, bottom: 60, left: 0, right: 10 }, "down start", 1440, 100).maxHeight).toBe(120);
  });
});

describe("nudge", () => {
  it.each([
    { name: "inside the window", box: { top: 100, bottom: 300, left: 100, right: 340 }, want: { x: 0, y: 0 } },
    { name: "past the right edge", box: { top: 100, bottom: 300, left: 1300, right: 1540 }, want: { x: -108, y: 0 } },
    { name: "past the bottom", box: { top: 800, bottom: 1000, left: 100, right: 340 }, want: { x: 0, y: -108 } },
    { name: "past the left and top", box: { top: -20, bottom: 180, left: -5, right: 235 }, want: { x: 13, y: 28 } },
  ])("$name", ({ box, want }) => expect(nudge(box, 1440, 900)).toEqual(want));
});

describe("filterMenu", () => {
  const noop = () => {};
  const items: MenuEntry[] = [
    { heading: "Gemini" },
    { label: "gemini-4-carbon", detail: "$2 in", onSelect: noop },
    { label: "gemini-3.8-flash", detail: "fast", onSelect: noop },
    { heading: "Ollama" },
    { label: "qwen2.5-coder:7b", onSelect: noop },
    "divider",
    { label: "Refresh", onSelect: noop },
  ];
  const labels = (es: MenuEntry[]) => es.map((e) => (e === "divider" ? "—" : "heading" in e ? `# ${e.heading}` : e.label));

  it("keeps everything without a query", () => expect(filterMenu(items, " ")).toBe(items));
  it("keeps a heading over what matches, by label or detail, any case", () => {
    expect(labels(filterMenu(items, "FLASH"))).toEqual(["# Gemini", "gemini-3.8-flash"]);
    expect(labels(filterMenu(items, "fast"))).toEqual(["# Gemini", "gemini-3.8-flash"]);
  });
  it("drops headings with nothing under them, and dividers at the ends", () => {
    expect(labels(filterMenu(items, "qwen"))).toEqual(["# Ollama", "qwen2.5-coder:7b"]);
    expect(labels(filterMenu(items, "refresh"))).toEqual(["Refresh"]);
    expect(filterMenu(items, "nothing")).toEqual([]);
  });
});

describe("keyedMenuEntries", () => {
  it("produces unique stable keys for repeated labels, headings and dividers", () => {
    const noop = () => {};
    const entries: MenuEntry[] = [
      { heading: "Group" },
      { label: "Run", onSelect: noop },
      "divider",
      { heading: "Group" },
      { label: "Run", onSelect: noop },
      "divider",
    ];
    const keys = keyedMenuEntries(entries).map((k) => k.key);
    expect(new Set(keys).size).toBe(entries.length);
    expect(keys).toEqual(["heading:Group", "item:Run:", "divider", "heading:Group#1", "item:Run:#1", "divider#1"]);
  });
});
