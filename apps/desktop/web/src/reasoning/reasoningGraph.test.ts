/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { fakeReasoning } from "../dev/fakeReasoning";
import { ReasoningNodeSchema, type ReasoningNode } from "../gen/blitz/v1/session_pb";
import {
  argSummary,
  defaultGraphKinds,
  defaultGraphView,
  filterReasoningNodes,
  hasActiveFilters,
  isOpen,
  layoutReasoning,
  liveId,
  liveTail,
  readingOrder,
  type GraphPreset,
  type GraphView,
  type Laid,
  type SkillTypeNum,
} from "./reasoningGraph";

const graph = fakeReasoning(1, 0).nodes;
const globalGraph = fakeReasoning(1, undefined, true).nodes;
const view = (v: Partial<GraphView> = {}): GraphView => defaultGraphView(v);
const node = (n: MessageInitShape<typeof ReasoningNodeSchema>) => create(ReasoningNodeSchema, n);

function overlaps(laid: Laid): string[] {
  const out: string[] = [];
  laid.nodes.forEach((a, i) =>
    laid.nodes.slice(i + 1).forEach((b) => {
      const apart =
        a.position.x + a.width! <= b.position.x ||
        b.position.x + b.width! <= a.position.x ||
        a.position.y + a.height! <= b.position.y ||
        b.position.y + b.height! <= a.position.y;
      if (!apart) out.push(`${a.id}×${b.id}`);
    }),
  );
  return out;
}

function orphans(list: ReasoningNode[], visibleIds: ReadonlySet<string>): string[] {
  return list.filter((n) => visibleIds.has(n.id) && n.kind !== "turn" && n.parent && !visibleIds.has(n.parent)).map((n) => n.id);
}

