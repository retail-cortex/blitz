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

import { useCallback, useEffect, useRef, useState } from "react";
import { sessions } from "../api";
import { readyIds } from "../attachments";
import { refreshRuns } from "../backgroundRuns";
import { message } from "../errors";
import { filesTouched } from "../events";
import type { RunTurnResponse, SessionInfo, WatchBackgroundResponse } from "../gen/blitz/v1/session_pb";
import type { Task, Usage } from "../gen/blitz/v1/turn_pb";
import { t } from "../i18n";
import type { NotifyKind } from "../notify";
import { applyEvent, assignPromptIndices, shouldRefreshUsage, tasksOf, type Entry } from "../turns";
import { newTurnId, resumableTurn } from "../turnStream";
import { addWait, dropWait, type Pending } from "../waits";
import { usageLine, type TurnOptions } from "./executeSlashCommand";

/** Per-session live turn state keyed by sessionId across parallel switches (Implements: DESK-07, DSK-111). */
export interface SessionRunState {
  sessionId: string;
  /** Session snapshot for follow-up turns after re-attachment. */
  session: SessionInfo;
  /** Execution workspace directory (worktreePath for worktree threads, else parent workspace dir). */
  workspace: string;
  /** Live turn ID used for blitzd's RunTurn resumption and StopTurn. */
  turnId: string;
  /** Last event sequence number received from blitzd's liveTurn stream. */
  afterSeq: bigint;
  /** Background run ID when following a detached run via WatchBackground. */
  following: string;
  running: boolean;
  started: number;
  entries: Entry[];
  tasks: Task[];
  waits: Pending[];
  turnUsage: string;
  total?: Usage;
  error: string;
  late: string[];
  abort: AbortController | null;
  finished: Promise<void>;
}

/** Workspace-wide summary across all concurrently running sessions (Implements: DESK-07, DSK-111). */
export interface WorkspaceRunSummary {
  runningSessions: ReadonlySet<string>;
  waitingSessions: ReadonlySet<string>;
  running: boolean;
  waiting: boolean;
}

/** Computes workspace-wide running and waiting sets from all tracked session runs (Implements: DESK-07, DSK-111). */
export function summarizeRuns(runs: ReadonlyMap<string, SessionRunState>): WorkspaceRunSummary {
  const runningSessions = new Set<string>();
  const waitingSessions = new Set<string>();
  for (const [id, st] of runs) {
    if (st.running) runningSessions.add(id);
    if (st.waits.length > 0) waitingSessions.add(id);
  }
  return {
    runningSessions,
    waitingSessions,
    running: runningSessions.size > 0,
    waiting: waitingSessions.size > 0,
  };
}

function sameSet(a: ReadonlySet<string>, b: ReadonlySet<string>): boolean {
  if (a.size !== b.size) return false;
  for (const x of a) if (!b.has(x)) return false;
  return true;
}

const detachReason = "detach";

/**
 * Executes conversation turns and watches background runs, keyed by sessionId so
 * multiple worktree threads run in parallel and switching away and back
 * re-attaches seamlessly via blitzd's liveTurn (turn_id + after_seq).
 */
