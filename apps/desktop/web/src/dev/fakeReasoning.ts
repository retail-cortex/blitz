/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create, type JsonObject, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import {
  GetReasoningResponseSchema,
  ReasoningNodeSchema,
  ReasoningRoutingSummarySchema,
  ReasoningSkillSummarySchema,
  ReasoningTurnSchema,
  TierUsageSchema,
  type GetReasoningResponse,
  type ReasoningNode,
} from "../gen/blitz/v1/session_pb";
import { UsageSchema } from "../gen/blitz/v1/turn_pb";

/** A model call's usage: tokens in, out and reasoning, priced. */
const usage = (input: number, output: number, reasoning = 0, costUsd = 0) =>
  create(UsageSchema, { calls: 1, input: BigInt(input), output: BigInt(output), reasoning: BigInt(reasoning), costUsd, priced: true });

/** The fake's two turns: one that reasons, applies Type 1/2/3 skills, escalates tier and asks a sub-agent; one with a prompt skill mention and hidden reasoning. */
function turns(start: Date): { prompt: string; nodes: MessageInitShape<typeof ReasoningNodeSchema>[] }[] {
  const at = (s: number) => timestampFromDate(new Date(start.getTime() + s * 1000));
  const g = { provider: "google", model: "gemini-3-pro", author: "conductor" };
  return [
    {
      prompt: "Add retries to the uploader, with backoff, and make sure the tests still pass",
      nodes: [
        {
          id: "n0",
          kind: "turn",
          turnIndex: 0,
          title: "Add retries to the uploader, with backoff, and make sure the tests still pass",
          text: "Add retries to the uploader, with backoff, and make sure the tests still pass",
          author: "user",
          status: "ok",
          start: at(0),
          durationMs: 41_200n,
          usage: create(UsageSchema, { calls: 7, input: 48_200n, output: 3_900n, reasoning: 1_640n, costUsd: 0.0814, priced: true }),
        },
        {
          id: "n1",
          parent: "n0",
          kind: "call",
          turnIndex: 0,
          ...g,
          tier: "mid",
          effort: "medium",
          status: "ok",
          start: at(0),
          durationMs: 3_100n,
          usage: usage(9_288, 631, 410, 0.0121),
        },
        {
          id: "n2",
          parent: "n1",
          kind: "thought",
          turnIndex: 0,
          author: "conductor",
          title: "Finding where uploads fail",
          text: "**Finding where uploads fail**\nThe client calls `http.Do` once and returns the first error, so a dropped connection fails the whole upload.",
          status: "ok",
        },
        {
          id: "n3",
          parent: "n1",
          kind: "thought",
          turnIndex: 0,
          author: "conductor",
          title: "Choosing what to retry",
          text: "**Choosing what to retry**\nOnly idempotent requests and 5xx or timeout errors: a 4xx means the request itself is wrong.",
          status: "ok",
        },
        {
          id: "n4",
          parent: "n1",
          kind: "skill",
          turnIndex: 0,
          author: "conductor",
          tool: "activate_skill",
          title: "go",
          skillName: "go",
          skillType: 2,
          skillAppliedType: 2,
          skillAction: "activate",
          refsAvailable: 3,
          refsRead: 1,
          scriptsAvailable: 0,
          scriptsRun: 0,
          args: { skill_name: "go" } as JsonObject,
          result: { skill_name: "go", references: ["references/concurrency.md", "references/testing.md", "references/errors.md"] } as JsonObject,
          status: "ok",
          durationMs: 14n,
        },
        {
          id: "n5",
          parent: "n1",
          kind: "skill",
          turnIndex: 0,
          author: "conductor",
          tool: "read_skill_file",
          title: "go · references/testing.md",
          skillName: "go",
          skillType: 2,
          skillAppliedType: 2,
          skillAction: "reference",
          refsAvailable: 3,
          refsRead: 1,
          args: { skill_name: "go", path: "references/testing.md" } as JsonObject,
          result: { path: "references/testing.md", content: "Use table-driven tests with -race and context deadlines." } as JsonObject,
          status: "ok",
          durationMs: 8n,
        },
        {
          id: "n6",
          parent: "n1",
          kind: "tool",
          turnIndex: 0,
          author: "conductor",
          tool: "read_file",
          title: "read_file",
          args: { path: "pkg/upload/client.go" } as JsonObject,
          result: { lines: 212 } as JsonObject,
          status: "ok",
          durationMs: 12n,
        },
        {
          id: "n7",
          parent: "n1",
          kind: "tool",
          turnIndex: 0,
          author: "conductor",
          tool: "grep",
          title: "grep",
          args: { pattern: "Do(req", path: "pkg/upload" } as JsonObject,
          result: { matches: 3 } as JsonObject,
          status: "ok",
          durationMs: 40n,
        },
        {
          id: "n8",
          parent: "n0",
          kind: "call",
          turnIndex: 0,
          ...g,
          tier: "mid",
          effort: "medium",
          status: "ok",
          start: at(4),
          durationMs: 5_800n,
          usage: usage(11_020, 1_204, 520, 0.0188),
        },
        {
          id: "n9",
          parent: "n8",
          kind: "thought",
          turnIndex: 0,
          author: "conductor",
          title: "Writing the backoff",
          text: "**Writing the backoff**\nExponential, starting at 200 ms with jitter, capped at 5 s and 4 attempts, and stopping when the context is cancelled.",
          status: "ok",
        },
        {
          id: "n10",
          parent: "n8",
          kind: "skill",
          turnIndex: 0,
          author: "conductor",
          tool: "activate_skill",
          title: "testing-tdd",
          skillName: "testing-tdd",
          skillType: 3,
          skillAppliedType: 3,
          skillAction: "activate",
          refsAvailable: 1,
          refsRead: 0,
          scriptsAvailable: 2,
          scriptsRun: 2,
          args: { skill_name: "testing-tdd" } as JsonObject,
          result: { skill_name: "testing-tdd", references: ["references/tables.md"], scripts: ["scripts/check.py", "scripts/audit.py"] } as JsonObject,
          status: "ok",
          durationMs: 16n,
        },
        {
          id: "n11",
          parent: "n8",
          kind: "tool",
          turnIndex: 0,
          author: "conductor",
          tool: "replace_in_file",
          title: "replace_in_file",
          args: { path: "pkg/upload/client.go", old: "resp, err := c.http.Do(req)", new: "resp, err := c.doWithRetry(ctx, req)" } as JsonObject,
          result: { replaced: 1 } as JsonObject,
          status: "ok",
          durationMs: 9n,
        },
        {
          id: "n12",
          parent: "n8",
          kind: "tool",
          turnIndex: 0,
          author: "conductor",
          tool: "run_shell",
          title: "run_shell",
          args: { command: "go test ./pkg/upload/..." } as JsonObject,
          result: { error: "exit status 1", output: "--- FAIL: TestUploadTimeout (0.20s)\n    client_test.go:88: expected 1 attempt, got 4" } as JsonObject,
          status: "failed",
          durationMs: 6_400n,
        },
        {
          id: "n13",
          parent: "n8",
          kind: "skill",
          turnIndex: 0,
          author: "conductor",
          tool: "run_skill_script",
          title: "testing-tdd · scripts/check.py",
          skillName: "testing-tdd",
          skillType: 3,
          skillAppliedType: 3,
          skillAction: "script",
          scriptsAvailable: 2,
          scriptsRun: 1,
          args: { skill: "testing-tdd", script: "scripts/check.py" } as JsonObject,
          result: { exit_code: 1, stderr: "TestUploadTimeout failed assertion" } as JsonObject,
          status: "failed",
          durationMs: 840n,
        },
        {
          id: "n14",
          parent: "n0",
          kind: "call",
          turnIndex: 0,
          ...g,
          tier: "frontier",
          effort: "high",
          escalated: true,
          routingNote: "escalated from mid after deterministic test failure",
          status: "ok",
          start: at(17),
          durationMs: 2_900n,
          usage: usage(12_400, 380, 260, 0.0141),
        },
        {
          id: "n15",
          parent: "n14",
          kind: "thought",
          turnIndex: 0,
          author: "conductor",
          title: "The test expects one attempt",
          text: "**The test expects one attempt**\nTestUploadTimeout sets a 100 ms deadline: the retry should give up once the context is done, which it does, but the test counts attempts. The test is out of date, not the code.",
          status: "ok",
        },
        {
          id: "n16",
          parent: "n14",
          kind: "tool",
          turnIndex: 0,
          author: "conductor",
          tool: "replace_in_file",
          title: "replace_in_file",
          args: { path: "pkg/upload/client_test.go" } as JsonObject,
          result: { replaced: 1 } as JsonObject,
          status: "ok",
          durationMs: 7n,
        },
        {
          id: "n17",
          parent: "n14",
          kind: "tool",
          turnIndex: 0,
          author: "conductor",
          tool: "run_shell",
          title: "run_shell",
          args: { command: "go test ./pkg/upload/..." } as JsonObject,
          result: { output: "ok  \tpkg/upload\t1.42s" } as JsonObject,
          status: "ok",
          durationMs: 4_100n,
        },
        {
          id: "n18",
          parent: "n14",
          kind: "skill",
          turnIndex: 0,
          author: "conductor",
          tool: "run_skill_script",
          title: "testing-tdd · scripts/check.py",
          skillName: "testing-tdd",
          skillType: 3,
          skillAppliedType: 3,
          skillAction: "script",
          scriptsAvailable: 2,
          scriptsRun: 2,
          args: { skill: "testing-tdd", script: "scripts/check.py" } as JsonObject,
          result: { exit_code: 0, stdout: "all checks passed" } as JsonObject,
          status: "ok",
          durationMs: 620n,
        },
        {
          id: "n19",
          parent: "n0",
          kind: "call",
          turnIndex: 0,
          ...g,
          tier: "frontier",
          status: "ok",
          start: at(24),
          durationMs: 1_800n,
          usage: usage(12_900, 210, 120, 0.0098),
        },
        {
          id: "n20",
          parent: "n19",
          kind: "thought",
          turnIndex: 0,
          author: "conductor",
          title: "Asking for a second look",
          text: "Retries change behaviour under load; a reviewer should check the backoff and the cancellation.",
          status: "ok",
        },
        {
          id: "n21",
          parent: "n19",
          kind: "agent",
          turnIndex: 0,
          tool: "invoke_agent",
          title: "reviewer",
          author: "conductor",
          tier: "lightweight",
          args: { agent_name: "reviewer", prompt: "Review the retry in pkg/upload/client.go" } as JsonObject,
          result: { response: "Looks right. One note: cap the total wait, not just each delay." } as JsonObject,
          status: "ok",
          durationMs: 9_600n,
          usage: create(UsageSchema, { calls: 2, input: 6_100n, output: 690n, reasoning: 330n, costUsd: 0.0094, priced: true }),
        },
        {
          id: "n22",
          parent: "n21",
          kind: "call",
          turnIndex: 0,
          provider: "google",
          model: "gemini-3-flash",
          author: "reviewer",
          tier: "lightweight",
          effort: "low",
          status: "ok",
          durationMs: 2_400n,
          usage: usage(3_000, 420, 330, 0.0051),
        },
        {
          id: "n23",
          parent: "n22",
          kind: "thought",
          turnIndex: 0,
          title: "Checking the backoff",
          text: "Delays double from 200 ms with jitter, capped at 5 s; four attempts can wait up to about 8.6 s in all.",
          author: "reviewer",
          status: "ok",
        },
        {
          id: "n24",
          parent: "n22",
          kind: "skill",
          turnIndex: 0,
          author: "reviewer",
          tool: "activate_skill",
          title: "code-review",
          skillName: "code-review",
          skillType: 1,
          skillAppliedType: 1,
          skillAction: "activate",
          args: { skill_name: "code-review" } as JsonObject,
          result: { skill_name: "code-review" } as JsonObject,
          status: "ok",
          durationMs: 11n,
        },
        {
          id: "n25",
          parent: "n22",
          kind: "tool",
          turnIndex: 0,
          tool: "git_diff",
          title: "git_diff",
          author: "reviewer",
          args: { path: "pkg/upload" } as JsonObject,
          result: { files: 2 } as JsonObject,
          status: "ok",
          durationMs: 30n,
        },
        {
          id: "n26",
          parent: "n21",
          kind: "call",
          turnIndex: 0,
          provider: "google",
          model: "gemini-3-flash",
          author: "reviewer",
          tier: "lightweight",
          status: "ok",
          durationMs: 1_900n,
          usage: usage(3_100, 270, 0, 0.0043),
        },
        {
          id: "n27",
          parent: "n26",
          kind: "text",
          turnIndex: 0,
          title: "Looks right.",
          text: "Looks right. One note: cap the total wait, not just each delay.",
          author: "reviewer",
          status: "ok",
        },
        {
          id: "n28",
          parent: "n0",
          kind: "call",
          turnIndex: 0,
          ...g,
          tier: "frontier",
          status: "ok",
          start: at(36),
          durationMs: 2_200n,
          usage: usage(13_600, 840, 0, 0.0172),
        },
        {
          id: "n29",
          parent: "n28",
          kind: "text",
          turnIndex: 0,
          author: "conductor",
          title: "The uploader now retries with backoff.",
          text: "The uploader now retries with backoff: up to 4 attempts on timeouts and 5xx answers, 200 ms doubling with jitter, capped at 5 s, and it stops as soon as the request is cancelled.\n\nI updated `TestUploadTimeout`, which counted attempts, and the tests pass. The reviewer suggests capping the total wait as well; say if you'd like that.",
          status: "ok",
        },
      ],
    },
    {
      prompt: "What's the total wait at most?",
      nodes: [
        {
          id: "n0",
          kind: "turn",
          turnIndex: 1,
          title: "What's the total wait at most?",
          text: "What's the total wait at most?",
          author: "user",
          status: "ok",
          start: at(60),
          durationMs: 2_600n,
          usage: usage(14_100, 900, 512, 0.0215),
        },
        {
          id: "n1",
          parent: "n0",
          kind: "skill",
          turnIndex: 1,
          author: "conductor",
          title: "code-review",
          skillName: "code-review",
          skillType: 1,
          skillAppliedType: 1,
          skillAction: "mention",
          status: "ok",
          start: at(60),
        },
        {
          id: "n2",
          parent: "n0",
          kind: "call",
          turnIndex: 1,
          provider: "openai",
          model: "gpt-5.2",
          author: "conductor",
          tier: "frontier",
          effort: "medium",
          status: "ok",
          hidden: true,
          durationMs: 2_600n,
          usage: usage(14_100, 900, 512, 0.0215),
        },
        {
          id: "n3",
          parent: "n2",
          kind: "text",
          turnIndex: 1,
          author: "conductor",
          title: "About 8.6 seconds",
          text: "About 8.6 seconds: 200 + 400 + 800 + 1,600 ms of delay, plus jitter, plus the attempts themselves.",
          status: "ok",
        },
      ],
    },
  ];
}

