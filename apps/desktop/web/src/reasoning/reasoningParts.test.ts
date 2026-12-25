/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { afterEach, describe, expect, it, vi } from "vitest";
import { fakeReasoning } from "../dev/fakeReasoning";
import { ReasoningNodeSchema } from "../gen/blitz/v1/session_pb";
import { UsageSchema } from "../gen/blitz/v1/turn_pb";
import { liveThought, showPrompt } from "./chatLink";
import {
  costOf,
  duration,
  isUnderutilizedSkill,
  preview,
  skillActionLabel,
  skillBodyText,
  skillTypeDescription,
  tierLabel,
  tokenLine,
} from "./ReasoningCards";
import { chatTargetTurn, facts, fullText, withoutHeading } from "./ReasoningDetail";
import {
  countActiveFilters,
  defaultStoredView,
  extractFacets,
  loadReasoningView,
  resetReasoningFilters,
  saveReasoningView,
  viewStorageKey,
} from "./reasoningView";

describe("the cards' numbers", () => {
  it.each([
    [0, ""],
    [820, "820 ms"],
    [4200, "4.2 s"],
    [42_000, "42 s"],
    [190_000, "3m 10s"],
  ])("duration(%s) is %s", (ms, want) => {
    expect(duration(BigInt(ms))).toBe(want);
  });
  it("tokenLine names reasoning tokens only when there are some", () => {
    expect(tokenLine(create(UsageSchema, { input: 9288n, output: 631n }))).not.toContain("reasoning");
    expect(tokenLine(create(UsageSchema, { input: 9288n, output: 631n, reasoning: 410n }))).toMatch(/410/);
    expect(tokenLine(undefined)).toBe("");
  });
  it("costOf is empty without a call", () => {
    expect(costOf(create(UsageSchema, {}))).toBe("");
    expect(costOf(create(UsageSchema, { calls: 1, costUsd: 0.0121, priced: true }))).toBe("$0.012");
  });
});

describe("skill badges and routing labels", () => {
  it.each([
    [1, false, "Type 1 — SKILL.md only"],
    [2, false, "Type 2 — Skill + References"],
    [3, false, "Type 3 — Skill + Scripts"],
    [3, true, "Type 3 — Skill + Scripts (meta skill)"],
  ])("skillTypeDescription(%s, %s)", (st, meta, want) => {
    expect(skillTypeDescription(st, meta)).toBe(want);
  });

  it.each([
    ["activate", "Activated"],
    ["mention", "Prompt mention"],
    ["command", "Slash command"],
    ["reference", "Read reference"],
    ["script", "Ran script"],
    ["unknown", "Activated"],
  ])("skillActionLabel(%s)", (action, want) => {
    expect(skillActionLabel(action)).toBe(want);
  });

  it.each([
    ["lightweight", "Lightweight"],
    ["mid", "Mid"],
    ["frontier", "Frontier"],
    ["escalated", "Escalated"],
    ["custom", "custom"],
  ])("tierLabel(%s)", (tier, want) => {
    expect(tierLabel(tier)).toBe(want);
  });

  it("detects under-utilized Type 2/3 skill activations", () => {
    const underused = create(ReasoningNodeSchema, { kind: "skill", skillAction: "activate", skillType: 3, skillAppliedType: 1 });
    const full = create(ReasoningNodeSchema, { kind: "skill", skillAction: "activate", skillType: 3, skillAppliedType: 3 });
    const type1 = create(ReasoningNodeSchema, { kind: "skill", skillAction: "activate", skillType: 1, skillAppliedType: 1 });
    const refRead = create(ReasoningNodeSchema, { kind: "skill", skillAction: "reference", skillType: 3, skillAppliedType: 2 });
    expect(isUnderutilizedSkill(underused)).toBe(true);
    expect(isUnderutilizedSkill(full)).toBe(false);
    expect(isUnderutilizedSkill(type1)).toBe(false);
    expect(isUnderutilizedSkill(refRead)).toBe(false);
  });

  it("formats skillBodyText for activations and artifact actions", () => {
    const act = create(ReasoningNodeSchema, {
      kind: "skill",
      skillAction: "activate",
      refsAvailable: 3,
      refsRead: 1,
      scriptsAvailable: 2,
      scriptsRun: 1,
    });
    expect(skillBodyText(act)).toBe("Activated · 1/3 refs · 1/2 scripts");

    const script = create(ReasoningNodeSchema, {
      kind: "skill",
      skillAction: "script",
      args: { script: "scripts/check.py" },
    });
    expect(skillBodyText(script)).toBe("Ran script · scripts/check.py");
  });
});

