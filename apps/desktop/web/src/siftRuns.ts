/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Workspace-scoped live store for SIFT self-improvement runs (Implements: SIFTU-04, SIFTU-06, SIFTU-07).
// Tracks active and recent runs via ListSelfImproveRuns + WatchSelfImproveRun without ever writing
// progress, diffs, or summaries into session LLM message history.

import { useCallback, useEffect, useSyncExternalStore } from "react";
import type { MessageInitShape } from "@bufbuild/protobuf";
import { workspaces } from "./api";
import { showView } from "./events";
import type { SelfImproveEvent, SelfImproveRun, StartSelfImproveRequestSchema } from "./gen/blitz/v1/workspace_pb";
import { t } from "./i18n";
import { notify } from "./notify";

/** Polling fallback interval when no run stream is open. */
const pollMs = 15_000;

/** Snapshot state for a single workspace's SIFT runs (Implements: SIFTU-06). */
export interface SiftRunsState {
  runs: SelfImproveRun[];
  loaded: boolean;
  events: Record<string, SelfImproveEvent>;
}

/** Terminal notification callback fired when an active SIFT run finishes (Implements: SIFTU-06). */
export type SiftRunEndedListener = (workspace: string, run: SelfImproveRun) => void;

interface WorkspaceSlot {
  state: SiftRunsState;
  listeners: Set<() => void>;
  watchers: Map<string, AbortController>;
  timer?: ReturnType<typeof setTimeout>;
}

const emptyState: SiftRunsState = { runs: [], loaded: false, events: {} };
const slots = new Map<string, WorkspaceSlot>();
const endedListeners = new Set<SiftRunEndedListener>();

/** Returns whether a SIFT run is currently active/running (Implements: SIFTU-06). */
export function isSiftRunActive(run: Pick<SelfImproveRun, "active" | "status">): boolean {
  return Boolean(run.active) || run.status === "running" || run.status === "pending";
}

function slotFor(workspace: string): WorkspaceSlot {
  let slot = slots.get(workspace);
  if (!slot) {
    slot = { state: { runs: [], loaded: false, events: {} }, listeners: new Set(), watchers: new Map() };
    slots.set(workspace, slot);
  }
  return slot;
}

function emit(slot: WorkspaceSlot) {
  for (const f of slot.listeners) f();
}

function notifyEnded(workspace: string, run: SelfImproveRun) {
  for (const fn of endedListeners) fn(workspace, run);
}

function mergeRun(runs: SelfImproveRun[], run: SelfImproveRun): SelfImproveRun[] {
  const idx = runs.findIndex((r) => r.runId === run.runId);
  if (idx < 0) return [run, ...runs];
  const next = runs.slice();
  next[idx] = run;
  return next;
}

function applyRunUpdate(workspace: string, run: SelfImproveRun, event?: SelfImproveEvent) {
  const slot = slotFor(workspace);
  const prev = slot.state.runs.find((r) => r.runId === run.runId);
  const wasActive = prev ? isSiftRunActive(prev) : false;
  const nowActive = isSiftRunActive(run);
  const nextEvents = event ? { ...slot.state.events, [run.runId]: event } : run.progress ? { ...slot.state.events, [run.runId]: run.progress } : slot.state.events;
  slot.state = {
    runs: mergeRun(slot.state.runs, run),
    loaded: true,
    events: nextEvents,
  };
  emit(slot);
  if (wasActive && !nowActive) {
    notifyEnded(workspace, run);
  }
}

function applyRunList(workspace: string, nextRuns: SelfImproveRun[]) {
  const slot = slotFor(workspace);
  const prevById = new Map(slot.state.runs.map((r) => [r.runId, r]));
  const nextEvents = { ...slot.state.events };
  const newlyEnded: SelfImproveRun[] = [];
  for (const r of nextRuns) {
    if (r.progress) nextEvents[r.runId] = r.progress;
    const prev = prevById.get(r.runId);
    if (slot.state.loaded && prev && isSiftRunActive(prev) && !isSiftRunActive(r)) {
      newlyEnded.push(r);
    }
  }
  slot.state = { runs: nextRuns, loaded: true, events: nextEvents };
  emit(slot);
  for (const r of newlyEnded) notifyEnded(workspace, r);
  for (const r of nextRuns) {
    if (isSiftRunActive(r)) watchSiftRun(workspace, r.runId);
  }
}