function summarizeSkills(nodes: ReasoningNode[]) {
  const byName = new Map<
    string,
    {
      name: string;
      skillType: number;
      appliedType: number;
      meta: boolean;
      activations: number;
      mentions: number;
      commands: number;
      refsAvailable: number;
      refsRead: number;
      scriptsAvailable: number;
      scriptsRun: number;
      failures: number;
      agents: Set<string>;
      turns: Set<number>;
    }
  >();

  for (const n of nodes) {
    if (n.kind !== "skill") continue;
    const name = n.skillName || n.title;
    if (!name) continue;
    let s = byName.get(name);
    if (!s) {
      s = {
        name,
        skillType: n.skillType || 1,
        appliedType: n.skillAppliedType || 1,
        meta: n.skillMeta,
        activations: 0,
        mentions: 0,
        commands: 0,
        refsAvailable: 0,
        refsRead: 0,
        scriptsAvailable: 0,
        scriptsRun: 0,
        failures: 0,
        agents: new Set<string>(),
        turns: new Set<number>(),
      };
      byName.set(name, s);
    }
    s.skillType = Math.max(s.skillType, n.skillType);
    s.appliedType = Math.max(s.appliedType, n.skillAppliedType);
    s.meta = s.meta || n.skillMeta;
    s.refsAvailable = Math.max(s.refsAvailable, n.refsAvailable);
    s.scriptsAvailable = Math.max(s.scriptsAvailable, n.scriptsAvailable);
    if (n.skillAction === "activate") s.activations++;
    else if (n.skillAction === "mention") s.mentions++;
    else if (n.skillAction === "command") s.commands++;
    else if (n.skillAction === "reference") s.refsRead++;
    else if (n.skillAction === "script") s.scriptsRun++;
    if (n.status === "failed") s.failures++;
    if (n.author && n.author !== "user") s.agents.add(n.author);
    s.turns.add(n.turnIndex);
  }

  return [...byName.values()]
    .sort((a, b) => a.name.localeCompare(b.name))
    .map((s) =>
      create(ReasoningSkillSummarySchema, {
        name: s.name,
        skillType: s.skillType,
        appliedType: s.appliedType,
        meta: s.meta,
        activations: s.activations,
        mentions: s.mentions,
        commands: s.commands,
        refsAvailable: s.refsAvailable,
        refsRead: s.refsRead,
        scriptsAvailable: s.scriptsAvailable,
        scriptsRun: s.scriptsRun,
        failures: s.failures,
        agents: [...s.agents].sort(),
        turns: [...s.turns].sort((a, b) => a - b),
      }),
    );
}