describe("text shown twice, shown once", () => {
  it("withoutHeading drops the heading the title shows", () => {
    expect(withoutHeading("**Plan**\nDo it.", "Plan")).toBe("Do it.");
    expect(withoutHeading("No heading here.", "Plan")).toBe("No heading here.");
  });
  it("preview is plain text going on from its title", () => {
    expect(preview("**Plan**\nUse `retry` here.", "Plan")).toBe("Use retry here.");
    expect(preview("About 8.6 s: the sum.", "About 8.6 s")).toBe("the sum.");
    expect(preview("Other text", "Plan")).toBe("Other text");
  });
});

describe("the detail panel", () => {
  const nodes = fakeReasoning(1, 0).nodes;
  it("lists a call's model, provider, routing tier/effort/escalation, tokens, cost and time", () => {
    const firstCall = nodes.find((n) => n.kind === "call")!;
    const rows = Object.fromEntries(facts(firstCall));
    expect(Object.values(rows)).toEqual(expect.arrayContaining(["gemini-3-pro", "google", "Mid", "medium", "$0.012", "3.1 s"]));

    const escalated = nodes.find((n) => n.kind === "call" && n.escalated)!;
    const escRows = Object.fromEntries(facts(escalated));
    expect(Object.values(escRows)).toEqual(expect.arrayContaining(["Frontier", "high", "escalated from mid after deterministic test failure"]));
  });

  it("lists a skill node's type, applied depth, trigger, refs/scripts, agent, turn and status", () => {
    const skill = create(ReasoningNodeSchema, {
      kind: "skill",
      title: "testing-tdd",
      skillName: "testing-tdd",
      skillType: 3,
      skillAppliedType: 2,
      skillAction: "activate",
      skillMeta: true,
      refsAvailable: 4,
      refsRead: 2,
      scriptsAvailable: 2,
      scriptsRun: 0,
      author: "architect",
      turnIndex: 1,
      status: "ok",
      durationMs: 18n,
    });
    const rows = Object.fromEntries(facts(skill));
    expect(Object.values(rows)).toEqual(
      expect.arrayContaining(["testing-tdd", "Type 3 — Skill + Scripts (meta skill)", "Type 2 of 3", "Activated", "Yes", "2 / 4", "0 / 2", "architect", "Turn 2", "Done", "18 ms"]),
    );
  });

  it("copies a tool's or skill's call and result, and a thought's text", () => {
    const tool = nodes.find((n) => n.kind === "tool" && n.status === "failed")!;
    expect(fullText(tool)).toContain('"command": "go test ./pkg/upload/..."');
    expect(fullText(tool)).toContain("exit status 1");
    const skill = nodes.find((n) => n.kind === "skill" && n.skillAction === "script")!;
    expect(fullText(skill)).toContain('"script": "scripts/check.py"');
    expect(fullText(create(ReasoningNodeSchema, { kind: "thought", title: "T", text: "body" }))).toBe("body");
  });

  it("chatTargetTurn uses node.turnIndex in global mode and falls back to shownTurn", () => {
    const turn2Node = create(ReasoningNodeSchema, { kind: "call", turnIndex: 1 });
    expect(chatTargetTurn(turn2Node, undefined)).toBe(1);
    expect(chatTargetTurn(turn2Node, 0)).toBe(1);
    expect(chatTargetTurn(undefined, 2)).toBe(2);
    expect(chatTargetTurn(undefined, undefined)).toBeUndefined();
  });
});

