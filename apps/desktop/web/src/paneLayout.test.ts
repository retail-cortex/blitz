/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-14
import { describe, expect, it } from "vitest";
import {
  DEFAULT_PANE_ORDER,
  filesLeading,
  isDefaultPaneOrder,
  movePane,
  normalizePaneOrder,
  resizeEdgeFor,
  type PaneOrder,
} from "./paneLayout";

const ALL_PERMUTATIONS: readonly PaneOrder[] = [
  ["files", "content", "chat"],
  ["files", "chat", "content"],
  ["content", "files", "chat"],
  ["content", "chat", "files"],
  ["chat", "files", "content"],
  ["chat", "content", "files"],
];

describe("normalizePaneOrder (DESK-14)", () => {
  it.each(ALL_PERMUTATIONS.map((order) => ({ name: order.join(" → "), order })))("preserves valid permutation $name", ({ order }) => {
    const got = normalizePaneOrder([...order]);
    expect(got).toEqual(order);
  });

  it.each<{ name: string; input: unknown }>([
    { name: "undefined", input: undefined },
    { name: "null", input: null },
    { name: "non-array string", input: "files,content,chat" },
    { name: "empty array", input: [] },
    { name: "too short", input: ["files", "content"] },
    { name: "too long", input: ["files", "content", "chat", "extra"] },
    { name: "duplicates", input: ["files", "files", "chat"] },
    { name: "unknown id", input: ["files", "editor", "chat"] },
    { name: "non-string element", input: ["files", 123, "chat"] },
  ])("falls back to default for invalid input: $name", ({ input }) => {
    const got = normalizePaneOrder(input);
    expect(got).toEqual(DEFAULT_PANE_ORDER);
    expect(got).not.toBe(DEFAULT_PANE_ORDER);
  });
});

describe("movePane (DESK-14)", () => {
  it.each<{ name: string; order: PaneOrder; from: number; to: number; want: PaneOrder }>([
    { name: "files right to middle", order: ["files", "content", "chat"], from: 0, to: 1, want: ["content", "files", "chat"] },
    { name: "files across to right", order: ["files", "content", "chat"], from: 0, to: 2, want: ["content", "chat", "files"] },
    { name: "chat across to left", order: ["files", "content", "chat"], from: 2, to: 0, want: ["chat", "files", "content"] },
    { name: "chat left to middle", order: ["files", "content", "chat"], from: 2, to: 1, want: ["files", "chat", "content"] },
    { name: "content left to start", order: ["files", "content", "chat"], from: 1, to: 0, want: ["content", "files", "chat"] },
    { name: "same index is no-op", order: ["files", "content", "chat"], from: 1, to: 1, want: ["files", "content", "chat"] },
    { name: "negative from is no-op", order: ["files", "content", "chat"], from: -1, to: 1, want: ["files", "content", "chat"] },
    { name: "out-of-range to is no-op", order: ["files", "content", "chat"], from: 0, to: 3, want: ["files", "content", "chat"] },
    { name: "non-integer index is no-op", order: ["files", "content", "chat"], from: 0.5, to: 1, want: ["files", "content", "chat"] },
  ])("$name", ({ order, from, to, want }) => {
    const snapshot = [...order];
    expect(movePane(order, from, to)).toEqual(want);
    expect(order).toEqual(snapshot);
  });
});

describe("isDefaultPaneOrder and filesLeading (DESK-14)", () => {
  it.each<{ order: PaneOrder; wantDefault: boolean; wantLeading: boolean }>([
    { order: ["files", "content", "chat"], wantDefault: true, wantLeading: true },
    { order: ["files", "chat", "content"], wantDefault: false, wantLeading: true },
    { order: ["content", "files", "chat"], wantDefault: false, wantLeading: false },
    { order: ["content", "chat", "files"], wantDefault: false, wantLeading: false },
    { order: ["chat", "files", "content"], wantDefault: false, wantLeading: false },
    { order: ["chat", "content", "files"], wantDefault: false, wantLeading: false },
  ])("for $order", ({ order, wantDefault, wantLeading }) => {
    expect(isDefaultPaneOrder(order)).toBe(wantDefault);
    expect(filesLeading(order)).toBe(wantLeading);
  });
});

describe("resizeEdgeFor across all 6 permutations × tabs open/empty (DESK-14)", () => {
  it.each<{ order: PaneOrder; tabsOpen: boolean; wantFilesEdge: "left" | "right"; wantChatEdge: "left" | "right" }>([
    // Tabs open => flexPane = "content"
    { order: ["files", "content", "chat"], tabsOpen: true, wantFilesEdge: "right", wantChatEdge: "left" },
    { order: ["files", "chat", "content"], tabsOpen: true, wantFilesEdge: "right", wantChatEdge: "right" },
    { order: ["content", "files", "chat"], tabsOpen: true, wantFilesEdge: "left", wantChatEdge: "left" },
    { order: ["content", "chat", "files"], tabsOpen: true, wantFilesEdge: "left", wantChatEdge: "left" },
    { order: ["chat", "files", "content"], tabsOpen: true, wantFilesEdge: "right", wantChatEdge: "right" },
    { order: ["chat", "content", "files"], tabsOpen: true, wantFilesEdge: "left", wantChatEdge: "right" },
    // Tabs empty => flexPane = "chat"
    { order: ["files", "content", "chat"], tabsOpen: false, wantFilesEdge: "right", wantChatEdge: "left" },
    { order: ["files", "chat", "content"], tabsOpen: false, wantFilesEdge: "right", wantChatEdge: "left" },
    { order: ["content", "files", "chat"], tabsOpen: false, wantFilesEdge: "right", wantChatEdge: "left" },
    { order: ["content", "chat", "files"], tabsOpen: false, wantFilesEdge: "left", wantChatEdge: "left" },
    { order: ["chat", "files", "content"], tabsOpen: false, wantFilesEdge: "left", wantChatEdge: "left" },
    { order: ["chat", "content", "files"], tabsOpen: false, wantFilesEdge: "left", wantChatEdge: "left" },
  ])("$order (tabsOpen=$tabsOpen)", ({ order, tabsOpen, wantFilesEdge, wantChatEdge }) => {
    const flexPane = tabsOpen ? "content" : "chat";
    expect(resizeEdgeFor(order, "files", flexPane)).toBe(wantFilesEdge);
    expect(resizeEdgeFor(order, "chat", flexPane)).toBe(wantChatEdge);
  });
});