describe("layoutReasoning", () => {
  const agent = graph.find((n) => n.kind === "agent")!;
  const firstCall = graph.find((n) => n.kind === "call")!;
  const subCall = graph.find((n) => n.parent === agent.id && n.kind === "call")!;
  const firstThought = graph.find((n) => n.parent === firstCall.id && n.kind === "thought")!;
  const firstTool = graph.find((n) => n.parent === firstCall.id && n.kind === "tool")!;
  const firstSkill = graph.find((n) => n.parent === firstCall.id && n.kind === "skill")!;
  const failedTool = graph.find((n) => n.kind === "tool" && n.status === "failed")!;
  const failedSkill = graph.find((n) => n.kind === "skill" && n.status === "failed")!;

  // Every combination of kinds, folds and live card draws without overlaps in Turn mode.
  const turnCombos: [string, GraphView][] = [];
  for (const thoughts of [true, false])
    for (const skills of [true, false])
      for (const tools of [true, false])
        for (const words of [true, false])
          for (const open of [[], [agent.id], [firstCall.id], [agent.id, firstCall.id]])
            for (const live of [undefined, "", "Looking at the tests"])
              turnCombos.push([
                `t${+thoughts} s${+skills} k${+tools} w${+words} open=${open.join("+") || "-"} live=${live ?? "-"}`,
                view({ kinds: { ...defaultGraphKinds(), thoughts, skills, tools, words }, toggled: new Set(open), live }),
              ]);
  it.each(turnCombos)("turn mode no cards overlap: %s", (_, v) => {
    expect(overlaps(layoutReasoning(graph, v, 1))).toEqual([]);
  });

  // Global mode combinations across presets, facets, turn/sub-agent folds and live card.
  const globalTurns = globalGraph.filter((n) => n.kind === "turn");
  const globalAgent = globalGraph.find((n) => n.kind === "agent")!;
  const globalCombos: [string, GraphView][] = [
    ["all open", view({ scope: "global" })],
    ["all + agent open", view({ scope: "global", toggled: new Set([globalAgent.id]) })],
    ["turn 0 folded", view({ scope: "global", toggled: new Set([globalTurns[0].id]) })],
    ["all turns folded", view({ scope: "global", toggled: new Set(globalTurns.map((t) => t.id)) })],
    ["all + live", view({ scope: "global", live: "Checking results" })],
    ["preset routing", view({ scope: "global", preset: "routing" })],
    ["preset skills", view({ scope: "global", preset: "skills" })],
    ["preset failures", view({ scope: "global", preset: "failures" })],
    ["facet skillType 3", view({ scope: "global", skillTypes: new Set<SkillTypeNum>([3]) })],
    ["facet skillName go", view({ scope: "global", skillName: "go" })],
    ["facet agent reviewer", view({ scope: "global", agent: "reviewer" })],
    ["facet tier frontier", view({ scope: "global", tier: "frontier" })],
    ["facet tier escalated", view({ scope: "global", tier: "escalated" })],
    ["facet onlyFailed", view({ scope: "global", onlyFailed: true })],
    ["facet query backoff", view({ scope: "global", query: "backoff" })],
    ["agents hidden", view({ scope: "global", kinds: { ...defaultGraphKinds(), agents: false } })],
  ];
  it.each(globalCombos)("global mode no cards overlap and no orphans: %s", (_, v) => {
    const res = filterReasoningNodes(globalGraph, v);
    expect(orphans(globalGraph, res.visibleIds)).toEqual([]);
    expect(overlaps(layoutReasoning(globalGraph, v, 1))).toEqual([]);
  });

  it("reads top to bottom: the turn, then its calls in order on one spine", () => {
    const laid = layoutReasoning(graph, view(), 1);
    const calls = laid.nodes.filter((n) => n.data.kind === "call" && !graph.find((g) => g.id === n.id)!.author.startsWith("reviewer"));
    const turn = laid.nodes.find((n) => n.data.kind === "turn")!;
    expect(turn.position.y).toBe(0);
    expect(new Set(calls.map((c) => c.position.x)).size).toBe(1);
    expect(calls.map((c) => c.position.y)).toEqual([...calls.map((c) => c.position.y)].sort((a, b) => a - b));
    expect(laid.edges.filter((e) => e.className?.includes("is-next"))).toHaveLength(calls.length);
  });

  it("puts reasoning left of its call and skills/tools right with proper edge styles", () => {
    const laid = layoutReasoning(graph, view(), 1);
    const at = (id: string) => laid.nodes.find((n) => n.id === id)!.position;
    expect(at(firstThought.id).x).toBeLessThan(at(firstCall.id).x);
    expect(at(firstSkill.id).x).toBeGreaterThan(at(firstCall.id).x);
    expect(at(firstTool.id).x).toBeGreaterThan(at(firstCall.id).x);
    expect(laid.edges.find((e) => e.target === firstSkill.id)?.className).toContain("is-skill");
    expect(laid.edges.find((e) => e.target === failedTool.id)?.className).toContain("is-failed");
    expect(laid.edges.find((e) => e.target === failedSkill.id)?.className).toContain("is-failed");
  });

  it("places turn-attached skill nodes to the right of the turn card before Call 1 without overlap", () => {
    const turnWithSkills: ReasoningNode[] = [
      node({ id: "t0", kind: "turn", turnIndex: 0, title: "Prompt" }),
      node({ id: "s0", parent: "t0", kind: "skill", turnIndex: 0, skillName: "go", skillType: 2, skillAction: "mention" }),
      node({ id: "s1", parent: "t0", kind: "skill", turnIndex: 0, skillName: "testing-tdd", skillType: 3, skillAction: "command" }),
      node({ id: "c0", parent: "t0", kind: "call", turnIndex: 0, model: "gemini-3-pro" }),
    ];
    const laid = layoutReasoning(turnWithSkills, view(), 1);
    expect(overlaps(laid)).toEqual([]);
    const t0 = laid.nodes.find((n) => n.id === "t0")!;
    const s0 = laid.nodes.find((n) => n.id === "s0")!;
    const s1 = laid.nodes.find((n) => n.id === "s1")!;
    const c0 = laid.nodes.find((n) => n.id === "c0")!;
    expect(s0.position.x).toBeGreaterThan(t0.position.x + t0.width!);
    expect(s1.position.y).toBeGreaterThan(s0.position.y + s0.height!);
    expect(c0.position.y).toBeGreaterThan(s1.position.y + s1.height!);
    expect(laid.edges.find((e) => e.target === "s0")?.className).toContain("is-skill");
  });

  it("folds a sub-agent's calls until opened, then nests them", () => {
    const shut = layoutReasoning(graph, view(), 1);
    expect(shut.nodes.find((n) => n.id === agent.id)?.data).toMatchObject({ open: false, inside: 2 });
    expect(shut.nodes.some((n) => n.id === subCall.id)).toBe(false);
    const open = layoutReasoning(graph, view({ toggled: new Set([agent.id]) }), 1);
    expect(open.nodes.find((n) => n.id === subCall.id)!.position.x).toBeGreaterThan(open.nodes.find((n) => n.id === agent.id)!.position.x);
  });

  it("folds a call's reasoning, and hides kinds the view leaves out", () => {
    expect(layoutReasoning(graph, view({ toggled: new Set([firstCall.id]) }), 1).nodes.some((n) => n.id === firstThought.id)).toBe(false);
    const bare = layoutReasoning(graph, view({ kinds: { thoughts: false, skills: false, tools: false, agents: false, words: false } }), 1);
    expect(new Set(bare.nodes.map((n) => n.data.kind))).toEqual(new Set(["turn", "call"]));
  });

  it("lays out multiple turns in Global mode with is-turn-next connectors and per-turn collapse", () => {
    const laid = layoutReasoning(globalGraph, view({ scope: "global" }), 1);
    const turnCards = laid.nodes.filter((n) => n.data.kind === "turn");
    expect(turnCards).toHaveLength(2);
    expect(turnCards[0].data.turn).toBe(1);
    expect(turnCards[1].data.turn).toBe(2);
    expect(turnCards[1].position.y).toBeGreaterThan(turnCards[0].position.y);
    expect(laid.edges.filter((e) => e.className?.includes("is-turn-next"))).toHaveLength(1);

    // Collapsing turn 0 hides turn 0's calls while keeping turn 1 expanded.
    const collapsed = layoutReasoning(globalGraph, view({ scope: "global", toggled: new Set([turnCards[0].id]) }), 1);
    expect(overlaps(collapsed)).toEqual([]);
    expect(collapsed.nodes.find((n) => n.id === turnCards[0].id)?.data.open).toBe(false);
    expect(collapsed.nodes.some((n) => n.data.node?.parent === turnCards[0].id)).toBe(false);
    expect(collapsed.nodes.some((n) => n.data.node?.parent === turnCards[1].id)).toBe(true);
  });

  it("auto-folds earlier turns when a Global graph has more than 5 turns", () => {
    const manyTurns: ReasoningNode[] = [];
    for (let i = 0; i < 6; i++) {
      manyTurns.push(node({ id: `t${i}`, kind: "turn", turnIndex: i, title: `Turn ${i + 1}` }));
      manyTurns.push(node({ id: `c${i}`, parent: `t${i}`, kind: "call", turnIndex: i, model: "gemini-3-pro" }));
    }
    const laid = layoutReasoning(manyTurns, view({ scope: "global" }), 1);
    expect(overlaps(laid)).toEqual([]);
    expect(laid.nodes.find((n) => n.id === "t0")?.data.open).toBe(false);
    expect(laid.nodes.find((n) => n.id === "t5")?.data.open).toBe(true);
    expect(laid.nodes.some((n) => n.id === "c0")).toBe(false);
    expect(laid.nodes.some((n) => n.id === "c5")).toBe(true);
  });

  it("adds the live card after the last call while one thinks", () => {
    const laid = layoutReasoning(graph, view({ live: "Reading the diff" }), 1);
    const live = laid.nodes.find((n) => n.id === liveId)!;
    expect(live.data.live).toBe("Reading the diff");
    expect(live.position.y).toBe(Math.max(...laid.nodes.map((n) => n.position.y)));
    expect(laid.edges.find((e) => e.target === liveId)?.animated).toBe(true);
    const onlyTurn = layoutReasoning([node({ id: "n0", kind: "turn" })], view({ live: "" }), 1);
    expect(onlyTurn.edges[0]).toMatchObject({ source: "n0", target: liveId });
  });

  it("draws nothing without a turn", () => {
    expect(layoutReasoning([], view(), 1)).toEqual({ nodes: [], edges: [] });
  });

  it("orders cards for the keyboard as they read", () => {
    const order = readingOrder(layoutReasoning(graph, view(), 1));
    expect(order[0]).toBe("n0");
    expect(order.indexOf(firstThought.id)).toBeLessThan(order.indexOf(graph.find((n) => n.kind === "call" && n.id !== firstCall.id)!.id));
  });
});