// Implements: DESK-07, DSK-111
export function useConversationRun({
  dir,
  name,
  session,
  entriesRef,
  setRunning,
  setEntries,
  setTasks,
  setWaits,
  setTurnUsage,
  setTotal,
  setError,
  refreshList,
  refreshTotal,
  fail,
  onSettingsChanged,
  tell,
  snack,
  stick,
  registerStop,
  onTurnFinished,
}: {
  dir: string;
  name: string;
  session?: SessionInfo;
  entriesRef: React.MutableRefObject<Entry[]>;
  running: boolean;
  setRunning: React.Dispatch<React.SetStateAction<boolean>>;
  setEntries: React.Dispatch<React.SetStateAction<Entry[]>>;
  setTasks: React.Dispatch<React.SetStateAction<Task[]>>;
  setWaits: React.Dispatch<React.SetStateAction<Pending[]>>;
  setTurnUsage: (u: string) => void;
  setTotal: (u: Usage | undefined) => void;
  setError: (e: string) => void;
  refreshList: () => Promise<void>;
  refreshTotal: (workspace?: string) => Promise<void>;
  fail: (e: unknown) => void;
  onSettingsChanged: () => void;
  tell: (kind: NotifyKind, title: string, body: string) => void;
  snack: (msg: string) => void;
  stick: React.MutableRefObject<boolean>;
  registerStop: (dir: string, stop: (() => Promise<void>) | null) => void;
  /** Invoked when a turn completes without cancellation so the next queued item can pop and run (Implements: DESK-08, DSK-113). */
  onTurnFinished?: (target: SessionInfo, runNext: (text: string, opts?: TurnOptions) => Promise<void>) => boolean | void;
}) {
  const runs = useRef(new Map<string, SessionRunState>());
  const activeSessionId = useRef(session?.id ?? "");
  activeSessionId.current = session?.id ?? "";
  const latestRunning = useRef(false);
  const started = useRef(0);
  const mounted = useRef(true);
  const [summary, setSummary] = useState<WorkspaceRunSummary>(() => summarizeRuns(runs.current));
  const onTurnFinishedRef = useRef(onTurnFinished);
  onTurnFinishedRef.current = onTurnFinished;
  const runForSessionRef = useRef<(target: SessionInfo, text: string, opts?: TurnOptions) => Promise<void>>(async () => {});

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      for (const st of runs.current.values()) {
        st.abort?.abort(detachReason);
      }
    };
  }, []);

  const publishSummary = useCallback(() => {
    if (!mounted.current) return;
    const next = summarizeRuns(runs.current);
    setSummary((cur) => (sameSet(cur.runningSessions, next.runningSessions) && sameSet(cur.waitingSessions, next.waitingSessions) ? cur : next));
  }, []);

  const isShown = (sid: string) => mounted.current && activeSessionId.current === sid;

  const mirrorToView = useCallback(
    (st: SessionRunState) => {
      if (!isShown(st.sessionId)) return;
      setEntries(st.entries);
      setTasks(st.tasks);
      setWaits(st.waits);
      setRunning(st.running);
      setTurnUsage(st.turnUsage);
      if (st.total) setTotal(st.total);
      setError(st.error);
      latestRunning.current = st.running;
      started.current = st.started;
    },
    [setEntries, setTasks, setWaits, setRunning, setTurnUsage, setTotal, setError],
  );

  // Consumes a turn stream (fresh or re-attached via turn_id + after_seq) into st.
  const consumeStream = useCallback(
    async (
      st: SessionRunState,
      openStream: (ctl: AbortController) => AsyncIterable<RunTurnResponse | WatchBackgroundResponse>,
      follow?: string,
      onFollowUp?: (leftoverText: string) => void,
    ) => {
      const sid = st.sessionId;
      const runDir = st.workspace;
      const id = st.turnId;
      const ctl = new AbortController();
      st.abort = ctl;
      let done!: () => void;
      st.finished = new Promise<void>((r) => (done = r));
      let leftover: string[] = [];

      // Live status-bar cost and context meter updates during the turn (Implements: DSK-39a, DSK-78).
      let usageInFlight = false;
      let usageQueued = false;
      let lastUsageAt = 0;
      let usageTimer: ReturnType<typeof setTimeout> | undefined;
      const scheduleUsageRefresh = () => {
        if (!isShown(sid)) return;
        if (usageInFlight) {
          usageQueued = true;
          return;
        }
        const elapsed = Date.now() - lastUsageAt;
        if (elapsed < 500) {
          if (!usageTimer) {
            usageTimer = setTimeout(() => {
              usageTimer = undefined;
              scheduleUsageRefresh();
            }, 500 - elapsed);
          }
          return;
        }
        usageInFlight = true;
        lastUsageAt = Date.now();
        void refreshTotal(runDir).finally(() => {
          usageInFlight = false;
          if (usageQueued && !ctl.signal.aborted && st.running && isShown(sid)) {
            usageQueued = false;
            scheduleUsageRefresh();
          }
        });
      };

      let detached = false;
      try {
        for await (const res of openStream(ctl)) {
          if ("seq" in res && typeof res.seq === "bigint" && res.seq > st.afterSeq) {
            st.afterSeq = res.seq;
          }
          const ev = res.event;
          if (!ev) continue;
          const taskList = tasksOf(ev);
          if (taskList) {
            st.tasks = taskList;
            if (isShown(sid)) setTasks(taskList);
          } else if (ev.kind.case === "approvalRequest") {
            const req = ev.kind.value;
            st.waits = addWait(st.waits, { kind: "approval", req });
            if (isShown(sid)) setWaits(st.waits);
            else tell("waiting", t("desktop.notify.approval", { name }), t("desktop.notify.approval_body", { tool: req.tool, detail: req.detail }));
            publishSummary();
          } else if (ev.kind.case === "question") {
            const q = ev.kind.value;
            st.waits = addWait(st.waits, { kind: "question", q });
            if (isShown(sid)) setWaits(st.waits);
            else tell("waiting", t("desktop.notify.asks", { name }), q.question.replace(/[#*`_>]/g, "").trim());
            publishSummary();
          } else if (ev.kind.case === "notice" && ev.kind.value.transient) {
            snack(ev.kind.value.text);
          } else {
            st.entries = applyEvent(st.entries, ev);
            if (isShown(sid)) setEntries(st.entries);
          }
          if (ev.kind.case === "toolResult" || ev.kind.case === "finished") filesTouched({ dir: runDir });
          if (shouldRefreshUsage(ev)) scheduleUsageRefresh();
          if (ev.kind.case === "finished") {
            clearTimeout(usageTimer);
            usageTimer = undefined;
            usageQueued = false;
            st.turnUsage = usageLine(ev.kind.value.before, ev.kind.value.after);
            st.total = ev.kind.value.after;
            if (isShown(sid)) {
              setTurnUsage(st.turnUsage);
              setTotal(st.total);
              void refreshTotal(runDir);
            }
            leftover = ev.kind.value.leftover;
            const f = ev.kind.value;
            tell("finished", f.error ? t("desktop.notify.failed", { name }) : t("desktop.notify.done", { name }), f.error ? f.error.message : f.output || t("desktop.notify.finished"));
          }
        }
      } catch (e) {
        if (ctl.signal.aborted && ctl.signal.reason === detachReason) {
          // Detached locally: keep liveTurn running on blitzd for turn_id + after_seq resumption.
          detached = true;
        } else if (!ctl.signal.aborted) {
          st.error = message(e);
          if (isShown(sid)) fail(e);
          // The page has stopped following the turn: so it doesn't run on unseen.
          if (id) void sessions.stopTurn({ workspace: runDir, turnId: id }).catch(() => undefined);
        } else {
          st.entries = [...st.entries, { kind: "notice", text: t("desktop.stopped"), tone: "info" }];
          if (isShown(sid)) setEntries(st.entries);
        }
      } finally {
        clearTimeout(usageTimer);
        usageTimer = undefined;
        usageQueued = false;
        if (st.abort === ctl) st.abort = null;
        if (!detached) {
          st.running = false;
          st.waits = [];
          st.following = "";
          if (isShown(sid)) {
            setRunning(false);
            setWaits([]);
            latestRunning.current = false;
          }
          publishSummary();
          if (follow) refreshRuns();
        }
        done();
      }

      if (detached || !mounted.current) return;

      try {
        const s = (await sessions.getActiveSession({ workspace: runDir })).session;
        if (s?.id === sid) {
          st.entries = assignPromptIndices(st.entries, s.messages);
          if (isShown(sid)) setEntries(st.entries);
        }
      } catch {
        // ignore
      }
      void refreshList();
      onSettingsChanged();
      leftover = [...leftover, ...st.late.splice(0)];
      if (leftover.length > 0 && !ctl.signal.aborted && onFollowUp) {
        onFollowUp(leftover.join("\n\n"));
      } else if (!ctl.signal.aborted && !st.error && onTurnFinishedRef.current) {
        // Implements: DESK-08, DSK-113 — auto-pop next queued follow-up when turn finishes without Stop.
        onTurnFinishedRef.current(st.session, (text, opts) => runForSessionRef.current(st.session, text, opts));
      }
      if (runs.current.get(sid) === st && !st.running) {
        runs.current.delete(sid);
        publishSummary();
      }
    },
    [refreshList, refreshTotal, fail, onSettingsChanged, tell, name, snack, setEntries, setRunning, setTurnUsage, setTasks, setWaits, setTotal, publishSummary],
  );

  const runForSession = useCallback(
    async (target: SessionInfo, text: string, opts: TurnOptions = {}) => {
      const sid = target.id;
      const runDir = target.worktreePath || dir;
      const images = opts.images ?? [];
      const context = opts.context ?? [];
      const existing = runs.current.get(sid);
      const baseEntries = existing ? existing.entries : isShown(sid) ? entriesRef.current : [];
      const nextEntries: Entry[] =
        !opts.accepted && !opts.follow
          ? [
              ...baseEntries,
              {
                kind: "user",
                text: opts.shown ?? (opts.plan ? `/plan ${text}` : text),
                sub: opts.aside ? "aside" : undefined,
                images:
                  images.length || context.length
                    ? [
                        ...images.map((a) => ({ url: a.url, name: a.name })),
                        ...context.map((b) => ({ url: "", name: b.title || b.url, web: b.kind })),
                      ]
                    : undefined,
              },
            ]
          : [...baseEntries];

      // The turn has a name, so the service keeps it when the stream drops or
      // the user switches threads, and the page re-attaches via turn_id + after_seq (DSK-21b, DSK-111).
      const id = opts.follow ? "" : newTurnId();
      const st: SessionRunState = {
        sessionId: sid,
        session: target,
        workspace: runDir,
        turnId: id,
        afterSeq: 0n,
        following: opts.follow ?? "",
        running: true,
        started: Date.now(),
        entries: nextEntries,
        tasks: existing?.tasks ?? [],
        waits: [],
        turnUsage: "",
        total: existing?.total,
        error: "",
        late: [],
        abort: null,
        finished: Promise.resolve(),
      };
      runs.current.set(sid, st);
      if (isShown(sid)) {
        stick.current = true;
        mirrorToView(st);
      }
      publishSummary();

      await consumeStream(
        st,
        (ctl) =>
          opts.follow
            ? sessions.watchBackground({ id: opts.follow, follow: true }, { signal: ctl.signal })
            : resumableTurn(
                (afterSeq, signal) =>
                  sessions.runTurn(
                    {
                      workspace: runDir,
                      sessionId: sid,
                      turnId: id,
                      afterSeq,
                      turn: {
                        text,
                        accepted: !!opts.accepted,
                        plan: !!opts.plan,
                        imageIds: readyIds(images),
                        aside: !!opts.aside,
                        readOnly: opts.readOnly ?? "",
                        prompt: opts.prompt ?? "",
                        fetchGrants: opts.fetchGrants ?? [],
                        command: !!opts.command,
                        context,
                      },
                    },
                    { signal },
                  ),
                ctl.signal,
              ),
        opts.follow,
        (leftoverText) => void runForSession(target, leftoverText, { accepted: true }),
      );
    },
    [dir, entriesRef, stick, mirrorToView, publishSummary, consumeStream],
  );
  runForSessionRef.current = runForSession;

  const run = useCallback(
    async (text: string, opts: TurnOptions = {}) => {
      if (!session) return;
      await runForSession(session, text, opts);
    },
    [session, runForSession],
  );

  /** Detaches the local stream for sessionId while keeping the liveTurn state for resumption. */
  const detach = useCallback((sessionId: string) => {
    const st = runs.current.get(sessionId);
    if (!st || !st.running || !st.abort) return;
    st.abort.abort(detachReason);
  }, []);

  /** Re-attaches to an in-flight turn for sessionId via blitzd's liveTurn (turn_id + after_seq). */
  const reattach = useCallback(
    async (sessionId: string) => {
      const st = runs.current.get(sessionId);
      if (!st || !st.running || st.abort || !st.turnId) return;
      await consumeStream(
        st,
        (ctl) =>
          resumableTurn(
            (afterSeq, signal) =>
              sessions.runTurn(
                {
                  workspace: st.workspace,
                  sessionId: st.sessionId,
                  turnId: st.turnId,
                  afterSeq,
                },
                { signal },
              ),
            ctl.signal,
            undefined,
            st.afterSeq,
          ),
        undefined,
        (leftoverText) => void runForSession(st.session, leftoverText, { accepted: true }),
      );
    },
    [consumeStream, runForSession],
  );

  /** Restores live state for sessionId if a turn is running there, re-attaching if detached. */
  const syncSession = useCallback(
    (sessionId: string): SessionRunState | undefined => {
      activeSessionId.current = sessionId;
      const st = runs.current.get(sessionId);
      if (st?.running) {
        mirrorToView(st);
        if (!st.abort && st.turnId) void reattach(sessionId);
        return st;
      }
      latestRunning.current = false;
      setRunning(false);
      setWaits([]);
      return undefined;
    },
    [mirrorToView, reattach, setRunning, setWaits],
  );

  const stopSession = useCallback(async (sessionId: string) => {
    const st = runs.current.get(sessionId);
    if (!st) return;
    if (st.following) {
      await sessions.stopBackground({ id: st.following }).catch(() => st.abort?.abort());
    } else {
      // The page stops following first (the chat says stopped, not
      // failed), then has the service stop the turn and waits for it:
      // the stream ending no longer stops it (DSK-21b).
      const id = st.turnId;
      st.abort?.abort();
      if (id) await sessions.stopTurn({ workspace: st.workspace, turnId: id }).catch(() => undefined);
    }
    await st.finished;
  }, []);

  const stop = useCallback(async () => {
    if (!activeSessionId.current) return;
    await stopSession(activeSessionId.current);
  }, [stopSession]);

  const stopAll = useCallback(async () => {
    const ids = [...runs.current.keys()];
    await Promise.all(ids.map((id) => stopSession(id)));
  }, [stopSession]);

  /** Drops an answered approval or question wait from sessionId's tracked state. */
  const dropSessionWait = useCallback(
    (sessionId: string, requestId: string) => {
      const st = runs.current.get(sessionId);
      if (st) {
        st.waits = dropWait(st.waits, requestId);
        if (isShown(sessionId)) setWaits(st.waits);
        publishSummary();
      } else if (isShown(sessionId)) {
        setWaits((w) => dropWait(w, requestId));
      }
    },
    [setWaits, publishSummary],
  );

  /** Records a steered user message on sessionId's live state (and queues it if tooLate). */
  const recordSteer = useCallback(
    (sessionId: string, text: string, tooLate = false): boolean => {
      const st = runs.current.get(sessionId);
      const entry: Entry = { kind: "user", text, sub: "steer" };
      if (st) {
        st.entries = [...st.entries, entry];
        if (isShown(sessionId)) setEntries(st.entries);
        if (tooLate && st.running) {
          st.late.push(text);
          return true;
        }
        return false;
      }
      if (isShown(sessionId)) setEntries((e) => [...e, entry]);
      return false;
    },
    [setEntries],
  );

  /** Returns the first session currently waiting on an approval or question, if any. */
  const firstWaitingSession = useCallback((): string | undefined => {
    for (const [id, st] of runs.current) {
      if (st.waits.length > 0) return id;
    }
    return undefined;
  }, []);

  useEffect(() => {
    registerStop(dir, stopAll);
    return () => registerStop(dir, null);
  }, [dir, stopAll, registerStop]);

  return {
    run,
    stop,
    stopSession,
    stopAll,
    detach,
    reattach,
    syncSession,
    dropSessionWait,
    recordSteer,
    firstWaitingSession,
    runningSessions: summary.runningSessions,
    waitingSessions: summary.waitingSessions,
    workspaceRunning: summary.running,
    workspaceWaiting: summary.waiting,
    latestRunning,
    started,
    runsRef: runs,
  };
}
