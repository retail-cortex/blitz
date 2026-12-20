/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// SIFT self-improvement (/si) slash command handlers and parsers
// (.agents/specs/016 SIFT-12..SIFT-16, .agents/specs/018 SIFTA-05, .agents/specs/019 SIFTU-07).
import { sessions, workspaces } from "./api";
import { showView } from "./events";
import { t } from "./i18n";
import { startSiftRun } from "./siftRuns";
import type { CommandContext } from "./slashCommands";

const diffFence = (body: string) => ["```diff", body, "```"].join("\n");

/**
 * Performs shell-style quote-aware tokenization so quoted multi-word command flag values
 * (`eval "..."` and `easy "..."`) parse cleanly without usage errors, matching CLI
 * `apps/cli/internal/tui/sift.go` (Implements: SIFTA-05).
 */
export function tokenizeSIArgs(input: string): string[] | undefined {
  const tokens: string[] = [];
  let cur = "";
  let inToken = false;
  let quote: "" | "'" | '"' = "";
  const flush = () => {
    if (inToken) {
      tokens.push(cur);
      cur = "";
      inToken = false;
    }
  };
  for (let i = 0; i < input.length; i++) {
    const ch = input[i];
    if (quote === "'") {
      if (ch === "'") quote = "";
      else cur += ch;
    } else if (quote === '"') {
      if (ch === '"') quote = "";
      else if (ch === "\\" && i + 1 < input.length) {
        const next = input[i + 1];
        if (next === '"' || next === "\\") {
          cur += next;
          i++;
        } else {
          cur += ch;
        }
      } else {
        cur += ch;
      }
    } else if (ch === " " || ch === "\t" || ch === "\n" || ch === "\r") {
      flush();
    } else if (ch === "'" || ch === '"') {
      quote = ch;
      inToken = true;
    } else if (ch === "\\") {
      if (i + 1 >= input.length) return undefined;
      i++;
      cur += input[i];
      inToken = true;
    } else {
      cur += ch;
      inToken = true;
    }
  }
  if (quote !== "") return undefined;
  flush();
  return tokens;
}

/**
 * Normalizes whitespace-split argument arrays that still carry raw shell quotes, matching CLI
 * `rejoinQuotedTokens` (Implements: SIFTA-05).
 */
export function rejoinQuotedTokens(args: string[]): string[] | undefined {
  if (!args.some((a) => a.startsWith('"') || a.startsWith("'"))) return args;
  const out: string[] = [];
  for (let i = 0; i < args.length; i++) {
    const tok = args[i];
    if (!tok || (tok[0] !== '"' && tok[0] !== "'")) {
      out.push(tok);
      continue;
    }
    let joined = tok;
    while (true) {
      const parsed = tokenizeSIArgs(joined);
      if (parsed && parsed.length === 1) {
        out.push(parsed[0]);
        break;
      }
      i++;
      if (i >= args.length) return undefined;
      joined += " " + args[i];
    }
  }
  return out;
}

/** A conversation's resolved SIFT self-improvement settings (.agents/specs/016 SIFT-13). */
export interface SelfImprove {
  enabled: boolean;
  nudge: boolean;
  useSkillRubrics: boolean;
  codingModel: string;
  expandModel: string;
  judgeModel: string;
  frontierJudgeModel: string;
  maxCostUsd: number;
  allowUnpriced: boolean;
  maxNodes: number;
  maxComparisons: number;
  consistencyTrials: number;
  maxWallTime: string;
}

/** Normalizes partial SIFT self-improvement settings from the daemon (.agents/specs/016 SIFT-13). */
export const siOf = (s?: Partial<SelfImprove>): SelfImprove => ({
  enabled: s?.enabled ?? false,
  nudge: s?.nudge ?? true,
  useSkillRubrics: s?.useSkillRubrics ?? true,
  codingModel: s?.codingModel ?? "",
  expandModel: s?.expandModel ?? "",
  judgeModel: s?.judgeModel ?? "",
  frontierJudgeModel: s?.frontierJudgeModel ?? "",
  maxCostUsd: s?.maxCostUsd || 5.0,
  allowUnpriced: s?.allowUnpriced ?? false,
  maxNodes: s?.maxNodes || 12,
  maxComparisons: s?.maxComparisons || 6,
  consistencyTrials: s?.consistencyTrials || 1,
  maxWallTime: s?.maxWallTime || "30m",
});