describe("filterReasoningNodes", () => {
  it.each<[GraphPreset, string[]]>([
    ["skills", ["go", "testing-tdd", "code-review"]],
    ["failures", ["run_shell", "testing-tdd · scripts/check.py"]],
  ])("preset %s retains ancestor spine and matches target nodes", (preset, expectedTitles) => {
    const res = filterReasoningNodes(globalGraph, view({ scope: "global", preset }));
    expect(orphans(globalGraph, res.visibleIds)).toEqual([]);
    const matchedTitles = globalGraph.filter((n) => res.matchedIds.has(n.id)).map((n) => n.title);
    expect(matchedTitles).toEqual(expect.arrayContaining(expectedTitles));
  });

  it("auto-opens a folded sub-agent when a skill filter matches inside it", () => {
    const agent = graph.find((n) => n.kind === "agent")!;
    const subSkill = graph.find((n) => n.kind === "skill" && n.author === "reviewer")!;
    const res = filterReasoningNodes(graph, view({ skillName: "code-review" }));
    expect(res.matchedIds.has(subSkill.id)).toBe(true);
    expect(res.autoOpenIds.has(agent.id)).toBe(true);
    const laid = layoutReasoning(graph, view({ skillName: "code-review" }), 1);
    expect(overlaps(laid)).toEqual([]);
    expect(laid.nodes.some((n) => n.id === subSkill.id)).toBe(true);
    expect(laid.nodes.find((n) => n.id === subSkill.id)?.data.matched).toBe(true);
  });

  it("returns empty when search query matches nothing", () => {
    const res = filterReasoningNodes(globalGraph, view({ scope: "global", query: "no-such-xyz-token" }));
    expect(res.visibleIds.size).toBe(0);
    expect(layoutReasoning(globalGraph, view({ scope: "global", query: "no-such-xyz-token" }), 1)).toEqual({ nodes: [], edges: [] });
  });

  it("composes tier and skillType facets without breaking the call stack", () => {
    const v = view({ scope: "global", tier: "frontier", skillTypes: new Set<SkillTypeNum>([3]) });
    const res = filterReasoningNodes(globalGraph, v);
    expect(orphans(globalGraph, res.visibleIds)).toEqual([]);
    const matched = globalGraph.filter((n) => res.matchedIds.has(n.id));
    expect(matched.length).toBeGreaterThan(0);
    expect(matched.every((n) => n.kind === "skill" && n.skillType === 3)).toBe(true);
  });
});

