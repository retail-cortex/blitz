/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Proves SIFTU-08, SIFTU-09, SIFTU-10, and SIFTU-11:
// - SiftConfigPanel hydrates from RecommendSelfImprove, renders target/mode/AllowPaths/deny notice,
//   conditional eval_cmd/easy_cmd fields, presets, cost breakdown, warnings, Copy /si Command, and Start Run.
// - SiftRunsPane displays runs, live node archive table (Best Accuracy vs Judge #1), live cost, Stop,
//   inline Diff Review against HEAD, and human-gated Apply calling workspaces.reloadAgentFiles.

import { create } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SnackbarProvider } from "@blitz/webui";
import { FileKind } from "../gen/blitz/v1/file_pb";
import {
  RecommendSelfImproveResponseSchema,
  SelfImproveCostSchema,
  SelfImproveEventSchema,
  SelfImproveNodeSchema,
  SelfImprovePresetSchema,
  SelfImproveRunSchema,
} from "../gen/blitz/v1/workspace_pb";

const recommendMock = vi.fn();
const startMock = vi.fn();
const listRunsMock = vi.fn();
const watchRunMock = vi.fn();
const stopRunMock = vi.fn();
const deleteRunMock = vi.fn();
const diffMock = vi.fn();
const applyMock = vi.fn();
const reloadMock = vi.fn();
const listDirMock = vi.fn();
const findFilesMock = vi.fn();
const copyTextMock = vi.fn<(...args: unknown[]) => Promise<void>>(async () => {});

vi.mock("../clipboard", () => ({
  copyText: (...a: unknown[]) => copyTextMock(...a),
}));