const tierRank: Record<string, number> = { lightweight: 0, mid: 1, frontier: 2 };

function summarizeRouting(nodes: ReasoningNode[]) {
  const byTier = new Map<string, { calls: number; input: bigint; output: bigint; reasoning: bigint; costUsd: number }>();
  let escalations = 0;
  let dynamicEffortCalls = 0;

  for (const n of nodes) {
    if (n.kind !== "call") continue;
    if (n.escalated) escalations++;
    if (n.effort) dynamicEffortCalls++;
    if (!n.tier) continue;
    const cur = byTier.get(n.tier) ?? { calls: 0, input: 0n, output: 0n, reasoning: 0n, costUsd: 0 };
    cur.calls += n.usage?.calls || 1;
    cur.input += n.usage?.input ?? 0n;
    cur.output += n.usage?.output ?? 0n;
    cur.reasoning += n.usage?.reasoning ?? 0n;
    cur.costUsd += n.usage?.costUsd ?? 0;
    byTier.set(n.tier, cur);
  }

  return create(ReasoningRoutingSummarySchema, {
    byTier: [...byTier.entries()]
      .sort(([a], [b]) => (tierRank[a] ?? 9) - (tierRank[b] ?? 9) || a.localeCompare(b))
      .map(([tier, u]) =>
        create(TierUsageSchema, {
          tier,
          usage: create(UsageSchema, { calls: u.calls, input: u.input, output: u.output, reasoning: u.reasoning, costUsd: u.costUsd, priced: true }),
        }),
      ),
    escalations,
    fallbacks: 0,
    dynamicEffortCalls,
  });
}

