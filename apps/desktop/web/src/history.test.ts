/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import {
  deletable,
  filterHistory,
  groupHistory,
  historyCounts,
  isSnoozeActive,
  isWorkerRun,
  normalizeSkillType,
  partitionSessionSkills,
  sessionGroup,
  snoozeTarget,
  toggleAll,
} from "./history";

const s = (
  id: string,
  title: string,
  origin = "",
  agent = "blitz",
  snapshot = "",
  skills: { name: string }[] = [],
) => ({ id, title, origin, agent, snapshot, skills });
const list = [
  s("1", "Fix the cart total", "", "blitz", "", [{ name: "go" }, { name: "testing-tdd" }]),
  s("2", "⏰ deps 2026-10-04 09:00", "worker", "blitz", "", [{ name: "code-review" }]),
  s("3", "Cart tests", "background", "tester", "", [{ name: "playwright" }]),
  s("4", "", "", "blitz", "before-refactor"),
];
const ids = (l: { id: string }[]) => l.map((x) => x.id);

describe("the chat history", () => {
  it.each([
    ["everything", "all", "", ["1", "2", "3", "4"]],
    ["chats, detached runs among them", "chats", "", ["1", "3", "4"]],
    ["workers' runs", "workers", "", ["2"]],
    ["a word in any case", "all", "CART", ["1", "3"]],
    ["every word, in any order", "all", "total fix", ["1"]],
    ["the agent", "all", "tester", ["3"]],
    ["a snapshot's name", "all", "refactor", ["4"]],
    ["an applied skill name", "all", "testing-tdd", ["1"]],
    ["an applied skill name in any case", "all", "PLAYWRIGHT", ["3"]],
    ["skill name combined with title word", "all", "cart go", ["1"]],
    ["skill name scoped by filter", "workers", "code-review", ["2"]],
    ["a search within a filter", "workers", "cart", []],
    ["spaces alone match everything", "chats", "  ", ["1", "3", "4"]],
  ])("shows %s", (_, filter, query, want) => {
    expect(ids(filterHistory(list, filter as "all" | "chats" | "workers", query))).toEqual(want);
  });

  it.each([
    [0, 1],
    [1, 1],
    [2, 2],
    [3, 3],
    [99, 1],
  ])("normalizes skill type %i to %i", (input, want) => {
    expect(normalizeSkillType(input)).toBe(want);
  });

  it.each([
    ["undefined", undefined, 3, [], 0],
    ["empty", [], 3, [], 0],
    ["within limit", ["a", "b"], 3, ["a", "b"], 0],
    ["at limit", ["a", "b", "c"], 3, ["a", "b", "c"], 0],
    ["overflow", ["a", "b", "c", "d", "e"], 3, ["a", "b", "c"], 2],
  ])("partitions session skills (%s)", (_, items, max, visible, overflow) => {
    expect(partitionSessionSkills(items, max)).toEqual({ visible, overflow });
  });

  it("counts each filter's sessions", () => {
    expect(historyCounts(list)).toEqual({ all: 4, chats: 3, workers: 1 });
    expect(isWorkerRun({ origin: "background" })).toBe(false);
  });

  it("deletes the ticked sessions still listed, never the chat in view", () => {
    expect(ids(deletable(list, new Set(["1", "2", "9"]), "1"))).toEqual(["2"]);
    expect(deletable(list, new Set(), "1")).toEqual([]);
  });

  it("ticks every shown session but the current one, then none", () => {
    const shown = list.slice(0, 3);
    const all = toggleAll(shown, new Set(["4"]), "1");
    expect([...all].sort()).toEqual(["2", "3", "4"]);
    expect([...toggleAll(shown, all, "1")]).toEqual(["4"]);
    expect([...toggleAll([s("1", "x")], new Set(), "1")]).toEqual([]);
  });
});

// Implements: DESK-10, SES-62, SES-63, DSK-124
describe("sidebar thread lifecycle grouping", () => {
  const now = new Date("2026-12-11T15:00:00Z");
  const future = timestampFromDate(new Date("2026-12-11T17:00:00Z"));
  const past = timestampFromDate(new Date("2026-12-11T14:00:00Z"));

  const mk = (
    id: string,
    overrides: Partial<{ pinned: boolean; lifecycle: string; snoozeUntil: ReturnType<typeof timestampFromDate>; watchPr: boolean }> = {},
  ) => ({
    id,
    pinned: false,
    lifecycle: "",
    snoozeUntil: undefined,
    watchPr: false,
    ...overrides,
  });

  it.each([
    ["active", mk("a"), false],
    ["settled", mk("b", { lifecycle: "settled" }), false],
    ["snoozed without timer", mk("c", { lifecycle: "snoozed" }), true],
    ["snoozed with future wake time", mk("d", { lifecycle: "snoozed", snoozeUntil: future }), true],
    ["snoozed with expired wake time", mk("e", { lifecycle: "snoozed", snoozeUntil: past }), false],
  ])("isSnoozeActive for %s", (_, sess, want) => {
    expect(isSnoozeActive(sess, now)).toBe(want);
  });

  it.each([
    ["pinned takes priority over active/working", mk("p", { pinned: true, watchPr: true }), {}, "pinned"],
    ["running turn is working", mk("r"), { runningSessions: new Set(["r"]) }, "working"],
    ["waiting approval/question wakes snoozed into working", mk("w", { lifecycle: "snoozed", snoozeUntil: future }), { waitingSessions: new Set(["w"]) }, "working"],
    ["background run is working", mk("bg"), { backgroundSessions: new Set(["bg"]) }, "working"],
    ["watched PR is working", mk("pr", { watchPr: true }), {}, "working"],
    ["settled session", mk("st", { lifecycle: "settled" }), {}, "settled"],
    ["snoozed session before wake time", mk("sn", { lifecycle: "snoozed", snoozeUntil: future }), {}, "snoozed"],
    ["expired snooze falls back to active", mk("ex", { lifecycle: "snoozed", snoozeUntil: past }), {}, "active"],
    ["plain active session", mk("ac"), {}, "active"],
  ] as const)("classifies %s as %s", (_, sess, ctx, want) => {
    expect(sessionGroup(sess, { ...ctx, now })).toBe(want);
  });

  it("groups sessions into canonical order and omits empty sections", () => {
    const items = [
      mk("settled-1", { lifecycle: "settled" }),
      mk("active-1"),
      mk("snoozed-1", { lifecycle: "snoozed", snoozeUntil: future }),
      mk("working-pr", { watchPr: true }),
      mk("pinned-1", { pinned: true }),
      mk("active-2"),
      mk("working-bg"),
    ];
    const groups = groupHistory(items, { backgroundSessions: new Set(["working-bg"]), now });
    expect(groups.map((g) => [g.kind, g.items.map((x) => x.id)])).toEqual([
      ["pinned", ["pinned-1"]],
      ["working", ["working-pr", "working-bg"]],
      ["active", ["active-1", "active-2"]],
      ["snoozed", ["snoozed-1"]],
      ["settled", ["settled-1"]],
    ]);
  });

  it("computes snooze targets for 1h, tomorrow, and clear presets", () => {
    expect(snoozeTarget("clear", now)).toBeUndefined();
    expect(snoozeTarget("1h", now)?.getTime()).toBe(now.getTime() + 3600_000);
    const tomorrow = snoozeTarget("tomorrow", now)!;
    expect(tomorrow.getTime()).toBeGreaterThan(now.getTime());
    expect(tomorrow.getHours()).toBe(9);
    expect(tomorrow.getMinutes()).toBe(0);
  });
});