/** Compares two resolved SIFT settings objects for value equality. */
export const sameSI = (a: SelfImprove, b: SelfImprove) =>
  a.enabled === b.enabled &&
  a.nudge === b.nudge &&
  a.useSkillRubrics === b.useSkillRubrics &&
  a.codingModel === b.codingModel &&
  a.expandModel === b.expandModel &&
  a.judgeModel === b.judgeModel &&
  a.frontierJudgeModel === b.frontierJudgeModel &&
  a.maxCostUsd === b.maxCostUsd &&
  a.allowUnpriced === b.allowUnpriced &&
  a.maxNodes === b.maxNodes &&
  a.maxComparisons === b.maxComparisons &&
  a.consistencyTrials === b.consistencyTrials &&
  a.maxWallTime === b.maxWallTime;

/** Formats s in one line, as the terminal says it (.agents/specs/016 SIFT-13). */
export const siStatus = (s: SelfImprove) =>
  t("si.status", {
    state: t(s.enabled ? "si.on" : "si.off"),
    nudge: t(s.nudge ? "si.on" : "si.off"),
    skills: t(s.useSkillRubrics ? "si.on" : "si.off"),
    budget: s.maxCostUsd.toFixed(2),
    nodes: String(s.maxNodes),
    comparisons: String(s.maxComparisons),
    trials: String(s.consistencyTrials),
    coding: s.codingModel || t("si.auto"),
    expand: s.expandModel || t("si.auto"),
    judge: s.judgeModel || t("si.auto"),
    frontier: s.frontierJudgeModel || t("si.auto"),
  });

const clearModelValue = (v: string) => {
  const low = v.toLowerCase();
  return low === "auto" || low === "default" || low === "clear" ? "" : v;
};

type ModelField = "codingModel" | "expandModel" | "judgeModel" | "frontierJudgeModel";
const modelFlagField: Record<string, ModelField> = {
  coding: "codingModel",
  expand: "expandModel",
  judge: "judgeModel",
  "frontier-judge": "frontierJudgeModel",
};

function parseSharedSIFlag(flag: string, raw: string | undefined, allowClear: boolean, target: Partial<SelfImprove>): "matched" | "invalid" | "unmatched" {
  if (flag === "budget") {
    const v = Number(raw);
    if (!Number.isFinite(v) || v <= 0) return "invalid";
    target.maxCostUsd = v;
    return "matched";
  }
  if (flag === "nodes" || flag === "targets" || flag === "trials") {
    const n = Number(raw);
    if (!Number.isInteger(n)) return "invalid";
    if (flag === "nodes") {
      if (n <= 0) return "invalid";
      target.maxNodes = n;
    } else if (flag === "targets") {
      if (n < 0 || n > 10) return "invalid";
      target.maxComparisons = n;
    } else {
      if (n <= 0) return "invalid";
      target.consistencyTrials = n;
    }
    return "matched";
  }
  const field = modelFlagField[flag];
  if (!field) return "unmatched";
  if (!raw) return "invalid";
  target[field] = allowClear ? clearModelValue(raw) : raw;
  return "matched";
}

/** Parses /si settings subcommands, matching apps/cli/internal/tui/sift.go (Implements: SIFT-16). */
export function parseSISettings(args: string[], cur: SelfImprove): SelfImprove | undefined {
  const next = { ...cur };
  for (let i = 0; i < args.length; i++) {
    const a = args[i].toLowerCase();
    if (a === "status") continue;
    if (a === "on" || a === "off") {
      next.enabled = a === "on";
      continue;
    }
    const shared = parseSharedSIFlag(a, args[i + 1], true, next);
    if (shared === "matched") {
      i++;
      continue;
    }
    if (shared === "invalid") return undefined;
    if (a === "nudge" || a === "skills") {
      const v = args[++i];
      if (v !== "on" && v !== "off") return undefined;
      if (a === "nudge") next.nudge = v === "on";
      else next.useSkillRubrics = v === "on";
    } else if (a === "timeout") {
      const v = args[++i];
      if (!v) return undefined;
      next.maxWallTime = v;
    } else {
      return undefined;
    }
  }
  return next;
}

/** Parsed arguments for `/si recommend` and `/si run`. */
export interface ParsedSIRunArgs {
  target: string;
  mode: string;
  settings: Partial<SelfImprove>;
  allowPaths: string[];
  easyCmd: string;
  evalCmd: string;
}

