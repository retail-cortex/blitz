/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-14
import { describe, expect, it } from "vitest";
import {
  MAX_EDITOR_GROUPS,
  allGroups,
  allOpenPaths,
  clampSplitRatio,
  closeManyInGroup,
  closeTabInGroup,
  countGroups,
  createInitialLayout,
  findGroup,
  focusGroup,
  moveTabToGroup,
  openInGroup,
  removePathFromAllGroups,
  renamePathInAllGroups,
  setSplitRatio,
  splitGroup,
  topRightGroupId,
  type EditorSplitNode,
  type SplitDirection,
} from "./editorGroups";

describe("editorGroups pure split-tree reducers (DESK-14)", () => {
  it("creates an initial single-group layout with deduplicated tabs and valid active tab", () => {
    const empty = createInitialLayout();
    expect(empty).toEqual({
      root: { kind: "group", id: "g1", tabs: [], active: null },
      focusedGroupId: "g1",
    });
    expect(countGroups(empty.root)).toBe(1);
    expect([...allOpenPaths(empty.root)]).toEqual([]);

    const seeded = createInitialLayout(["a.ts", "b.ts", "a.ts"], "b.ts");
    expect(seeded.root).toEqual({ kind: "group", id: "g1", tabs: ["a.ts", "b.ts"], active: "b.ts" });

    const fallbackActive = createInitialLayout(["a.ts", "b.ts"], "missing.ts");
    expect(fallbackActive.root).toEqual({ kind: "group", id: "g1", tabs: ["a.ts", "b.ts"], active: "a.ts" });
  });

  it("opens and activates tabs in a target group without duplicating paths", () => {
    let layout = createInitialLayout();
    layout = openInGroup(layout, "g1", "a.ts");
    layout = openInGroup(layout, "g1", "b.ts");
    layout = openInGroup(layout, "g1", "a.ts");
    expect(layout.root).toEqual({ kind: "group", id: "g1", tabs: ["a.ts", "b.ts"], active: "a.ts" });
    expect(layout.focusedGroupId).toBe("g1");

    // Re-opening already-active tab in focused group is referentially a no-op.
    expect(openInGroup(layout, "g1", "a.ts")).toBe(layout);
  });

  it.each<{
    direction: SplitDirection;
    wantOrientation: "horizontal" | "vertical";
    wantFirst: string;
    wantSecond: string;
  }>([
    { direction: "right", wantOrientation: "horizontal", wantFirst: "a.ts", wantSecond: "b.ts" },
    { direction: "left", wantOrientation: "horizontal", wantFirst: "b.ts", wantSecond: "a.ts" },
    { direction: "bottom", wantOrientation: "vertical", wantFirst: "a.ts", wantSecond: "b.ts" },
    { direction: "top", wantOrientation: "vertical", wantFirst: "b.ts", wantSecond: "a.ts" },
  ])("splits $direction with $wantOrientation orientation and expected child order", ({ direction, wantOrientation, wantFirst, wantSecond }) => {
    const base = createInitialLayout(["a.ts"], "a.ts");
    const next = splitGroup(base, "g1", "b.ts", direction);
    expect(countGroups(next.root)).toBe(2);
    expect(next.focusedGroupId).toBe("g2");
    expect(next.root.kind).toBe("split");
    const split = next.root as EditorSplitNode;
    expect(split.orientation).toBe(wantOrientation);
    expect(split.ratio).toBe(0.5);
    expect(split.first).toMatchObject({ kind: "group", active: wantFirst });
    expect(split.second).toMatchObject({ kind: "group", active: wantSecond });
  });

  it("opens instead of creating an empty sibling when splitting an empty root group", () => {
    const empty = createInitialLayout();
    const next = splitGroup(empty, "g1", "a.ts", "right");
    expect(countGroups(next.root)).toBe(1);
    expect(next.root).toEqual({ kind: "group", id: "g1", tabs: ["a.ts"], active: "a.ts" });
  });

  it("moves instead of duplicating when opts.move is true (e.g. web: tabs)", () => {
    const base = createInitialLayout(["a.ts", "web:1"], "web:1");
    const split = splitGroup(base, "g1", "web:1", "right", { move: true });
    expect(countGroups(split.root)).toBe(2);
    expect(findGroup(split.root, "g1")).toEqual({ kind: "group", id: "g1", tabs: ["a.ts"], active: "a.ts" });
    expect(findGroup(split.root, "g2")).toEqual({ kind: "group", id: "g2", tabs: ["web:1"], active: "web:1" });
    expect(split.focusedGroupId).toBe("g2");

    // Moving the sole tab in a group is a no-op (never creates an empty sibling).
    const solo = createInitialLayout(["web:1"], "web:1");
    const stayed = splitGroup(solo, "g1", "web:1", "right", { move: true });
    expect(countGroups(stayed.root)).toBe(1);
    expect(stayed.root).toEqual({ kind: "group", id: "g1", tabs: ["web:1"], active: "web:1" });
  });

  it("caps total editor groups at MAX_EDITOR_GROUPS (8)", () => {
    let layout = createInitialLayout(["f0.ts"], "f0.ts");
    for (let i = 1; i <= MAX_EDITOR_GROUPS + 3; i++) {
      layout = splitGroup(layout, layout.focusedGroupId, `f${i}.ts`, i % 2 === 0 ? "bottom" : "right");
    }
    expect(countGroups(layout.root)).toBe(MAX_EDITOR_GROUPS);
    expect(allOpenPaths(layout.root).has(`f${MAX_EDITOR_GROUPS + 3}.ts`)).toBe(true);
  });

  it("closes tabs, reports stillOpenElsewhere accurately, and auto-collapses emptied groups", () => {
    let layout = createInitialLayout(["shared.ts", "only-left.ts"], "shared.ts");
    layout = splitGroup(layout, "g1", "shared.ts", "right");
    expect(countGroups(layout.root)).toBe(2);

    // Closing shared.ts in g2 collapses g2 into g1 while reporting shared.ts is still open elsewhere.
    const firstClose = closeTabInGroup(layout, "g2", "shared.ts");
    expect(firstClose.stillOpenElsewhere).toBe(true);
    expect(countGroups(firstClose.layout.root)).toBe(1);
    expect(firstClose.layout.focusedGroupId).toBe("g1");
    expect(findGroup(firstClose.layout.root, "g1")?.tabs).toEqual(["shared.ts", "only-left.ts"]);

    // Closing shared.ts in g1 now reports stillOpenElsewhere === false and activates neighbor.
    const secondClose = closeTabInGroup(firstClose.layout, "g1", "shared.ts");
    expect(secondClose.stillOpenElsewhere).toBe(false);
    expect(findGroup(secondClose.layout.root, "g1")).toEqual({
      kind: "group",
      id: "g1",
      tabs: ["only-left.ts"],
      active: "only-left.ts",
    });

    // Closing last tab in the root group leaves an empty root group.
    const emptyClose = closeTabInGroup(secondClose.layout, "g1", "only-left.ts");
    expect(emptyClose.stillOpenElsewhere).toBe(false);
    expect(emptyClose.layout.root).toEqual({ kind: "group", id: "g1", tabs: [], active: null });
  });

  it("closeManyInGroup reports only paths not open in any other group", () => {
    let layout = createInitialLayout(["a.ts", "b.ts", "c.ts"], "a.ts");
    layout = splitGroup(layout, "g1", "b.ts", "right");
    const res = closeManyInGroup(layout, "g1", ["a.ts", "b.ts", "c.ts"]);
    expect(res.removedPaths).toEqual(["a.ts", "c.ts"]);
    expect(countGroups(res.layout.root)).toBe(1);
    expect(res.layout.focusedGroupId).toBe("g2");
    expect(findGroup(res.layout.root, "g2")?.tabs).toEqual(["b.ts"]);
  });

  it("moves tabs within a group and across groups (auto-collapsing emptied source group)", () => {
    let layout = createInitialLayout(["a.ts", "b.ts", "c.ts"], "a.ts");
    layout = moveTabToGroup(layout, "g1", "c.ts", "g1", 0);
    expect(findGroup(layout.root, "g1")).toEqual({
      kind: "group",
      id: "g1",
      tabs: ["c.ts", "a.ts", "b.ts"],
      active: "c.ts",
    });

    layout = splitGroup(layout, "g1", "d.ts", "right");
    layout = moveTabToGroup(layout, "g2", "d.ts", "g1", 1);
    expect(countGroups(layout.root)).toBe(1);
    expect(layout.focusedGroupId).toBe("g1");
    expect(findGroup(layout.root, "g1")).toEqual({
      kind: "group",
      id: "g1",
      tabs: ["c.ts", "d.ts", "a.ts", "b.ts"],
      active: "d.ts",
    });
  });

  it("switches focus only to existing groups", () => {
    const split = splitGroup(createInitialLayout(["a.ts"], "a.ts"), "g1", "b.ts", "bottom");
    expect(split.focusedGroupId).toBe("g2");
    const focused = focusGroup(split, "g1");
    expect(focused.focusedGroupId).toBe("g1");
    expect(focusGroup(focused, "g1")).toBe(focused);
    expect(focusGroup(focused, "nonexistent")).toBe(focused);
  });

  it.each([
    { input: 0.01, want: 0.15 },
    { input: 0.15, want: 0.15 },
    { input: 0.62, want: 0.62 },
    { input: 0.85, want: 0.85 },
    { input: 0.99, want: 0.85 },
    { input: Number.NaN, want: 0.5 },
    { input: Number.POSITIVE_INFINITY, want: 0.5 },
  ])("clamps split ratio $input -> $want", ({ input, want }) => {
    expect(clampSplitRatio(input)).toBe(want);
    const split = splitGroup(createInitialLayout(["a.ts"], "a.ts"), "g1", "b.ts", "right");
    const splitId = (split.root as EditorSplitNode).id;
    const resized = setSplitRatio(split, splitId, input);
    expect((resized.root as EditorSplitNode).ratio).toBe(want);
  });

  it("renames and removes paths across all split groups cleanly", () => {
    let layout = createInitialLayout(["old.ts", "other.ts"], "old.ts");
    layout = splitGroup(layout, "g1", "old.ts", "right");
    layout = renamePathInAllGroups(layout, "old.ts", "new.ts");
    expect(allGroups(layout.root)).toEqual([
      { kind: "group", id: "g1", tabs: ["new.ts", "other.ts"], active: "new.ts" },
      { kind: "group", id: "g2", tabs: ["new.ts"], active: "new.ts" },
    ]);

    const afterRemove = removePathFromAllGroups(layout, "new.ts");
    expect(countGroups(afterRemove.root)).toBe(1);
    expect(afterRemove.focusedGroupId).toBe("g1");
    expect(findGroup(afterRemove.root, "g1")).toEqual({
      kind: "group",
      id: "g1",
      tabs: ["other.ts"],
      active: "other.ts",
    });
  });

  it("identifies the top-rightmost group across nested horizontal and vertical splits", () => {
    // Layout: left g1 | right (top g2 / bottom g3) -> top-rightmost is g2.
    let layout = createInitialLayout(["a.ts"], "a.ts");
    layout = splitGroup(layout, "g1", "b.ts", "right");
    layout = splitGroup(layout, "g2", "c.ts", "bottom");
    expect(topRightGroupId(layout.root)).toBe("g2");

    // Splitting g2 top creates g4 above g2 on the right -> top-rightmost becomes g4.
    layout = splitGroup(layout, "g2", "d.ts", "top");
    expect(topRightGroupId(layout.root)).toBe("g4");
  });
});