vi.mock("../api", () => ({
  config: {
    listModels: vi.fn(async () => ({ providers: [], defaultProvider: "" })),
  },
  workspaces: {
    recommendSelfImprove: (...a: unknown[]) => recommendMock(...a),
    startSelfImprove: (...a: unknown[]) => startMock(...a),
    listSelfImproveRuns: (...a: unknown[]) => listRunsMock(...a),
    watchSelfImproveRun: (...a: unknown[]) => watchRunMock(...a),
    stopSelfImprove: (...a: unknown[]) => stopRunMock(...a),
    deleteSelfImproveRun: (...a: unknown[]) => deleteRunMock(...a),
    getSelfImproveDiff: (...a: unknown[]) => diffMock(...a),
    applySelfImproveNode: (...a: unknown[]) => applyMock(...a),
    reloadAgentFiles: (...a: unknown[]) => reloadMock(...a),
  },
  sessions: {},
  files: {
    listDir: (...a: unknown[]) => listDirMock(...a),
    findFiles: (...a: unknown[]) => findFilesMock(...a),
  },
  workers: {},
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let SiftConfigPanel: typeof import("./SiftConfigPanel").SiftConfigPanel;
let buildSICommand: typeof import("./SiftConfigPanel").buildSICommand;
let SiftRunsPane: typeof import("./SiftRunsPane").SiftRunsPane;
let resetSiftRunsForTest: typeof import("../siftRuns").resetSiftRunsForTest;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "HTMLInputElement", "HTMLSelectElement", "HTMLTextAreaElement", "Text", "DocumentFragment", "Event", "KeyboardEvent", "MouseEvent", "FocusEvent", "CustomEvent", "getComputedStyle"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ SiftConfigPanel, buildSICommand } = await import("./SiftConfigPanel"));
  ({ SiftRunsPane } = await import("./SiftRunsPane"));
  ({ resetSiftRunsForTest } = await import("../siftRuns"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = undefined;
  resetSiftRunsForTest();
  vi.clearAllMocks();
});

describe("SiftConfigPanel (SIFTU-08, SIFTU-09)", () => {
  it("builds quote-safe /si run commands with multi-word eval and easy commands (SIFTA-05, SIFTU-08)", () => {
    const cmd = buildSICommand({
      target: "script:sql/check.py",
      mode: "code",
      allowPaths: [".agents/skills/sql/scripts/check.py"],
      evalCmd: "pytest -q tests/",
      easyCmd: "ruff check .",
      scoreFormat: "auto",
      cmdTimeout: "60s",
      codingModel: "mid",
      expandModel: "mid",
      judgeModel: "frontier",
      frontierJudgeModel: "",
      maxCostUsd: 3.5,
      maxNodes: 8,
      maxComparisons: 4,
      consistencyTrials: 2,
      maxWallTime: "20m",
      useSkillRubrics: true,
    });
    expect(cmd).toContain('/si run script:sql/check.py mode code budget 3.5 nodes 8 targets 4 trials 2');
    expect(cmd).toContain('easy "ruff check ."');
    expect(cmd).toContain('eval "pytest -q tests/"');
  });

  it("hydrates from RecommendSelfImprove, gates required eval_cmd, copies /si command, and launches in background (SIFTU-08)", async () => {
    recommendMock.mockResolvedValue(
      create(RecommendSelfImproveResponseSchema, {
        target: "script:sql/check.py",
        mode: "code",
        codingModel: "mid",
        expandModel: "mid",
        judgeModel: "frontier",
        codingPriced: true,
        expandPriced: true,
        judgePriced: false,
        frontierPriced: true,
        estExpandUsd: 0.4,
        estJudgeUsd: 0.3,
        estEvalUsd: 0.5,
        estTotalUsd: 1.2,
        maxCostUsd: 5.0,
        maxNodes: 12,
        maxComparisons: 6,
        consistencyTrials: 1,
        warnings: ["Policy cap is $5.00", 'target "script:sql/check.py" requires eval_cmd to evaluate candidates'],
        presets: [
          create(SelfImprovePresetSchema, { name: "Budget", maxNodes: 6, maxComparisons: 3, consistencyTrials: 1, maxCostUsd: 2.0, estCostUsd: 0.6 }),
          create(SelfImprovePresetSchema, { name: "Balanced", maxNodes: 12, maxComparisons: 6, consistencyTrials: 1, maxCostUsd: 5.0, estCostUsd: 1.2 }),
        ],
        artifactKind: "script",
        defaultAllowPaths: [".agents/skills/sql/scripts/check.py"],
        evalSource: "eval_cmd",
        requiresEvalCmd: true,
      }),
    );
    startMock.mockImplementation(async function* () {
      yield {
        run: create(SelfImproveRunSchema, { runId: "si-cfg-1", workspace: "/ws", target: "script:sql/check.py", mode: "code", status: "running", active: true, background: true }),
        done: true,
      };
    });

    const started: string[] = [];
    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SiftConfigPanel workspace="/ws" target="script:sql/check.py" onClose={onClose} onStarted={(r) => started.push(r.runId)} />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(document.body.textContent).toContain(".agents/skills/sql/scripts/check.py"));
    expect(document.body.textContent).toContain("typically take several minutes");
    expect(document.body.textContent).toContain("Policy cap is $5.00");
    expect(document.body.textContent).toContain("Enter an Evaluation command above");
    expect(document.body.textContent).not.toContain("requires eval_cmd");
    expect(document.body.textContent).toContain("unpriced");
    expect(document.body.textContent).toContain(".agents/specs/**");

    // Start Run is disabled until required eval_cmd is filled.
    const startBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Start Run"))!;
    expect(startBtn.disabled).toBe(true);

    // Fill eval_cmd and click Copy /si Command + Start Run.
    const evalInput = document.body.querySelector<HTMLInputElement>('input[placeholder*="pytest"]')!;
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype, "value")?.set;
      setter?.call(evalInput, "pytest -q");
      evalInput.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(startBtn.disabled).toBe(false);
    expect(document.body.textContent).not.toContain("Enter an Evaluation command above");

    const copyBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Copy /si Command"))!;
    await act(async () => {
      copyBtn.click();
    });
    expect(copyTextMock).toHaveBeenCalledWith(expect.stringContaining('eval "pytest -q"'));

    await act(async () => {
      startBtn.click();
    });
    expect(startMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", target: "script:sql/check.py", evalCmd: "pytest -q", background: true }));
    expect(started).toEqual(["si-cfg-1"]);
    expect(onClose).toHaveBeenCalled();
  });

  it("switches between Code & Harnesses and Workspace (.agents/*) wizards and selects paths via the workspace tree", async () => {
    listDirMock.mockResolvedValue({
      entries: [
        { name: "pkg", path: "pkg", kind: FileKind.FOLDER },
        { name: "README.md", path: "README.md", kind: FileKind.FILE },
      ],
    });
    recommendMock.mockResolvedValue(
      create(RecommendSelfImproveResponseSchema, {
        target: "habits",
        mode: "harness",
        codingModel: "mid",
        expandModel: "mid",
        judgeModel: "frontier",
        codingPriced: true,
        expandPriced: true,
        judgePriced: true,
        frontierPriced: true,
        presets: [],
        artifactKind: "habits",
        defaultAllowPaths: [".agents/AGENTS.md"],
        evalSource: "synthesized",
        requiresEvalCmd: false,
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SiftConfigPanel workspace="/ws" target="habits" onClose={() => {}} />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(document.body.textContent).toContain("Workspace (.agents/*)"));
    expect(document.body.textContent).toContain("Code & Harnesses");
    expect(document.body.querySelector('input[placeholder*="pytest"]')).toBeNull();

    const codeBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Code & Harnesses"))!;
    await act(async () => {
      codeBtn.click();
    });

    expect(document.body.querySelector('input[placeholder*="pytest"]')).not.toBeNull();
    expect(document.body.textContent).toContain("executable coding agent harnesses");
    await vi.waitFor(() => expect(document.body.querySelector(".sift-tree-picker")).not.toBeNull());

    const pkgCheckbox = Array.from(document.body.querySelectorAll<HTMLInputElement>('.sift-tree-picker input[type="checkbox"]'))[0]!;
    await act(async () => {
      pkgCheckbox.click();
    });
    expect(document.body.textContent).toContain("pkg/**");
  });
});

describe("SiftRunsPane monitor, diff review & human-gated apply (SIFTU-10, SIFTU-11)", () => {
  it("displays active/past runs, highlights Best Accuracy vs Judge #1, stops runs, deletes runs, and applies with confirmation + reloadAgentFiles", async () => {
    const run = create(SelfImproveRunSchema, {
      runId: "si-run-7",
      workspace: "/ws",
      target: "skill:sql",
      mode: "harness",
      status: "running",
      active: true,
      background: true,
      bestNodeId: 2,
      judgeBestId: 1,
      nodes: [
        create(SelfImproveNodeSchema, { id: 1, parentId: 0, branch: "sift/n1", summary: "Judge preferred", changedFiles: [".agents/skills/sql/SKILL.md"], btScore: 1.4, btRank: 1, accuracy: 0.85, visits: 4, failedGate: false }),
        create(SelfImproveNodeSchema, { id: 2, parentId: 1, branch: "sift/n2", summary: "Highest accuracy", changedFiles: [".agents/skills/sql/SKILL.md"], btScore: 1.1, btRank: 2, accuracy: 0.95, rawAccuracies: [0.9, 1.0], visits: 3, failedGate: false }),
      ],
      cost: create(SelfImproveCostSchema, { totalUsd: 1.8, maxCostUsd: 5.0, expandUsd: 0.8, judgeUsd: 0.5, evalUsd: 0.5, expandCalls: 3, judgeCalls: 4, evalCalls: 2 }),
      progress: create(SelfImproveEventSchema, { phase: "evaluating", activeNodes: 1, elapsedSeconds: 75, latestNodeSummary: "Evaluating node #2" }),
    });
    listRunsMock.mockResolvedValue({ runs: [run] });
    watchRunMock.mockImplementation(async function* () {
      yield { run, done: false };
    });
    stopRunMock.mockResolvedValue({ run: create(SelfImproveRunSchema, { ...run, status: "stopped", active: false }) });
    deleteRunMock.mockResolvedValue({ stopped: true });
    diffMock.mockResolvedValue({
      runId: "si-run-7",
      nodeId: 2,
      branch: "sift/n2",
      summary: "Highest accuracy",
      changedFiles: [".agents/skills/sql/SKILL.md"],
      diff: "diff --git a/.agents/skills/sql/SKILL.md b/.agents/skills/sql/SKILL.md\n--- a/.agents/skills/sql/SKILL.md\n+++ b/.agents/skills/sql/SKILL.md\n@@ -1 +1,2 @@\n # SQL\n+- Always use named CTEs.\n",
    });
    applyMock.mockResolvedValue({ runId: "si-run-7", nodeId: 2, changedFiles: [".agents/skills/sql/SKILL.md"] });
    reloadMock.mockResolvedValue({ agents: 1, skills: 1, problems: [] });

    const onApplied = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SiftRunsPane workspace="/ws" initialRunId="si-run-7" onApplied={onApplied} />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host?.textContent).toContain("Best Accuracy"));
    expect(host.textContent).toContain("typically take several minutes");
    expect(host.textContent).toContain("Judge #1");
    expect(host.textContent).toContain("95.0% (2x)");
    expect(host.textContent).toContain("Always use named CTEs.");

    // Stop active run.
    const stopBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.trim() === "Stop")!;
    await act(async () => {
      stopBtn.click();
    });
    expect(stopRunMock).toHaveBeenCalledWith({ workspace: "/ws", runId: "si-run-7" });

    // Apply Node requires explicit confirmation dialog before calling ApplySelfImproveNode + reloadAgentFiles.
    const applyBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Apply Node #2"))!;
    act(() => applyBtn.click());
    expect(applyMock).not.toHaveBeenCalled();

    const confirmBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Apply changes"))!;
    await act(async () => {
      confirmBtn.click();
    });
    expect(applyMock).toHaveBeenCalledWith({ workspace: "/ws", runId: "si-run-7", nodeId: 2 });
    expect(reloadMock).toHaveBeenCalledWith({ workspace: "/ws" });
    expect(onApplied).toHaveBeenCalled();

    // Delete run via confirmation dialog (listRunsMock returned active run after refresh, so it confirms Stop & delete with force=true).
    const deleteBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Delete run"]')!;
    act(() => deleteBtn.click());
    expect(deleteRunMock).not.toHaveBeenCalled();
    const confirmDeleteBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Stop & delete"))!;
    await act(async () => {
      confirmDeleteBtn.click();
    });
    expect(deleteRunMock).toHaveBeenCalledWith({ workspace: "/ws", runId: "si-run-7", force: true });
  });
});
