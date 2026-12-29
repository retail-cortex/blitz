/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Proves SKEV-04, SKEV-05, SKEV-06, SKEV-07, SKEV-08, and SIFTU-09:
// - SkillsPane renders eval/scenario coverage badges, Evals / Draft evals actions, and Self-Improve trigger.
// - SkillScenarios provides Draft scenarios via DraftSkillScenarios and post-run Refine + SIFT CTA.
// - EvalsPane lists uncovered skills, filters by agent/skill, toggles DraftCases to Skill, and offers post-run skill refinement + SIFT CTA.

import { create } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SnackbarProvider } from "@blitz/webui";
import {
  EvalCaseSchema,
  EvalFileSchema,
  EvalResultSchema,
  EvalRunSchema,
  SkillFileSchema,
  SkillInfoSchema,
  SkillScenarioSchema,
  SkillSpecSchema,
} from "../gen/blitz/v1/workspace_pb";

const listSkillsMock = vi.fn();
const getSkillFileMock = vi.fn();
const listToolsMock = vi.fn<(...a: unknown[]) => Promise<{ tools: unknown[] }>>(async () => ({ tools: [] }));
const listAgentsMock = vi.fn<(...a: unknown[]) => Promise<{ agents: Array<{ name: string }> }>>(async () => ({ agents: [{ name: "coder" }] }));
const listAgentFilesMock = vi.fn<(...a: unknown[]) => Promise<{ files: unknown[] }>>(async () => ({ files: [] }));
const listEvalsMock = vi.fn();
const listEvalRunsMock = vi.fn<(...a: unknown[]) => Promise<{ runs: unknown[] }>>(async () => ({ runs: [] }));
const draftEvalCasesMock = vi.fn();
const listSkillScenariosMock = vi.fn();
const draftSkillScenariosMock = vi.fn();
const saveSkillScenarioMock = vi.fn();
const runEvalMock = vi.fn();

vi.mock("../api", () => ({
  workspaces: {
    listSkills: (...a: unknown[]) => listSkillsMock(...a),
    getSkillFile: (...a: unknown[]) => getSkillFileMock(...a),
    listTools: (...a: unknown[]) => listToolsMock(...a),
    listAgents: (...a: unknown[]) => listAgentsMock(...a),
    listAgentFiles: (...a: unknown[]) => listAgentFilesMock(...a),
    listEvals: (...a: unknown[]) => listEvalsMock(...a),
    listEvalRuns: (...a: unknown[]) => listEvalRunsMock(...a),
    draftEvalCases: (...a: unknown[]) => draftEvalCasesMock(...a),
    listSkillScenarios: (...a: unknown[]) => listSkillScenariosMock(...a),
    draftSkillScenarios: (...a: unknown[]) => draftSkillScenariosMock(...a),
    saveSkillScenario: (...a: unknown[]) => saveSkillScenarioMock(...a),
    runEval: (...a: unknown[]) => runEvalMock(...a),
    saveSkill: vi.fn(async () => ({ problems: [] })),
    draftManifest: vi.fn(async () => ({ text: "improved", changes: ["better triggers"] })),
  },
  config: {},
  sessions: {},
  files: {},
  workers: {},
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let SkillsPane: typeof import("./SkillsPane").SkillsPane;
let SkillScenarios: typeof import("./SkillScenarios").SkillScenarios;
let EvalsPane: typeof import("./EvalsPane").EvalsPane;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "HTMLInputElement", "HTMLSelectElement", "HTMLTextAreaElement", "Text", "DocumentFragment", "Event", "KeyboardEvent", "MouseEvent", "FocusEvent", "CustomEvent", "getComputedStyle"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ SkillsPane } = await import("./SkillsPane"));
  ({ SkillScenarios } = await import("./SkillScenarios"));
  ({ EvalsPane } = await import("./EvalsPane"));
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
  vi.clearAllMocks();
});

function makeSkillInfo(name: string, desc: string, scenarios = 0) {
  return create(SkillInfoSchema, { name, description: desc, project: true, scenarios });
}

function makeSkillSpec(name: string, desc: string, instructions: string) {
  return create(SkillSpecSchema, { name, description: desc, instructions });
}

function makeScenario(name: string, desc: string, prompt: string, executes: boolean, outcome: string) {
  return create(SkillScenarioSchema, { name, description: desc, prompt, executes, threshold: 0.8, outcome });
}