describe("helpers", () => {
  it.each([
    ["a path first", { path: "a.go", content: "x" }, "a.go"],
    ["a command", { command: "go   test\n./..." }, "go test ./..."],
    ["skill_name key", { skill_name: "go" }, "go"],
    ["skill and script keys", { skill: "testing-tdd", script: "scripts/check.py" }, "testing-tdd"],
    ["script key alone", { script: "scripts/check.py" }, "scripts/check.py"],
    ["the first text otherwise", { n: 3, other: "hello" }, "hello"],
    ["nothing", undefined, ""],
    ["long text cut", { query: "x".repeat(80) }, `${"x".repeat(59)}…`],
  ])("argSummary: %s", (_, args, want) => {
    expect(argSummary(args as never)).toBe(want);
  });

  it("liveTail keeps the end", () => {
    expect(liveTail("a ".repeat(200), 10)).toHaveLength(10);
    expect(liveTail("short")).toBe("short");
  });

  it("isOpen: calls open, sub-agents folded, turns fold past 5 except last, toggled flips them", () => {
    expect(isOpen(node({ id: "a", kind: "call" }), new Set())).toBe(true);
    expect(isOpen(node({ id: "a", kind: "agent" }), new Set())).toBe(false);
    expect(isOpen(node({ id: "a", kind: "agent" }), new Set(["a"]))).toBe(true);
    expect(isOpen(node({ id: "t0", kind: "turn" }), new Set(), 6, false)).toBe(false);
    expect(isOpen(node({ id: "t5", kind: "turn" }), new Set(), 6, true)).toBe(true);
    expect(isOpen(node({ id: "t0", kind: "turn" }), new Set(["t0"]), 6, false)).toBe(true);
  });

  it("hasActiveFilters detects preset and facet filters", () => {
    expect(hasActiveFilters(view())).toBe(false);
    expect(hasActiveFilters(view({ preset: "skills" }))).toBe(true);
    expect(hasActiveFilters(view({ query: "test" }))).toBe(true);
    expect(hasActiveFilters(view({ onlyFailed: true }))).toBe(true);
  });
});