/** Refreshes SIFT runs for workspace from ListSelfImproveRuns (Implements: SIFTU-06). */
export async function refreshSiftRuns(workspace: string): Promise<SelfImproveRun[]> {
  if (!workspace) return [];
  try {
    const r = await workspaces.listSelfImproveRuns({ workspace, limit: 20 });
    applyRunList(workspace, r.runs);
    return r.runs;
  } catch {
    return slotFor(workspace).state.runs;
  }
}

/** Attaches a live WatchSelfImproveRun stream for an active run (Implements: SIFTU-06). */
export function watchSiftRun(workspace: string, runId: string): void {
  if (!workspace || !runId) return;
  const slot = slotFor(workspace);
  if (slot.watchers.has(runId)) return;
  const ctl = new AbortController();
  slot.watchers.set(runId, ctl);
  void (async () => {
    try {
      for await (const msg of workspaces.watchSelfImproveRun({ workspace, runId }, { signal: ctl.signal })) {
        if (msg.run) applyRunUpdate(workspace, msg.run, msg.event);
        if (msg.done) break;
      }
    } catch {
      // Stream canceled or unavailable; poll/refresh will reconcile.
    } finally {
      if (slot.watchers.get(runId) === ctl) slot.watchers.delete(runId);
    }
  })();
}

/** Parameters accepted by startSiftRun (always launched with background: true). */
export type StartSiftParams = Omit<MessageInitShape<typeof StartSelfImproveRequestSchema>, "$typeName" | "workspace" | "background"> & {
  workspace: string;
};

/**
 * Starts a SIFT run in daemon-owned background mode (background: true), resolving as soon as the
 * initial run snapshot arrives while continuing to stream progress into the store (Implements: SIFTU-04, SIFTU-06, SIFTU-07).
 */
export async function startSiftRun(params: StartSiftParams): Promise<SelfImproveRun | undefined> {
  const { workspace } = params;
  const stream = workspaces.startSelfImprove({
    ...params,
    workspace,
    background: true,
  });
  const iter = stream[Symbol.asyncIterator]();
  const first = await iter.next();
  let initial: SelfImproveRun | undefined;
  if (!first.done && first.value.run) {
    initial = first.value.run;
    applyRunUpdate(workspace, first.value.run, first.value.event);
  }
  // Keep draining the stream asynchronously in the background store so live updates and
  // completion events arrive without blocking the caller or polluting chat history.
  if (!first.done && !first.value.done) {
    void (async () => {
      try {
        while (true) {
          const next = await iter.next();
          if (next.done) break;
          if (next.value.run) applyRunUpdate(workspace, next.value.run, next.value.event);
          if (next.value.done) break;
        }
      } catch {
        if (initial?.runId) watchSiftRun(workspace, initial.runId);
        else void refreshSiftRuns(workspace);
      }
    })();
  }
  return initial;
}

/** Stops an active SIFT run idempotently and updates the workspace store (Implements: SIFTU-06, SIFTU-10). */
export async function stopSiftRun(workspace: string, runId: string): Promise<SelfImproveRun | undefined> {
  const r = await workspaces.stopSelfImprove({ workspace, runId });
  if (r.run) applyRunUpdate(workspace, r.run);
  return r.run;
}

/** Deletes a SIFT run (stopping it first when force=true) and removes it from the workspace store. */
export async function deleteSiftRun(workspace: string, runId: string, force = false): Promise<{ stopped: boolean }> {
  const r = await workspaces.deleteSelfImproveRun({ workspace, runId, force });
  const slot = slotFor(workspace);
  const ctl = slot.watchers.get(runId);
  if (ctl) {
    ctl.abort();
    slot.watchers.delete(runId);
  }
  const nextEvents = { ...slot.state.events };
  delete nextEvents[runId];
  slot.state = {
    runs: slot.state.runs.filter((x) => x.runId !== runId),
    loaded: true,
    events: nextEvents,
  };
  emit(slot);
  return { stopped: Boolean(r.stopped) };
}

/** Subscribes to terminal SIFT run events (completed, budget_reached, stopped, failed; Implements: SIFTU-06). */
export function onSiftRunEnded(fn: SiftRunEndedListener): () => void {
  endedListeners.add(fn);
  return () => {
    endedListeners.delete(fn);
  };
}

