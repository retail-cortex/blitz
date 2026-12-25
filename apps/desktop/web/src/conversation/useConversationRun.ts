/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, type MutableRefObject } from "react";
import type { TurnOptions } from "./executeSlashCommand";
import {
  DETACH_REASON,
  dropRunWait,
  findFirstWaitingSession,
  recordRunSteer,
  stopSessionRun,
  type SessionRunState,
  type UseConversationRunOptions,
} from "./runStreamHelpers";
import { useTurnStream } from "./useTurnStream";

export {
  summarizeRuns,
  type SessionRunState,
  type UseConversationRunOptions,
  type WorkspaceRunSummary,
} from "./runStreamHelpers";

function useRunControls(
  opts: UseConversationRunOptions,
  runs: MutableRefObject<Map<string, SessionRunState>>,
  activeSessionId: MutableRefObject<string>,
  isShown: (sid: string) => boolean,
  publishSummary: () => void,
) {
  const { dir, setEntries, setWaits, registerStop } = opts;

  const stopSession = useCallback(
    async (sessionId: string) => {
      const st = runs.current.get(sessionId);
      if (st) await stopSessionRun(st);
    },
    [runs],
  );

  const stop = useCallback(async () => {
    if (activeSessionId.current) await stopSession(activeSessionId.current);
  }, [activeSessionId, stopSession]);

  const stopAll = useCallback(async () => {
    await Promise.all([...runs.current.keys()].map((id) => stopSession(id)));
  }, [runs, stopSession]);

  const dropSessionWait = useCallback(
    (sessionId: string, requestId: string) => dropRunWait(runs.current, sessionId, requestId, isShown, setWaits, publishSummary),
    [isShown, publishSummary, runs, setWaits],
  );

  const recordSteer = useCallback(
    (sessionId: string, text: string, tooLate = false): boolean => recordRunSteer(runs.current, sessionId, text, tooLate, isShown, setEntries),
    [isShown, runs, setEntries],
  );

  const firstWaitingSession = useCallback((): string | undefined => findFirstWaitingSession(runs.current), [runs]);

  useEffect(() => {
    registerStop(dir, stopAll);
    return () => registerStop(dir, null);
  }, [dir, stopAll, registerStop]);

  return { stop, stopSession, stopAll, dropSessionWait, recordSteer, firstWaitingSession };
}

/**
 * Executes conversation turns and watches background runs, keyed by sessionId so
 * multiple worktree threads run in parallel and switching away and back
 * re-attaches seamlessly via blitzd's liveTurn (turn_id + after_seq).
 */
// Implements: DESK-07, DSK-111
export function useConversationRun(opts: UseConversationRunOptions) {
  const { session, setRunning, setTasks, setTaskTimes, setWaits } = opts;
  const { runs, completedTasks, activeSessionId, latestRunning, started, summary, publishSummary, isShown, mirrorToView, runForSession, reattach } =
    useTurnStream(opts);
  const controls = useRunControls(opts, runs, activeSessionId, isShown, publishSummary);

  const run = useCallback(
    async (text: string, turnOpts: TurnOptions = {}) => {
      if (!session) return;
      await runForSession(session, text, turnOpts);
    },
    [session, runForSession],
  );

  /** Detaches the local stream for sessionId while keeping the liveTurn state for resumption. */
  const detach = useCallback(
    (sessionId: string) => {
      const st = runs.current.get(sessionId);
      if (!st || !st.running || !st.abort) return;
      st.abort.abort(DETACH_REASON);
    },
    [runs],
  );

  /** Clears a session's completed task checklist and timers when dismissed by the user. */
  const dismissTasks = useCallback(
    (sessionId?: string) => {
      if (sessionId) completedTasks.current.delete(sessionId);
      if (!sessionId || activeSessionId.current === sessionId) {
        setTasks([]);
        setTaskTimes?.(new Map());
      }
    },
    [activeSessionId, completedTasks, setTaskTimes, setTasks],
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
      const saved = completedTasks.current.get(sessionId);
      setTasks(saved?.tasks ?? []);
      setTaskTimes?.(saved?.taskTimes ?? new Map());
      return undefined;
    },
    [activeSessionId, completedTasks, latestRunning, mirrorToView, reattach, runs, setRunning, setTaskTimes, setTasks, setWaits],
  );

  return {
    run,
    ...controls,
    detach,
    reattach,
    syncSession,
    dismissTasks,
    runningSessions: summary.runningSessions,
    waitingSessions: summary.waitingSessions,
    workspaceRunning: summary.running,
    workspaceWaiting: summary.waiting,
    latestRunning,
    started,
    runsRef: runs,
  };
}
