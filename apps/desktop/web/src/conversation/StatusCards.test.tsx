/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Proves SIFTU-04, SIFTU-05, and SIFTU-06:
// - selfImproveDue renders as a transient SelfImproveCard (never persisted in LLM message history).
// - SelfImproveCard supports Configure & Run, Run Now (background), and Mute Nudges.
// - StatusBar SiftStatusItem renders active SIFT pill and navigates to Studio › Self-Improve.

import { create } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SnackbarProvider } from "@blitz/webui";
import { MessageSchema } from "../gen/blitz/v1/session_pb";
import { SelfImproveDueSchema, TaskSchema, TurnEventSchema } from "../gen/blitz/v1/turn_pb";
import { SelfImproveCostSchema, SelfImproveNodeSchema, SelfImproveRunSchema } from "../gen/blitz/v1/workspace_pb";
import type { TaskTime } from "../taskTimes";

const startSelfImproveMock = vi.fn();
const listSelfImproveRunsMock = vi.fn();
const watchSelfImproveRunMock = vi.fn();
const getSessionSelfImproveMock = vi.fn();
const setSessionSelfImproveMock = vi.fn();

vi.mock("../api", () => ({
  sessions: {
    getSessionSelfImprove: (...args: unknown[]) => getSessionSelfImproveMock(...args),
    setSessionSelfImprove: (...args: unknown[]) => setSessionSelfImproveMock(...args),
  },
  workers: {
    listWorkers: vi.fn(async () => ({ workers: [] })),
    enableWorker: vi.fn(),
  },
  workspaces: {
    startSelfImprove: (...args: unknown[]) => startSelfImproveMock(...args),
    listSelfImproveRuns: (...args: unknown[]) => listSelfImproveRunsMock(...args),
    watchSelfImproveRun: (...args: unknown[]) => watchSelfImproveRunMock(...args),
    stopSelfImprove: vi.fn(),
    snoozeReflection: vi.fn(),
    getTask: vi.fn(),
    stopTask: vi.fn(),
  },
  config: {},
  files: {},
  serviceLost: vi.fn(),
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let SelfImproveCard: typeof import("./StatusCards").SelfImproveCard;
let TaskList: typeof import("./StatusCards").TaskList;
let SiftStatusItem: typeof import("../StatusBar").SiftStatusItem;
let applyEvent: typeof import("../turns").applyEvent;
let fromMessages: typeof import("../turns").fromMessages;
let openSiftConfigEvent: typeof import("../events").openSiftConfigEvent;
let viewEvent: typeof import("../events").viewEvent;
let resetSiftRunsForTest: typeof import("../siftRuns").resetSiftRunsForTest;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "Text", "DocumentFragment", "Event", "MouseEvent", "FocusEvent", "CustomEvent", "getComputedStyle"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ SelfImproveCard, TaskList } = await import("./StatusCards"));
  ({ SiftStatusItem } = await import("../StatusBar"));
  ({ applyEvent, fromMessages } = await import("../turns"));
  ({ openSiftConfigEvent, viewEvent } = await import("../events"));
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

describe("SelfImproveCard & SIFT chat isolation (SIFTU-04, SIFTU-05)", () => {
  it("reduces selfImproveDue into a structured selfImprove entry and never hydrates it from persisted messages (SIFTU-04, SIFTU-05)", () => {
    const ev = create(TurnEventSchema, {
      kind: {
        case: "selfImproveDue",
        value: create(SelfImproveDueSchema, {
          target: "skill:sql",
          reason: "Repeated SQL formatting errors",
          patterns: 3,
          codingModel: "mid",
          expandModel: "mid",
          judgeModel: "frontier",
          estCostUsd: 1.4,
          maxCostUsd: 5.0,
          command: "/si run skill:sql",
        }),
      },
    });
    const entries = applyEvent([], ev);
    expect(entries).toHaveLength(1);
    expect(entries[0]).toMatchObject({
      kind: "selfImprove",
      target: "skill:sql",
      reason: "Repeated SQL formatting errors",
      patterns: 3,
      estCostUsd: 1.4,
      maxCostUsd: 5.0,
    });
    // Saved LLM transcript messages never produce selfImprove entries.
    const fromSaved = fromMessages([create(MessageSchema, { role: "user", text: "hi" })]);
    expect(fromSaved.some((e) => e.kind === "selfImprove")).toBe(false);
  });

  it("handles Configure & Run, Run Now (background), and Mute Nudges actions (SIFTU-05)", async () => {
    const due = {
      kind: "selfImprove" as const,
      target: "skill:sql",
      reason: "Repeated tool retries",
      patterns: 4,
      codingModel: "mid",
      expandModel: "mid",
      judgeModel: "frontier",
      estCostUsd: 1.15,
      maxCostUsd: 5.0,
      command: "/si run skill:sql",
    };

    const configEvents: CustomEvent[] = [];
    const onCfg = (e: Event) => configEvents.push(e as CustomEvent);
    window.addEventListener(openSiftConfigEvent, onCfg);

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <SelfImproveCard dir="/ws" sessionId="s1" due={due} />
        </SnackbarProvider>,
      );
    });

    expect(host.textContent).toContain("skill:sql");
    expect(host.textContent).toContain("Repeated tool retries");
    expect(host.textContent).toContain("4 patterns");
    expect(host.textContent).toContain("$1.15");
    expect(host.textContent).toContain("$5.00");

    // 1. Configure & Run dispatches openSiftConfigEvent.
    const cfgBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Configure & Run"))!;
    act(() => cfgBtn.click());
    expect(configEvents).toHaveLength(1);
    expect(configEvents[0].detail).toEqual({ dir: "/ws", sessionId: "s1", target: "skill:sql" });
    window.removeEventListener(openSiftConfigEvent, onCfg);

    // 2. Run Now starts in background.
    startSelfImproveMock.mockImplementation(async function* () {
      yield {
        run: create(SelfImproveRunSchema, { runId: "si-now", workspace: "/ws", target: "skill:sql", status: "running", active: true, background: true }),
        done: true,
      };
    });
    const runBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Run Now"))!;
    await act(async () => {
      runBtn.click();
    });
    expect(startSelfImproveMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", sessionId: "s1", target: "skill:sql", background: true }));

    // 3. Mount a fresh card (new key) and test Mute Nudges.
    getSessionSelfImproveMock.mockResolvedValue({ settings: { enabled: true, nudge: true } });
    setSessionSelfImproveMock.mockResolvedValue({ settings: { enabled: true, nudge: false } });
    act(() => {
      root!.render(
        <SnackbarProvider>
          <SelfImproveCard key="mute-test" dir="/ws" sessionId="s1" due={{ ...due, target: "habits" }} />
        </SnackbarProvider>,
      );
    });
    const muteBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Mute Nudges"))!;
    await act(async () => {
      muteBtn.click();
    });
    expect(setSessionSelfImproveMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", sessionId: "s1", settings: expect.objectContaining({ nudge: false }) }));
  });
});

