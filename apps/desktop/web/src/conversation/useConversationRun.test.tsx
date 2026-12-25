/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-07, DSK-110, DSK-111, DSK-112
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act, useRef, useState } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "../api";
import { RunTurnResponseSchema, SessionInfoSchema, SessionService, type RunTurnResponse, type SessionInfo } from "../gen/blitz/v1/session_pb";
import { ApprovalRequestSchema, TaskSchema, TasksSchema, TextSchema, ToolCallSchema, TurnEventSchema, TurnFinishedSchema, UsageSchema, type Task, type Usage } from "../gen/blitz/v1/turn_pb";
import { PullOutcome, WorkspaceService } from "../gen/blitz/v1/workspace_pb";
import { usageUpdatedEvent, type UsageUpdatedDetail } from "../events";
import type { TaskTime } from "../taskTimes";
import type { Entry } from "../turns";
import type { Pending } from "../waits";
import { summarizeRuns, type SessionRunState } from "./useConversationRun";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let useConversationRun: typeof import("./useConversationRun").useConversationRun;
let useSessionOps: typeof import("./useSessionOps").useSessionOps;
let createRoot: typeof import("react-dom/client").createRoot;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "Event", "CustomEvent"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ useConversationRun } = await import("./useConversationRun"));
  ({ useSessionOps } = await import("./useSessionOps"));
  ({ createRoot } = await import("react-dom/client"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(async () => {
  await act(async () => {
    root?.unmount();
    await new Promise<void>((r) => setTimeout(r, 10));
  });
  host?.remove();
  root = host = undefined;
});

function makeSession(id: string, worktree = "", worktreePath = "", worktreeBranch = ""): SessionInfo {
  return create(SessionInfoSchema, {
    id,
    workspace: worktreePath || "/repo",
    worktree,
    worktreePath,
    worktreeBranch,
  });
}

/** Controllable turn event channel simulating blitzd's liveTurn (turn_id + after_seq). */
class LiveTurnChannel {
  readonly events: RunTurnResponse[] = [];
  private waiters: (() => void)[] = [];
  private closed = false;

  push(ev: RunTurnResponse["event"]) {
    const seq = BigInt(this.events.length + 1);
    this.events.push(create(RunTurnResponseSchema, { event: ev, seq }));
    const ws = this.waiters.splice(0);
    for (const w of ws) w();
  }

  finish(output = "done") {
    this.push(create(TurnEventSchema, { kind: { case: "finished", value: create(TurnFinishedSchema, { output }) } }));
    this.closed = true;
  }

  async *watch(afterSeq: bigint, signal?: AbortSignal): AsyncGenerator<RunTurnResponse> {
    let idx = Number(afterSeq);
    while (true) {
      while (idx < this.events.length) {
        const res = this.events[idx++];
        yield res;
        if (res.event?.kind.case === "finished") return;
      }
      if (this.closed || signal?.aborted) return;
      await new Promise<void>((resolve) => {
        const done = () => {
          signal?.removeEventListener("abort", onAbort);
          resolve();
        };
        const onAbort = () => {
          this.waiters = this.waiters.filter((w) => w !== done);
          resolve();
        };
        this.waiters.push(done);
        signal?.addEventListener("abort", onAbort, { once: true });
      });
      if (signal?.aborted) return;
    }
  }
}

describe("summarizeRuns (DESK-07, DSK-111)", () => {
  const mkState = (sessionId: string, running: boolean, waiting: boolean): SessionRunState => ({
    sessionId,
    session: makeSession(sessionId),
    workspace: "/repo",
    turnId: "t-1",
    afterSeq: 0n,
    following: "",
    running,
    started: 0,
    entries: [],
    tasks: [],
    taskTimes: new Map(),
    waits: waiting ? [{ kind: "approval", req: create(ApprovalRequestSchema, { requestId: "r1", tool: "shell" }) }] : [],
    turnUsage: "",
    error: "",
    late: [],
    abort: null,
    finished: Promise.resolve(),
  });

  it.each([
    ["empty map", [], false, false, [], []],
    ["one running session", [mkState("s1", true, false)], true, false, ["s1"], []],
    ["parallel running + background waiting", [mkState("s1", true, false), mkState("s2", true, true)], true, true, ["s1", "s2"], ["s2"]],
    ["idle completed session", [mkState("s1", false, false)], false, false, [], []],
  ])("%s", (_name, states, wantRunning, wantWaiting, wantRunningIds, wantWaitingIds) => {
    const map = new Map(states.map((s) => [s.sessionId, s]));
    const got = summarizeRuns(map);
    expect(got.running).toBe(wantRunning);
    expect(got.waiting).toBe(wantWaiting);
    expect([...got.runningSessions]).toEqual(wantRunningIds);
    expect([...got.waitingSessions]).toEqual(wantWaitingIds);
  });
});

describe("useConversationRun per-session streaming & liveTurn resumption (DESK-07, DSK-111)", () => {
  it("runs two parallel sessions across main and worktree, tracks workspace activity, and re-attaches via turn_id + after_seq", async () => {
    const channels = new Map<string, LiveTurnChannel>();
    const runTurnCalls: { workspace: string; sessionId: string; turnId: string; afterSeq: bigint }[] = [];
    const stoppedTurns: { workspace: string; turnId: string }[] = [];

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          runTurn: (req, ctx) => {
            runTurnCalls.push({ workspace: req.workspace, sessionId: req.sessionId, turnId: req.turnId, afterSeq: req.afterSeq });
            let ch = channels.get(req.turnId);
            if (!ch) {
              ch = new LiveTurnChannel();
              channels.set(req.turnId, ch);
            }
            return ch.watch(req.afterSeq, ctx.signal);
          },
          stopTurn: (req) => {
            stoppedTurns.push({ workspace: req.workspace, turnId: req.turnId });
            channels.get(req.turnId)?.finish("stopped");
            return {};
          },
          getActiveSession: ({ workspace }) => ({
            session: makeSession(workspace.includes("wt-1") ? "wt-sess" : "main-sess", workspace.includes("wt-1") ? "wt-1" : "", workspace.includes("wt-1") ? workspace : ""),
          }),
        });
      }),
    );

    const mainSess = makeSession("main-sess");
    const wtSess = makeSession("wt-sess", "wt-1", "/repo/.blitz/worktrees/wt-1", "blitz/wt-1");
    let registeredStop: (() => Promise<void>) | null = null;

    type HarnessApi = {
      session: SessionInfo;
      entries: Entry[];
      running: boolean;
      waits: Pending[];
      hook: ReturnType<typeof useConversationRun>;
      switchTo: (next: SessionInfo) => void;
    };
    const api: { cur?: HarnessApi } = {};

    function Harness() {
      const [session, setSession] = useState<SessionInfo>(mainSess);
      const [entries, setEntries] = useState<Entry[]>([]);
      const entriesRef = useRef(entries);
      entriesRef.current = entries;
      const [, setTasks] = useState<Task[]>([]);
      const [running, setRunning] = useState(false);
      const [waits, setWaits] = useState<Pending[]>([]);
      const [, setTurnUsage] = useState("");
      const [, setTotal] = useState<Usage | undefined>();
      const [, setError] = useState("");
      const stick = useRef(true);

      const hook = useConversationRun({
        dir: "/repo",
        name: "repo",
        session,
        entriesRef,
        running,
        setRunning,
        setEntries,
        setTasks,
        setWaits,
        setTurnUsage,
        setTotal,
        setError,
        refreshList: async () => {},
        refreshTotal: async () => {},
        fail: () => {},
        onSettingsChanged: () => {},
        tell: () => {},
        snack: () => {},
        stick,
        registerStop: (_d, fn) => {
          registeredStop = fn;
        },
      });

      api.cur = {
        session,
        entries,
        running,
        waits,
        hook,
        switchTo: (next: SessionInfo) => {
          setSession(next);
          if (!hook.syncSession(next.id)) {
            setEntries([]);
          }
        },
      };
      return null;
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness />));

    // 1. Start turn in main session.
    let mainRunPromise!: Promise<void>;
    act(() => {
      mainRunPromise = api.cur!.hook.run("work on main");
    });
    await vi.waitFor(() => expect(runTurnCalls).toHaveLength(1));
    const mainTurnId = runTurnCalls[0].turnId;
    expect(runTurnCalls[0]).toMatchObject({ workspace: "/repo", sessionId: "main-sess", afterSeq: 0n });

    // Stream first chunk on main session.
    await act(async () => {
      channels.get(mainTurnId)!.push(create(TurnEventSchema, { kind: { case: "text", value: create(TextSchema, { text: "Main part 1. ", partial: true }) } }));
    });
    await vi.waitFor(() => expect(api.cur!.entries.some((e) => e.kind === "model" && e.text.includes("Main part 1."))).toBe(true));

    // 2. Switch to worktree session while main is still running!
    act(() => api.cur!.switchTo(wtSess));
    expect(api.cur!.running).toBe(false);
    expect(api.cur!.hook.workspaceRunning).toBe(true);
    expect([...api.cur!.hook.runningSessions]).toEqual(["main-sess"]);

    // 3. Start a parallel turn in the worktree session!
    let wtRunPromise!: Promise<void>;
    act(() => {
      wtRunPromise = api.cur!.hook.run("work on wt");
    });
    await vi.waitFor(() => expect(runTurnCalls).toHaveLength(2));
    const wtTurnId = runTurnCalls[1].turnId;
    expect(runTurnCalls[1]).toMatchObject({ workspace: "/repo/.blitz/worktrees/wt-1", sessionId: "wt-sess", afterSeq: 0n });
    expect(api.cur!.hook.runningSessions).toEqual(new Set(["main-sess", "wt-sess"]));

    // Emit an approval request on background main session while viewing worktree session.
    const cmdDetail = "go test";
    await act(async () => {
      channels.get(mainTurnId)!.push(
        create(TurnEventSchema, {
          kind: { case: "approvalRequest", value: create(ApprovalRequestSchema, { requestId: "req-main", tool: "shell", detail: cmdDetail }) },
        }),
      );
    });
    await vi.waitFor(() => expect(api.cur!.hook.workspaceWaiting).toBe(true));
    expect(api.cur!.hook.firstWaitingSession()).toBe("main-sess");

    // 4. Simulate detaching main's local stream and switching back -> re-attaches with turn_id + after_seq!
    act(() => api.cur!.hook.detach("main-sess"));
    await vi.waitFor(() => expect(api.cur!.hook.runsRef.current.get("main-sess")?.abort).toBeNull());
    // Emit another chunk on main while detached.
    channels.get(mainTurnId)!.push(create(TurnEventSchema, { kind: { case: "text", value: create(TextSchema, { text: "Main part 2.", partial: true }) } }));

    // Switching back to main-sess re-attaches via turn_id + after_seq === 2n!
    act(() => api.cur!.switchTo(mainSess));
    await vi.waitFor(() => expect(runTurnCalls).toHaveLength(3));
    expect(runTurnCalls[2]).toEqual({
      workspace: "/repo",
      sessionId: "main-sess",
      turnId: mainTurnId,
      afterSeq: 2n,
    });
    await vi.waitFor(() => expect(api.cur!.entries.some((e) => e.kind === "model" && e.text.includes("Main part 1. Main part 2."))).toBe(true));
    expect(api.cur!.running).toBe(true);
    expect(api.cur!.waits).toHaveLength(1);

    // 5. Stopping only the active session (main-sess) keeps wt-sess running!
    await act(async () => {
      await api.cur!.hook.stop();
    });
    await mainRunPromise;
    expect(stoppedTurns).toEqual([{ workspace: "/repo", turnId: mainTurnId }]);
    expect(api.cur!.running).toBe(false);
    expect(api.cur!.hook.workspaceRunning).toBe(true);
    expect([...api.cur!.hook.runningSessions]).toEqual(["wt-sess"]);

    // 6. Workspace-wide stopAll (from registerStop) stops remaining parallel worktree turns.
    expect(registeredStop).not.toBeNull();
    await act(async () => {
      await registeredStop!();
    });
    await wtRunPromise;
    expect(stoppedTurns).toContainEqual({ workspace: "/repo/.blitz/worktrees/wt-1", turnId: wtTurnId });
    expect(api.cur!.hook.workspaceRunning).toBe(false);
  });

  // Implements: DESK-08, DSK-113
  it("auto-pops and runs the next queued prompt when a turn finishes normally, but not when aborted by Stop (DESK-08, DSK-113)", async () => {
    const channels = new Map<string, LiveTurnChannel>();
    const sentTexts: string[] = [];

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          runTurn: (req, ctx) => {
            if (req.turn?.text) sentTexts.push(req.turn.text);
            let ch = channels.get(req.turnId);
            if (!ch) {
              ch = new LiveTurnChannel();
              channels.set(req.turnId, ch);
            }
            return ch.watch(req.afterSeq, ctx.signal);
          },
          stopTurn: (req) => {
            channels.get(req.turnId)?.finish("stopped");
            return {};
          },
          getActiveSession: () => ({ session: makeSession("s-queue") }),
        });
      }),
    );

    const queued = ["queued step 2", "queued step 3"];
    const sess = makeSession("s-queue");
    let hookRef!: ReturnType<typeof useConversationRun>;

    function Harness() {
      const [entries, setEntries] = useState<Entry[]>([]);
      const entriesRef = useRef(entries);
      entriesRef.current = entries;
      const [, setTasks] = useState<Task[]>([]);
      const [running, setRunning] = useState(false);
      const [, setWaits] = useState<Pending[]>([]);
      const [, setTurnUsage] = useState("");
      const [, setTotal] = useState<Usage | undefined>();
      const [, setError] = useState("");
      const stick = useRef(true);

      hookRef = useConversationRun({
        dir: "/repo",
        name: "repo",
        session: sess,
        entriesRef,
        running,
        setRunning,
        setEntries,
        setTasks,
        setWaits,
        setTurnUsage,
        setTotal,
        setError,
        refreshList: async () => {},
        refreshTotal: async () => {},
        fail: () => {},
        onSettingsChanged: () => {},
        tell: () => {},
        snack: () => {},
        stick,
        registerStop: () => {},
        onTurnFinished: (_target, runNext) => {
          const next = queued.shift();
          if (!next) return false;
          void runNext(next);
          return true;
        },
      });
      return null;
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness />));

    // Turn 1 starts.
    act(() => {
      void hookRef.run("step 1");
    });
    await vi.waitFor(() => expect(sentTexts).toEqual(["step 1"]));

    // Finish turn 1 normally -> automatically pops and runs "queued step 2".
    const firstTurnId = [...channels.keys()][0];
    await act(async () => {
      channels.get(firstTurnId)!.finish("step 1 done");
    });
    await vi.waitFor(() => expect(sentTexts).toEqual(["step 1", "queued step 2"]));
    expect(queued).toEqual(["queued step 3"]);

    // Stop turn 2 -> waits for stopTurn, then pops and runs "queued step 3".
    await act(async () => {
      await hookRef.stop();
    });
    await vi.waitFor(() => expect(sentTexts).toEqual(["step 1", "queued step 2", "queued step 3"]));
    expect(queued).toEqual([]);
  });

  it("progresses queued prompt without hanging when a followed background flow is stopped", async () => {
    const bgChannels = new Map<string, LiveTurnChannel>();
    const turnChannels = new Map<string, LiveTurnChannel>();
    const sentTexts: string[] = [];
    let stopBgCalled = false;

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          watchBackground: async function* (req, ctx) {
            let ch = bgChannels.get(req.id);
            if (!ch) {
              ch = new LiveTurnChannel();
              bgChannels.set(req.id, ch);
            }
            for await (const r of ch.watch(0n, ctx.signal)) {
              yield { event: r.event };
            }
          },
          stopBackground: () => {
            stopBgCalled = true;
            // Even if the background stream doesn't emit Finished before returning,
            // stopSessionRun aborts the watcher so the UI never hangs.
            return {};
          },
          runTurn: (req, ctx) => {
            if (req.turn?.text) sentTexts.push(req.turn.text);
            let ch = turnChannels.get(req.turnId);
            if (!ch) {
              ch = new LiveTurnChannel();
              turnChannels.set(req.turnId, ch);
            }
            return ch.watch(req.afterSeq, ctx.signal);
          },
          getActiveSession: () => ({ session: makeSession("s-flow-q") }),
        });
      }),
    );

    const queued = ["queued after flow stop"];
    const sess = makeSession("s-flow-q");
    let hookRef!: ReturnType<typeof useConversationRun>;
    let runningState = false;

    function Harness() {
      const [entries, setEntries] = useState<Entry[]>([]);
      const entriesRef = useRef(entries);
      entriesRef.current = entries;
      const [, setTasks] = useState<Task[]>([]);
      const [running, setRunning] = useState(false);
      runningState = running;
      const [, setWaits] = useState<Pending[]>([]);
      const [, setTurnUsage] = useState("");
      const [, setTotal] = useState<Usage | undefined>();
      const [, setError] = useState("");
      const stick = useRef(true);

      hookRef = useConversationRun({
        dir: "/repo",
        name: "repo",
        session: sess,
        entriesRef,
        running,
        setRunning,
        setEntries,
        setTasks,
        setWaits,
        setTurnUsage,
        setTotal,
        setError,
        refreshList: async () => {},
        refreshTotal: async () => {},
        fail: () => {},
        onSettingsChanged: () => {},
        tell: () => {},
        snack: () => {},
        stick,
        registerStop: () => {},
        onTurnFinished: (_target, runNext) => {
          const next = queued.shift();
          if (!next) return false;
          void runNext(next);
          return true;
        },
      });
      return null;
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness />));

    act(() => {
      void hookRef.run("", { follow: "bg-flow-1" });
    });
    await vi.waitFor(() => expect(bgChannels.has("bg-flow-1")).toBe(true));
    expect(runningState).toBe(true);

    await act(async () => {
      await hookRef.stop();
    });
    expect(stopBgCalled).toBe(true);
    await vi.waitFor(() => expect(sentTexts).toEqual(["queued after flow stop"]));
    expect(queued).toEqual([]);
  });

  it("passes sessionId on live usage refresh, persists st.total across thread switches, and emits usageUpdated on finish", async () => {
    const channels = new Map<string, LiveTurnChannel>();
    const refreshCalls: { workspace?: string; sessionId?: string }[] = [];
    const usageEvents: UsageUpdatedDetail[] = [];
    const onUsageEvent = (e: Event) => usageEvents.push((e as CustomEvent<UsageUpdatedDetail>).detail);
    window.addEventListener(usageUpdatedEvent, onUsageEvent);

    try {
      setTransport(
        createRouterTransport(({ service }) => {
          service(SessionService, {
            runTurn: (req, ctx) => {
              let ch = channels.get(req.turnId);
              if (!ch) {
                ch = new LiveTurnChannel();
                channels.set(req.turnId, ch);
              }
              return ch.watch(req.afterSeq, ctx.signal);
            },
            getActiveSession: () => ({ session: makeSession("s-live") }),
          });
        }),
      );

      const liveSess = makeSession("s-live");
      const otherSess = makeSession("s-other");
      const stepUsage = create(UsageSchema, { calls: 2, input: 4200n, output: 500n, lastPrompt: 3100n, costUsd: 0.042, priced: true });
      const finalUsage = create(UsageSchema, { calls: 3, input: 6500n, output: 800n, lastPrompt: 4500n, costUsd: 0.075, priced: true });

      type HarnessApi = {
        total?: Usage;
        hook: ReturnType<typeof useConversationRun>;
        switchTo: (next: SessionInfo) => void;
      };
      const api: { cur?: HarnessApi } = {};

      function Harness() {
        const [session, setSession] = useState<SessionInfo>(liveSess);
        const [entries, setEntries] = useState<Entry[]>([]);
        const entriesRef = useRef(entries);
        entriesRef.current = entries;
        const [, setTasks] = useState<Task[]>([]);
        const [running, setRunning] = useState(false);
        const [, setWaits] = useState<Pending[]>([]);
        const [, setTurnUsage] = useState("");
        const [total, setTotal] = useState<Usage | undefined>();
        const [, setError] = useState("");
        const stick = useRef(true);

        const hook = useConversationRun({
          dir: "/repo",
          name: "repo",
          session,
          entriesRef,
          running,
          setRunning,
          setEntries,
          setTasks,
          setWaits,
          setTurnUsage,
          setTotal,
          setError,
          refreshList: async () => {},
          refreshTotal: async (ws, sid) => {
            refreshCalls.push({ workspace: ws, sessionId: sid });
            setTotal(stepUsage);
            return stepUsage;
          },
          fail: () => {},
          onSettingsChanged: () => {},
          tell: () => {},
          snack: () => {},
          stick,
          registerStop: () => {},
        });

        api.cur = {
          total,
          hook,
          switchTo: (next: SessionInfo) => {
            setSession(next);
            const live = hook.syncSession(next.id);
            if (!live) {
              setEntries([]);
              setTotal(undefined);
            }
          },
        };
        return null;
      }

      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() => root!.render(<Harness />));

      let runPromise!: Promise<void>;
      act(() => {
        runPromise = api.cur!.hook.run("step with tool");
      });
      await vi.waitFor(() => expect(channels.size).toBe(1));
      const [turnId, ch] = [...channels.entries()][0];
      expect(turnId).not.toBe("");

      // Non-partial toolCall triggers live refreshTotal with workspace + sessionId.
      await act(async () => {
        ch.push(create(TurnEventSchema, { kind: { case: "toolCall", value: create(ToolCallSchema, { id: "c1", name: "read_file", partial: false }) } }));
      });
      await vi.waitFor(() => expect(refreshCalls).toEqual([{ workspace: "/repo", sessionId: "s-live" }]));
      expect(api.cur!.hook.runsRef.current.get("s-live")?.total?.costUsd).toBe(0.042);

      // Switch to an idle session (clears visible total), then switch back to the running session.
      // mirrorStateToView must immediately restore st.total without wiping live cost!
      act(() => api.cur!.switchTo(otherSess));
      expect(api.cur!.total).toBeUndefined();

      act(() => api.cur!.switchTo(liveSess));
      expect(api.cur!.total?.costUsd).toBe(0.042);
      expect(api.cur!.total?.lastPrompt).toBe(3100n);

      // Finish the turn while viewing another session -> still emits usageUpdated({ dir: "/repo" }).
      act(() => api.cur!.switchTo(otherSess));
      await act(async () => {
        ch.push(create(TurnEventSchema, { kind: { case: "finished", value: create(TurnFinishedSchema, { output: "done", before: stepUsage, after: finalUsage }) } }));
      });
      await runPromise;
      expect(usageEvents).toContainEqual({ dir: "/repo" });
    } finally {
      window.removeEventListener(usageUpdatedEvent, onUsageEvent);
    }
  });

  it("preserves per-session task timers across session switches, background task updates, and finished runs (DSK-76, DSK-111)", async () => {
    let now = 10_000;
    const nowSpy = vi.spyOn(Date, "now").mockImplementation(() => now);
    try {
      const channels = new Map<string, LiveTurnChannel>();

      setTransport(
        createRouterTransport(({ service }) => {
          service(SessionService, {
            runTurn: (req, ctx) => {
              let ch = channels.get(req.turnId);
              if (!ch) {
                ch = new LiveTurnChannel();
                channels.set(req.turnId, ch);
              }
              return ch.watch(req.afterSeq, ctx.signal);
            },
            getActiveSession: () => ({ session: makeSession("s-tasks-1") }),
          });
        }),
      );

      const sess1 = makeSession("s-tasks-1");
      const sess2 = makeSession("s-tasks-2");
      const taskEvt = (items: { content: string; status: string }[]) =>
        create(TurnEventSchema, {
          kind: {
            case: "tasks",
            value: create(TasksSchema, {
              items: items.map((x) => create(TaskSchema, x)),
            }),
          },
        });

      type HarnessApi = {
        tasks: Task[];
        taskTimes: ReadonlyMap<string, TaskTime>;
        hook: ReturnType<typeof useConversationRun>;
        switchTo: (next: SessionInfo) => void;
      };
      const api: { cur?: HarnessApi } = {};

      function Harness() {
        const [session, setSession] = useState<SessionInfo>(sess1);
        const [entries, setEntries] = useState<Entry[]>([]);
        const entriesRef = useRef(entries);
        entriesRef.current = entries;
        const [tasks, setTasks] = useState<Task[]>([]);
        const [taskTimes, setTaskTimes] = useState<ReadonlyMap<string, TaskTime>>(() => new Map());
        const [running, setRunning] = useState(false);
        const [, setWaits] = useState<Pending[]>([]);
        const [, setTurnUsage] = useState("");
        const [, setTotal] = useState<Usage | undefined>();
        const [, setError] = useState("");
        const stick = useRef(true);

        const hook = useConversationRun({
          dir: "/repo",
          name: "repo",
          session,
          entriesRef,
          running,
          setRunning,
          setEntries,
          setTasks,
          setTaskTimes,
          setWaits,
          setTurnUsage,
          setTotal,
          setError,
          refreshList: async () => {},
          refreshTotal: async () => {},
          fail: () => {},
          onSettingsChanged: () => {},
          tell: () => {},
          snack: () => {},
          stick,
          registerStop: () => {},
        });

        api.cur = {
          tasks,
          taskTimes,
          hook,
          switchTo: (next: SessionInfo) => {
            setSession(next);
            if (!hook.syncSession(next.id)) {
              setEntries([]);
            }
          },
        };
        return null;
      }

      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() => root!.render(<Harness />));

      // Start turn in sess1 and emit initial tasks at t=10_000.
      let run1!: Promise<void>;
      act(() => {
        run1 = api.cur!.hook.run("build proto");
      });
      await vi.waitFor(() => expect(channels.size).toBe(1));
      const ch1 = [...channels.values()][0];
      await act(async () => {
        ch1.push(taskEvt([{ content: "step 1", status: "in_progress" }, { content: "step 2", status: "pending" }]));
      });
      expect(api.cur!.taskTimes.get("step 1")).toEqual({ start: 10_000 });

      // Advance clock 30s and switch to sess2 (which also runs its own tasks at t=40_000).
      now = 40_000;
      act(() => api.cur!.switchTo(sess2));
      expect(api.cur!.tasks).toEqual([]);
      expect(api.cur!.taskTimes.size).toBe(0);

      let run2!: Promise<void>;
      act(() => {
        run2 = api.cur!.hook.run("other work");
      });
      await vi.waitFor(() => expect(channels.size).toBe(2));
      const ch2 = [...channels.values()][1];
      await act(async () => {
        ch2.push(taskEvt([{ content: "other step", status: "in_progress" }]));
      });
      expect(api.cur!.taskTimes.get("other step")).toEqual({ start: 40_000 });

      // While viewing sess2, sess1 completes step 1 and starts step 2 at t=52_000.
      now = 52_000;
      await act(async () => {
        ch1.push(taskEvt([{ content: "step 1", status: "done" }, { content: "step 2", status: "in_progress" }]));
      });

      // Switch back to sess1 at t=70_000 -> step 1 keeps { start: 10_000, end: 52_000 } and step 2 keeps { start: 52_000 }!
      now = 70_000;
      act(() => api.cur!.switchTo(sess1));
      expect(api.cur!.tasks.map((x) => x.status)).toEqual(["done", "in_progress"]);
      expect(api.cur!.taskTimes.get("step 1")).toEqual({ start: 10_000, end: 52_000 });
      expect(api.cur!.taskTimes.get("step 2")).toEqual({ start: 52_000 });

      // Finish sess1 while viewing sess2, then switch back to sess1 -> completed tasks & timers persist until dismissed!
      act(() => api.cur!.switchTo(sess2));
      now = 85_000;
      await act(async () => {
        ch1.push(taskEvt([{ content: "step 1", status: "done" }, { content: "step 2", status: "done" }]));
        ch1.finish("all done");
      });
      await run1;

      act(() => api.cur!.switchTo(sess1));
      expect(api.cur!.tasks.map((x) => x.status)).toEqual(["done", "done"]);
      expect(api.cur!.taskTimes.get("step 1")).toEqual({ start: 10_000, end: 52_000 });
      expect(api.cur!.taskTimes.get("step 2")).toEqual({ start: 52_000, end: 85_000 });

      // Dismissing clears completed tasks and timers for sess1.
      act(() => api.cur!.hook.dismissTasks(sess1.id));
      expect(api.cur!.tasks).toEqual([]);
      expect(api.cur!.taskTimes.size).toBe(0);

      // Clean up sess2 turn.
      await act(async () => {
        ch2.finish("done");
      });
      await run2;
    } finally {
      nowSpy.mockRestore();
    }
  });
});