function schedulePoll(workspace: string, slot: WorkspaceSlot) {
  clearTimeout(slot.timer);
  if (slot.listeners.size === 0) return;
  slot.timer = setTimeout(async () => {
    await refreshSiftRuns(workspace);
    schedulePoll(workspace, slot);
  }, pollMs);
}

/** Subscribes to the workspace-scoped SIFT run store (Implements: SIFTU-06). */
export function useSiftRuns(workspace: string): SiftRunsState & {
  activeRuns: SelfImproveRun[];
  refresh: () => Promise<SelfImproveRun[]>;
  start: (params: Omit<StartSiftParams, "workspace">) => Promise<SelfImproveRun | undefined>;
  stop: (runId: string) => Promise<SelfImproveRun | undefined>;
  remove: (runId: string, force?: boolean) => Promise<{ stopped: boolean }>;
  watch: (runId: string) => void;
} {
  const subscribe = useCallback(
    (listener: () => void) => {
      if (!workspace) return () => {};
      const slot = slotFor(workspace);
      slot.listeners.add(listener);
      if (slot.listeners.size === 1) {
        void refreshSiftRuns(workspace).then(() => schedulePoll(workspace, slot));
      }
      return () => {
        slot.listeners.delete(listener);
        if (slot.listeners.size === 0) {
          clearTimeout(slot.timer);
          for (const ctl of slot.watchers.values()) ctl.abort();
          slot.watchers.clear();
        }
      };
    },
    [workspace],
  );
  const getSnapshot = useCallback(() => (workspace ? slotFor(workspace).state : emptyState), [workspace]);
  const state = useSyncExternalStore(subscribe, getSnapshot);
  const activeRuns = state.runs.filter(isSiftRunActive);
  return {
    ...state,
    activeRuns,
    refresh: () => refreshSiftRuns(workspace),
    start: (params) => startSiftRun({ ...params, workspace }),
    stop: (runId) => stopSiftRun(workspace, runId),
    remove: (runId, force = false) => deleteSiftRun(workspace, runId, force),
    watch: (runId) => watchSiftRun(workspace, runId),
  };
}

/** Formats the completion/budget-cap alert copy for a finished SIFT run (Implements: SIFTU-06). */
export function siftEndedMessage(run: SelfImproveRun): { text: string; error: boolean } {
  const params = {
    run: run.runId,
    target: run.target || "habits",
    spent: (run.cost?.totalUsd ?? 0).toFixed(2),
    cap: (run.cost?.maxCostUsd ?? run.settings?.maxCostUsd ?? 5).toFixed(2),
  };
  if (run.status === "budget_reached" || run.stopReason === "budget_reached") {
    return { text: t("desktop.sift.budget_toast", params), error: false };
  }
  if (run.status === "stopped") {
    return { text: t("desktop.sift.stopped_toast", params), error: false };
  }
  if (run.status === "failed") {
    return { text: t("desktop.sift.failed_toast", params), error: true };
  }
  return { text: t("desktop.sift.completed_toast", params), error: false };
}

/**
 * Triggers completion and budget-cap snackbar (and optional desktop) notifications with a one-click
 * Review & Apply action opening Studio › Self-Improve (Implements: SIFTU-06).
 */
export function useSiftRunAlerts(
  workspace: string,
  snack: (text: string, opts?: { error?: boolean; action?: { label: string; run: () => void } }) => void,
) {
  useSiftRuns(workspace);
  useEffect(() => {
    if (!workspace) return;
    return onSiftRunEnded((ws, run) => {
      if (ws !== workspace) return;
      const { text, error } = siftEndedMessage(run);
      if (typeof document !== "undefined" && !document.hasFocus()) {
        notify(t("desktop.studio.sift"), text, workspace);
      }
      snack(text, {
        error,
        action: {
          label: t("desktop.sift.review_apply"),
          run: () => showView({ dir: workspace, view: "studio", studio: "sift", run: run.runId }),
        },
      });
    });
  }, [workspace, snack]);
}

/** Resets all in-memory SIFT run store state (intended for tests). */
export function resetSiftRunsForTest(): void {
  for (const slot of slots.values()) {
    clearTimeout(slot.timer);
    for (const ctl of slot.watchers.values()) ctl.abort();
    slot.watchers.clear();
  }
  slots.clear();
  endedListeners.clear();
}