/** Parses `/si recommend` and `/si run` arguments, matching apps/cli/internal/tui/sift.go (Implements: SIFTA-05). */
export function parseSIRunArgs(rawArgs: string[]): ParsedSIRunArgs | undefined {
  const args = rejoinQuotedTokens(rawArgs);
  if (!args) return undefined;
  const settings: Partial<SelfImprove> = {};
  const allowPaths: string[] = [];
  let target = "";
  let mode = "";
  let easyCmd = "";
  let evalCmd = "";
  for (let i = 0; i < args.length; i++) {
    const a = args[i];
    const low = a.toLowerCase();
    const shared = parseSharedSIFlag(low, args[i + 1], false, settings);
    if (shared === "matched") {
      i++;
      continue;
    }
    if (shared === "invalid") return undefined;
    if (low === "allow" || low === "easy" || low === "eval" || low === "mode") {
      const v = args[++i];
      if (!v) return undefined;
      if (low === "allow") allowPaths.push(...v.split(",").map((p) => p.trim()).filter(Boolean));
      else if (low === "easy") easyCmd = v;
      else if (low === "eval") {
        evalCmd = v;
        if (!mode) mode = "code";
      } else mode = v.toLowerCase();
    } else if (!target) {
      target = a;
    } else {
      return undefined;
    }
  }
  return { target, mode, settings, allowPaths, easyCmd, evalCmd };
}

/** Tokenizes a raw `/si run ...` line with shell-style quotes before parsing options (Implements: SIFTA-05). */
export function parseSIRunLine(line: string): ParsedSIRunArgs | undefined {
  const tokens = tokenizeSIArgs(line);
  return tokens ? parseSIRunArgs(tokens) : undefined;
}