describe("useSessionOps worktree creation, routing & settlement (DESK-07, DSK-110, DSK-112)", () => {
  it("creates worktree sessions, routes loadSession with fallback, and merges/settles worktrees", async () => {
    const newCalls: { workspace: string; worktree: boolean; worktreeName: string; worktreeRef: string }[] = [];
    const loadCalls: { workspace: string; ref: string }[] = [];
    const mergeCalls: { workspace: string; branch: string }[] = [];
    const settleCalls: { workspace: string; name: string; deleteBranch: boolean }[] = [];
    let mergeOutcome = PullOutcome.FAST_FORWARD;

    const mainSess = makeSession("main-1");
    const wtSess = makeSession("wt-1", "feat-x", "/repo/.blitz/worktrees/feat-x", "blitz/feat-x");
    const goneWtSess = makeSession("wt-gone", "gone", "/repo/.blitz/worktrees/gone", "blitz/gone");

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          newSession: (req) => {
            newCalls.push({ workspace: req.workspace, worktree: req.worktree, worktreeName: req.worktreeName, worktreeRef: req.worktreeRef });
            return { session: req.worktree ? wtSess : mainSess };
          },
          loadSession: (req) => {
            loadCalls.push({ workspace: req.workspace, ref: req.ref });
            if (req.workspace === "/repo/.blitz/worktrees/gone") {
              throw new ConnectError("worktree missing", Code.NotFound);
            }
            return { session: req.ref === "wt-1" ? wtSess : req.ref === "wt-gone" ? goneWtSess : mainSess };
          },
          getActiveSession: () => ({ session: mainSess }),
        });
        service(WorkspaceService, {
          mergeBranch: (req) => {
            mergeCalls.push({ workspace: req.workspace, branch: req.branch });
            return { outcome: mergeOutcome, commits: 1 };
          },
          settleWorktree: (req) => {
            settleCalls.push({ workspace: req.workspace, name: req.name, deleteBranch: req.deleteBranch });
            return { hookOutput: "" };
          },
        });
      }),
    );

    const shown: SessionInfo[] = [];
    const snacks: { msg: string; error?: boolean }[] = [];
    let ops!: ReturnType<typeof useSessionOps>;

    function Harness() {
      ops = useSessionOps({
        dir: "/repo",
        sessionDir: "/repo/.blitz/worktrees/feat-x",
        list: [mainSess, wtSess, goneWtSess],
        show: (s) => shown.push(s),
        reload: async () => {},
        refreshList: async () => {},
        refreshTotal: async () => {},
        fail: () => {},
        snack: (msg, opts) => snacks.push({ msg, error: opts?.error }),
        setDeleting: () => {},
        setForceRewind: () => {},
        setSession: () => {},
        setDraft: () => {},
      });
      return null;
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<Harness />));

    // Create worktree session.
    await act(async () => ops.newWorktreeSession("feat-x", "main"));
    expect(newCalls).toEqual([{ workspace: "/repo", worktree: true, worktreeName: "feat-x", worktreeRef: "main" }]);
    expect(shown.at(-1)?.id).toBe("wt-1");

    // Load active worktree session routes to its worktreePath; missing worktree falls back to parent dir.
    await act(async () => ops.load("wt-1"));
    await act(async () => ops.load("wt-gone"));
    expect(loadCalls).toEqual([
      { workspace: "/repo/.blitz/worktrees/feat-x", ref: "wt-1" },
      { workspace: "/repo/.blitz/worktrees/gone", ref: "wt-gone" },
      { workspace: "/repo", ref: "wt-gone" },
    ]);

    // Merge conflict aborts settlement and notifies error.
    mergeOutcome = PullOutcome.CONFLICTS;
    await act(async () => ops.settleWorktree("feat-x", { merge: true, deleteBranch: true, branch: "blitz/feat-x" }));
    expect(mergeCalls).toEqual([{ workspace: "/repo", branch: "blitz/feat-x" }]);
    expect(settleCalls).toEqual([]);
    expect(snacks.at(-1)?.error).toBe(true);

    // Clean merge settles worktree and returns to main checkout session.
    mergeOutcome = PullOutcome.FAST_FORWARD;
    await act(async () => ops.settleWorktree("feat-x", { merge: true, deleteBranch: true, branch: "blitz/feat-x" }));
    expect(settleCalls).toEqual([{ workspace: "/repo", name: "feat-x", deleteBranch: true }]);
    expect(shown.at(-1)?.id).toBe("main-1");
  });
});