/** GetReasoning for the fake: its two turns (single turn or global), once the chat has a prompt. */
export function fakeReasoning(prompts: number, turn?: number, global = false): GetReasoningResponse {
  if (prompts === 0) return create(GetReasoningResponseSchema, { turn: -1, global });
  const all = turns(new Date(Date.now() - 5 * 60_000));
  const turnSummaries = all.map((x, i) => {
    const root = x.nodes[0];
    const skillNames = [...new Set(x.nodes.filter((n) => n.kind === "skill").map((n) => n.skillName || n.title || "").filter(Boolean))];
    const tiers = [...new Set(x.nodes.filter((n) => n.kind === "call" && n.tier).map((n) => n.tier!))].sort(
      (a, b) => (tierRank[a] ?? 9) - (tierRank[b] ?? 9) || a.localeCompare(b),
    );
    return create(ReasoningTurnSchema, {
      index: i,
      prompt: x.prompt,
      start: root.start,
      calls: root.usage?.calls ?? 0,
      thoughts: x.nodes.filter((n) => n.kind === "thought").length,
      usage: root.usage,
      skills: skillNames.length,
      skillNames,
      tiers,
    });
  });

  if (global) {
    let seq = 0;
    const combined: ReasoningNode[] = [];
    for (const x of all) {
      const idMap = new Map<string, string>();
      for (const n of x.nodes) idMap.set(n.id!, `n${seq++}`);
      for (const n of x.nodes) {
        combined.push(
          create(ReasoningNodeSchema, {
            ...n,
            id: idMap.get(n.id!)!,
            parent: n.parent ? (idMap.get(n.parent) ?? n.parent) : "",
          }),
        );
      }
    }
    return create(GetReasoningResponseSchema, {
      turn: -1,
      global: true,
      turns: turnSummaries,
      nodes: combined,
      skills: summarizeSkills(combined),
      routing: summarizeRouting(combined),
    });
  }

  const shown = turn === undefined || turn >= all.length ? all.length - 1 : Math.max(0, turn);
  const nodes = all[shown].nodes.map((n) => create(ReasoningNodeSchema, n));
  return create(GetReasoningResponseSchema, {
    turn: shown,
    global: false,
    turns: turnSummaries,
    nodes,
    skills: summarizeSkills(nodes),
    routing: summarizeRouting(nodes),
  });
}