/** Parses optional run ID and node ID (with or without `#`) in either order, matching CLI siDiff/siApply. */
export function parseSINodeArgs(args: string[]): { runId: string; nodeId: number } {
  let runId = "";
  let nodeId = -1;
  for (const a of args) {
    const stripped = a.replace(/^#/, "");
    if (/^\d+$/.test(stripped)) nodeId = Number(stripped);
    else if (!runId) runId = a;
  }
  return { runId, nodeId };
}

async function runSIRecommend(c: CommandContext, args: string[]) {
  const parsed = parseSIRunArgs(args);
  if (!parsed) return c.say(t("si.usage"), "error");
  const rec = await workspaces.recommendSelfImprove({
    workspace: c.dir,
    sessionId: c.sessionId ?? "",
    target: parsed.target,
    mode: parsed.mode,
    overrides: siOf(parsed.settings),
  });
  const lines = [
    t("si.recommend_header", { target: rec.target, mode: rec.mode, coding: rec.codingModel, expand: rec.expandModel, judge: rec.judgeModel }),
    t("si.recommend_cost", {
      total: rec.estTotalUsd.toFixed(2),
      expand: rec.estExpandUsd.toFixed(2),
      judge: rec.estJudgeUsd.toFixed(2),
      eval: rec.estEvalUsd.toFixed(2),
      budget: rec.maxCostUsd.toFixed(2),
      nodes: rec.maxNodes,
      comparisons: rec.maxComparisons,
      trials: rec.consistencyTrials,
    }),
    ...rec.presets.map((p) => t("si.recommend_preset", { name: p.name, nodes: p.maxNodes, comparisons: p.maxComparisons, trials: p.consistencyTrials, est: p.estCostUsd.toFixed(2), budget: p.maxCostUsd.toFixed(2) })),
    ...rec.warnings.map((warn) => t("si.warning", { warning: warn })),
    t("si.recommend_cmd", { command: rec.command }),
  ];
  return c.say(lines.join("\n"), "info", true);
}

// Starts a daemon-owned background SIFT run and immediately surfaces live status + Studio link (Implements: SIFTU-04, SIFTU-07).
async function runSIRun(c: CommandContext, args: string[]) {
  const parsed = parseSIRunArgs(args);
  if (!parsed) return c.say(t("si.usage"), "error");
  const run = await startSiftRun({
    workspace: c.dir,
    sessionId: c.sessionId ?? "",
    target: parsed.target,
    mode: parsed.mode,
    settings: siOf(parsed.settings),
    allowPaths: parsed.allowPaths,
    easyCmd: parsed.easyCmd,
    evalCmd: parsed.evalCmd,
  });
  if (!run) return;
  const openMonitor = () => showView({ dir: c.dir, view: "studio", studio: "sift", run: run.runId });
  c.snack(t("desktop.sift.started_toast", { run: run.runId, target: run.target || parsed.target || "habits" }), {
    action: { label: t("desktop.sift.open_monitor"), run: openMonitor },
  });
  return c.say(
    t("desktop.sift.started_notice", {
      run: run.runId,
      target: run.target || parsed.target || "habits",
      mode: run.mode || parsed.mode || "harness",
      nodes: run.nodes.length,
      maxNodes: run.settings?.maxNodes || parsed.settings.maxNodes || 12,
      spent: (run.cost?.totalUsd ?? 0).toFixed(2),
      cap: (run.cost?.maxCostUsd ?? parsed.settings.maxCostUsd ?? 5).toFixed(2),
    }),
    "info",
    true,
  );
}

async function runSIResults(c: CommandContext, args: string[]) {
  const r = await workspaces.listSelfImproveRuns({ workspace: c.dir, limit: 10 });
  const runs = args[0] ? r.runs.filter((run) => run.runId === args[0]) : r.runs;
  if (runs.length === 0) return c.say(t("si.no_runs"));
  const lines: string[] = [];
  for (const run of runs) {
    lines.push(t("si.run_row", { run: run.runId, target: run.target, mode: run.mode, status: run.status, nodes: run.nodes.length, best: run.bestNodeId, spent: (run.cost?.totalUsd ?? 0).toFixed(2), budget: (run.cost?.maxCostUsd ?? 5).toFixed(2) }));
    for (const n of run.nodes) {
      lines.push(t("si.node_row", { id: n.id, parent: n.parentId, acc: `${(n.accuracy * 100).toFixed(1)}%`, bt: n.btScore.toFixed(2), visits: n.visits, summary: n.summary }));
    }
  }
  return c.say(lines.join("\n"), "info", true);
}

async function runSIDiff(c: CommandContext, args: string[]) {
  const { runId, nodeId } = parseSINodeArgs(args);
  const d = await workspaces.getSelfImproveDiff({ workspace: c.dir, runId, nodeId });
  return c.say([t("si.diff_header", { run: d.runId, node: d.nodeId, branch: d.branch, summary: d.summary }), "", diffFence(d.diff || t("si.diff_empty", { node: d.nodeId }))].join("\n"), "info", true);
}

async function runSIApply(c: CommandContext, args: string[]) {
  const { runId, nodeId } = parseSINodeArgs(args);
  if (nodeId < 0) return c.say(t("si.apply_usage"), "error");
  const d = await workspaces.applySelfImproveNode({ workspace: c.dir, runId, nodeId });
  c.settingsChanged();
  return c.say(t("si.applied", { node: d.nodeId, files: d.changedFiles.join(", ") }));
}

async function runSISettings(c: CommandContext, args: string[]) {
  if (!c.sessionId) return c.say(t("si.no_session"));
  const was = siOf((await sessions.getSessionSelfImprove({ workspace: c.dir, sessionId: c.sessionId })).settings);
  const next = parseSISettings(args, was);
  if (!next) return c.say(t("si.usage"), "error");
  let now = was;
  if (!sameSI(next, was)) now = siOf((await sessions.setSessionSelfImprove({ workspace: c.dir, sessionId: c.sessionId, settings: next })).settings);
  c.say(siStatus(now));
}

/** Executes the `/si` slash command and its subcommands (Implements: SIFT-12..SIFT-16, SIFTA-05, SIFTU-07). */
export async function runSICommand(c: CommandContext): Promise<void> {
  const w = tokenizeSIArgs(c.args);
  if (!w) return c.say(t("si.usage"), "error");
  const sub = w[0]?.toLowerCase();
  const rest = w.slice(1);
  if (sub === "recommend") return runSIRecommend(c, rest);
  if (sub === "run") return runSIRun(c, rest);
  if (sub === "stop") {
    const r = await workspaces.stopSelfImprove({ workspace: c.dir, runId: rest[0] ?? "" });
    return c.say(t("si.stopped", { run: r.run?.runId ?? "", status: r.run?.status ?? "" }));
  }
  if (sub === "results") return runSIResults(c, rest);
  if (sub === "diff") return runSIDiff(c, rest);
  if (sub === "apply") return runSIApply(c, rest);
  return runSISettings(c, w);
}