describe("Skill Evals Parity (SKEV-04..SKEV-08, SIFTU-09)", () => {
  it("SkillsPane shows eval/scenario coverage badges, Evals/Draft actions, and Self-Improve trigger (SKEV-04, SIFTU-09)", async () => {
    const skills = [makeSkillInfo("sql", "Write SQL"), makeSkillInfo("tone", "Keep tone")];
    listSkillsMock.mockResolvedValue({ skills });
    listEvalsMock.mockResolvedValue({
      evals: [create(EvalFileSchema, { name: "sql-eval", path: ".agents/evals/sql-eval.md", skills: ["sql"] })],
    });
    getSkillFileMock.mockResolvedValue({
      file: create(SkillFileSchema, {
        path: ".agents/skills/sql/SKILL.md",
        hash: "h1",
        editable: true,
        skill: skills[0],
        spec: makeSkillSpec("sql", "Write SQL", "Use CTEs."),
      }),
    });

    const openedEvals: string[] = [];
    const openedSift: string[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SkillsPane workspace="/ws" onEvals={(s) => openedEvals.push(s)} onSelfImprove={(t) => openedSift.push(t)} />
        </SnackbarProvider>,
      );
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("1 eval"));
    expect(host.textContent).toContain("Draft evals");

    // Click coverage action on uncovered skill "tone".
    const draftBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Draft evals"))!;
    act(() => draftBtn.click());
    expect(openedEvals).toEqual(["tone"]);

    // Open skill detail and verify header Evals + Self-Improve actions.
    const sqlRow = Array.from(host.querySelectorAll<HTMLButtonElement>("button.row-open")).find((b) => b.textContent?.includes("sql"))!;
    await act(async () => {
      sqlRow.click();
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("Open evals"));
    const siftBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Self-Improve"))!;
    act(() => siftBtn.click());
    expect(openedSift).toEqual(["skill:sql"]);
  });

  it("SkillScenarios drafts scenarios via DraftSkillScenarios and surfaces Refine + SIFT on failed runs (SKEV-06, SKEV-07)", async () => {
    const skillInfo = makeSkillInfo("sql", "Write SQL", 1);
    const skillFile = create(SkillFileSchema, {
      path: ".agents/skills/sql/SKILL.md",
      hash: "h1",
      editable: true,
      skill: skillInfo,
      spec: makeSkillSpec("sql", "Write SQL", "Use CTEs."),
    });
    listSkillScenariosMock.mockResolvedValue({
      scenarios: [makeScenario("basic", "", "List orders", true, "SELECT")],
    });
    draftSkillScenariosMock.mockResolvedValue({
      scenarios: [makeScenario("neg-trigger", "Ignores greeting", "Hello", false, "Direct reply")],
      problem: "",
    });
    saveSkillScenarioMock.mockResolvedValue({ scenario: create(SkillScenarioSchema, { name: "neg-trigger" }), problems: [] });
    runEvalMock.mockImplementation(async function* () {
      const res = create(EvalResultSchema, { case: "basic", agent: "coder", status: "fail", prompt: "List orders", expected: "SELECT", output: "wrong", skillsUsed: ["sql"] });
      yield { event: { case: "result", value: res } };
      yield { event: { case: "finished", value: create(EvalRunSchema, { id: "r1", status: "failed", results: [res] }) } };
    });

    const siftTargets: string[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SkillScenarios workspace="/ws" file={skillFile} agents={["coder"]} changed={false} onChanged={vi.fn()} onSelfImprove={(t) => siftTargets.push(t)} />
        </SnackbarProvider>,
      );
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("Draft scenarios"));

    // Click Draft scenarios, draft, and save selected.
    const draftTrigger = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Draft scenarios"))!;
    act(() => draftTrigger.click());
    const draftGo = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Draft scenarios"))!;
    await act(async () => {
      draftGo.click();
    });
    await vi.waitFor(() => expect(document.body.textContent).toContain("neg-trigger"));
    expect(draftSkillScenariosMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", skill: "sql" }));

    const saveSel = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.includes("Save selected"))!;
    await act(async () => {
      saveSel.click();
    });
    expect(saveSkillScenarioMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", skill: "sql", scenario: expect.objectContaining({ name: "neg-trigger", executes: false }) }));

    // Run all scenarios and verify post-run Refine + Self-Improve with SIFT CTA appear.
    const runAllBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Run all"))!;
    await act(async () => {
      runAllBtn.click();
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("Refine sql instructions"));
    expect(host.textContent).toContain("Self-Improve with SIFT");
    const siftBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Self-Improve with SIFT"))!;
    act(() => siftBtn.click());
    expect(siftTargets).toEqual(["skill:sql"]);
  });

  it("EvalsPane lists uncovered skills, filters by skill, drafts for skill, and offers post-run skill Refine + SIFT (SKEV-05, SKEV-07, SIFTU-09)", async () => {
    const evals = [
      create(EvalFileSchema, { name: "agent-only", path: ".agents/evals/agent-only.md", agents: ["coder"], skills: [] }),
      create(EvalFileSchema, {
        name: "sql-eval",
        path: ".agents/evals/sql-eval.md",
        agents: ["coder"],
        skills: ["sql"],
        cases: [create(EvalCaseSchema, { id: "c1", prompt: "p", output: "o", type: "exact", scope: "fail" })],
      }),
    ];
    listEvalsMock.mockResolvedValue({ evals });
    listSkillsMock.mockResolvedValue({
      skills: [makeSkillInfo("sql", "SQL"), makeSkillInfo("uncovered-skill", "Uncovered")],
    });
    draftEvalCasesMock.mockResolvedValue({
      cases: [create(EvalCaseSchema, { id: "sk-1", prompt: "test skill", output: "ok", type: "near", threshold: 0.8, scope: "fail" })],
      problem: "",
    });
    listEvalRunsMock.mockResolvedValue({
      runs: [
        create(EvalRunSchema, {
          id: "run-fail",
          status: "failed",
          results: [create(EvalResultSchema, { case: "c1", agent: "coder", status: "fail", prompt: "p", expected: "o", output: "bad", skillsUsed: ["sql"] })],
        }),
      ],
    });
    getSkillFileMock.mockResolvedValue({
      file: create(SkillFileSchema, {
        path: ".agents/skills/sql/SKILL.md",
        hash: "h2",
        editable: true,
        spec: makeSkillSpec("sql", "SQL", "Use CTEs"),
      }),
    });

    const siftTargets: string[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <EvalsPane workspace="/ws" onSelfImprove={(t) => siftTargets.push(t)} />
        </SnackbarProvider>,
      );
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("Skills without evals or scenarios"));
    expect(host.textContent).toContain("uncovered-skill");

    // Filter evals by Skill.
    const skillFilterBtn = Array.from(host.querySelectorAll<HTMLButtonElement>(".eval-filters button")).find((b) => b.textContent?.trim() === "Skill")!;
    act(() => skillFilterBtn.click());
    expect(host.textContent).toContain("sql-eval");
    expect(host.textContent).not.toContain("agent-only");

    // Click Draft evals for uncovered-skill and verify DraftEvalCasesRequest.skill is sent.
    const draftSkillBtn = Array.from(host.querySelectorAll<HTMLButtonElement>(".rule-section button")).find((b) => b.textContent?.includes("Draft evals"))!;
    act(() => draftSkillBtn.click());
    const goBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".dialog button")).find((b) => b.textContent?.trim() === "Draft")!;
    await act(async () => {
      goBtn.click();
    });
    expect(draftEvalCasesMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", agent: "", skill: "uncovered-skill" }));

    // Re-render and open sql-eval to verify eval:<name> SIFT button + post-run Refine skill & SIFT CTA.
    act(() => {
      root!.render(
        <SnackbarProvider>
          <EvalsPane key="eval-runs-check" workspace="/ws" forSkill="sql" onSelfImprove={(t) => siftTargets.push(t)} />
        </SnackbarProvider>,
      );
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("Self-Improve eval"));
    const evalSiftBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Self-Improve eval"))!;
    act(() => evalSiftBtn.click());
    expect(siftTargets).toContain("eval:sql-eval");

    // Switch to Runs tab and expand failed run to verify Refine skill + SIFT skill CTA.
    const runsTab = Array.from(host.querySelectorAll<HTMLButtonElement>('[role="tab"]')).find((b) => b.textContent?.includes("Runs"))!;
    await act(async () => {
      runsTab.click();
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("run-fail"));
    const pastRunBtn = Array.from(host.querySelectorAll<HTMLButtonElement>(".eval-runs button.row-open"))[0]!;
    await act(async () => {
      pastRunBtn.click();
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("Refine sql skill"));
    expect(host.textContent).toContain("Self-Improve sql with SIFT");
    const skillSiftBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Self-Improve sql with SIFT"))!;
    act(() => skillSiftBtn.click());
    expect(siftTargets).toContain("skill:sql");
  });

  it("SkillsPane renders non-blocking ignoredFrontmatter banner in General tab without blocking save (SK-10a, SK-100)", async () => {
    const lenientInfo = create(SkillInfoSchema, {
      ...makeSkillInfo("vendor-skill", "Imported skill"),
      ignoredFrontmatter: ["context", "model"],
    });
    listSkillsMock.mockResolvedValue({ skills: [lenientInfo] });
    listEvalsMock.mockResolvedValue({ evals: [] });
    getSkillFileMock.mockResolvedValue({
      file: create(SkillFileSchema, {
        path: ".agents/skills/vendor-skill/SKILL.md",
        hash: "h-lenient",
        editable: true,
        skill: lenientInfo,
        spec: makeSkillSpec("vendor-skill", "Imported skill", "Follow steps."),
      }),
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SkillsPane workspace="/ws" />
        </SnackbarProvider>,
      );
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("vendor-skill"));

    const row = Array.from(host.querySelectorAll<HTMLButtonElement>("button.row-open")).find((b) => b.textContent?.includes("vendor-skill"))!;
    await act(async () => {
      row.click();
    });
    await vi.waitFor(() => expect(host?.querySelector('[role="note"]')?.textContent).toContain("context, model"));

    // Form remains editable (not blocked by an error screen).
    const descInput = Array.from(host.querySelectorAll<HTMLInputElement>("input")).find((i) => i.value === "Imported skill");
    expect(descInput).toBeDefined();
  });
});