describe("view persistence and facet extraction", () => {
  it("persists schema-v2 view preferences and migrates legacy v1 cleanly", () => {
    const mem = new Map<string, string>();
    const storage = { getItem: (k: string) => mem.get(k) ?? null, setItem: (k: string, v: string) => void mem.set(k, v) };

    // Legacy v1 shape migrates thoughts/tools/words cleanly.
    mem.set(viewStorageKey, JSON.stringify({ thoughts: false, tools: true, words: false }));
    const migrated = loadReasoningView(storage);
    expect(migrated.scope).toBe("turn");
    expect(migrated.kinds).toEqual({ thoughts: false, skills: true, tools: true, agents: true, words: false });

    // Round-trip v2 shape.
    const next = { ...defaultStoredView(), scope: "global" as const, preset: "skills" as const, skillTypes: [2, 3] as (1 | 2 | 3)[], tier: "frontier", query: "go" };
    saveReasoningView(next, storage);
    expect(loadReasoningView(storage)).toEqual(next);

    // Corrupted JSON falls back safely.
    mem.set(viewStorageKey, "{broken");
    expect(loadReasoningView(storage)).toEqual(defaultStoredView());
  });

  it("counts active filters and resets while preserving scope", () => {
    const base = defaultStoredView();
    expect(countActiveFilters(base)).toBe(0);
    const filtered = { ...base, scope: "global" as const, preset: "failures" as const, onlyFailed: true, query: "err" };
    expect(countActiveFilters(filtered)).toBe(3);
    expect(resetReasoningFilters(filtered)).toEqual({ ...defaultStoredView(), scope: "global" });
  });

  it("extracts distinct skills, agents, tiers, and escalations from a global response", () => {
    const resp = fakeReasoning(1, undefined, true);
    expect(resp.global).toBe(true);
    expect(resp.turn).toBe(-1);
    const facets = extractFacets(resp);
    expect(facets.skills).toEqual(["code-review", "go", "testing-tdd"]);
    expect(facets.agents).toEqual(["conductor", "reviewer"]);
    expect(facets.tiers).toEqual(["lightweight", "mid", "frontier"]);
    expect(facets.hasEscalations).toBe(true);
  });
});

describe("the chat link", () => {
  afterEach(() => vi.useRealTimers());
  it("liveThought: the open thought while running, '' between, nothing idle", () => {
    expect(liveThought([{ kind: "thought", text: "hmm", open: true }], true)).toBe("hmm");
    expect(liveThought([{ kind: "thought", text: "hmm", open: false }], true)).toBe("");
    expect(liveThought([], true)).toBe("");
    expect(liveThought([{ kind: "thought", text: "hmm", open: true }], false)).toBeUndefined();
  });
  it("showPrompt scrolls to the turn's prompt and marks it a moment", () => {
    vi.useFakeTimers();
    const win = new Window();
    const scroller = win.document.createElement("div") as unknown as HTMLElement;
    scroller.innerHTML = '<div data-prompt></div><div class="steer"></div><div data-prompt id="second"></div>';
    const second = scroller.querySelector<HTMLElement>("#second")!;
    second.scrollIntoView = vi.fn();
    expect(showPrompt(scroller, 1)).toBe(true);
    expect(second.scrollIntoView).toHaveBeenCalled();
    expect(second.classList.contains("is-pointed")).toBe(true);
    vi.advanceTimersByTime(2000);
    expect(second.classList.contains("is-pointed")).toBe(false);
    expect(showPrompt(scroller, 5)).toBe(false);
    expect(showPrompt(null, 0)).toBe(false);
  });
});