describe("StatusBar SiftStatusItem pill (SIFTU-06)", () => {
  it("shows active SIFT run target, node progress, and spend/cap, and opens Studio › Self-Improve on click", async () => {
    const activeRun = create(SelfImproveRunSchema, {
      runId: "si-pill-1",
      workspace: "/ws",
      target: "agent:architect",
      status: "running",
      active: true,
      background: true,
      nodes: [
        create(SelfImproveNodeSchema, { id: 0 }),
        create(SelfImproveNodeSchema, { id: 1 }),
        create(SelfImproveNodeSchema, { id: 2 }),
      ],
      settings: { maxNodes: 10, maxCostUsd: 4.5 },
      cost: create(SelfImproveCostSchema, { totalUsd: 1.25, maxCostUsd: 4.5 }),
    });
    listSelfImproveRunsMock.mockResolvedValue({ runs: [activeRun] });
    watchSelfImproveRunMock.mockImplementation(async function* () {
      yield { run: activeRun, done: false };
    });

    const viewEvents: CustomEvent[] = [];
    const onView = (e: Event) => viewEvents.push(e as CustomEvent);
    window.addEventListener(viewEvent, onView);

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(<SiftStatusItem dir="/ws" />);
    });
    await vi.waitFor(() => expect(host?.textContent).toContain("agent:architect"));
    expect(host.textContent).toContain("3/10");
    expect(host.textContent).toContain("$1.25/$4.50");

    const pill = host.querySelector<HTMLButtonElement>("button.sb-sift")!;
    act(() => pill.click());
    expect(viewEvents).toHaveLength(1);
    expect(viewEvents[0].detail).toEqual({ dir: "/ws", view: "studio", studio: "sift", run: "si-pill-1" });
    window.removeEventListener(viewEvent, onView);
  });
});

describe("TaskList controlled times (DSK-76)", () => {
  it("keeps elapsed timers when TaskList unmounts and remounts across session switches", () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(40_000);
      const tasks = [
        create(TaskSchema, { content: "Create proto", status: "done" }),
        create(TaskSchema, { content: "Wire client", status: "in_progress" }),
      ];
      const times = new Map<string, TaskTime>([
        ["Create proto", { start: 1_000, end: 11_000 }],
        ["Wire client", { start: 11_000 }],
      ]);

      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() => {
        root!.render(<TaskList tasks={tasks} times={times} />);
      });
      expect(host.textContent).toContain("0:10");
      expect(host.textContent).toContain("0:29");

      // Unmount (simulate switching to a session with no tasks), advance time, then remount.
      act(() => {
        root!.render(<div />);
      });
      vi.setSystemTime(45_000);
      act(() => {
        root!.render(<TaskList tasks={tasks} times={times} />);
      });
      expect(host.textContent).toContain("0:10");
      expect(host.textContent).toContain("0:34");
    } finally {
      vi.useRealTimers();
    }
  });
});
