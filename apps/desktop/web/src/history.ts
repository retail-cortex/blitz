/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The chat history menu's rules: which saved sessions show for a search
// and a filter (chats or workers' runs), how they group into sidebar lifecycle
// sections (Pinned, Working, Active, Snoozed, Settled), and which can be
// ticked to delete (Implements: DESK-10, SES-62, SES-63, DSK-124).
import { timestampDate } from "@bufbuild/protobuf/wkt";
import type { SessionInfo, SkillUsageSummary } from "./gen/blitz/v1/session_pb";

/** Maximum number of skill pills shown inline per session row before a +N overflow badge. */
export const MAX_INLINE_SKILL_PILLS = 3;

/** Clamps a skill type number into the canonical 1 | 2 | 3 identifier. */
export function normalizeSkillType(skillType: number): 1 | 2 | 3 {
  if (skillType === 3) return 3;
  if (skillType === 2) return 2;
  return 1;
}

/** Splits a session's applied skills into inline pills and a +N overflow count. */
export function partitionSessionSkills<T>(skills: readonly T[] | undefined, max = MAX_INLINE_SKILL_PILLS): { visible: T[]; overflow: number } {
  if (!skills || skills.length === 0) return { visible: [], overflow: 0 };
  const limit = Math.max(0, max);
  return {
    visible: skills.slice(0, limit),
    overflow: Math.max(0, skills.length - limit),
  };
}

/** What the history shows: every session, chats, or workers' runs. */
export type HistoryFilter = "all" | "chats" | "workers";

/** Sidebar lifecycle group buckets, in display order (Implements: DESK-10, DSK-124). */
export type LifecycleGroup = "pinned" | "working" | "active" | "snoozed" | "settled";

/** Canonical display order for sidebar lifecycle sections. */
export const LIFECYCLE_GROUPS: readonly LifecycleGroup[] = ["pinned", "working", "active", "snoozed", "settled"];

/** Runtime signals used to classify sessions into sidebar lifecycle sections. */
export interface HistoryGroupContext {
  /** Sessions currently running an interactive turn. */
  runningSessions?: ReadonlySet<string>;
  /** Sessions waiting for user approval or question input. */
  waitingSessions?: ReadonlySet<string>;
  /** Sessions with an active background run. */
  backgroundSessions?: ReadonlySet<string>;
  /** Reference clock for evaluating snooze_until expiry (defaults to now). */
  now?: Date;
}

/** One non-empty collapsible section in the history list. */
export interface HistoryGroup<T> {
  kind: LifecycleGroup;
  items: T[];
}

/** Quick snooze presets exposed in the row lifecycle menu. */
export type SnoozePreset = "1h" | "tomorrow" | "clear";

/** Whether a session is a worker's run (its origin, from the service). */
export const isWorkerRun = (s: Pick<SessionInfo, "origin">): boolean => s.origin === "worker";

/**
 * Reports whether a session is currently snoozed (lifecycle === "snoozed" and
 * snooze_until has not yet passed; Implements: DESK-10, SES-62).
 */
export function isSnoozeActive(s: Pick<SessionInfo, "lifecycle" | "snoozeUntil">, now: Date = new Date()): boolean {
  if (s.lifecycle !== "snoozed") return false;
  if (!s.snoozeUntil) return true;
  return timestampDate(s.snoozeUntil).getTime() > now.getTime();
}

/**
 * Classifies a session into its sidebar lifecycle section
 * (Implements: DESK-10, SES-62, SES-63, DSK-124).
 *
 * Precedence:
 * 1. Pinned (`s.pinned`)
 * 2. Working (running turn, waiting approval/question, active background run, or watched PR)
 * 3. Settled (`s.lifecycle === "settled"`)
 * 4. Snoozed (`isSnoozeActive(s, now)`)
 * 5. Active (everything else, including expired snoozes)
 */
export function sessionGroup(
  s: Pick<SessionInfo, "id" | "pinned" | "lifecycle" | "snoozeUntil" | "watchPr">,
  ctx: HistoryGroupContext = {},
): LifecycleGroup {
  if (s.pinned) return "pinned";
  const working =
    !!ctx.runningSessions?.has(s.id) ||
    !!ctx.waitingSessions?.has(s.id) ||
    !!ctx.backgroundSessions?.has(s.id) ||
    !!s.watchPr;
  if (working) return "working";
  if (s.lifecycle === "settled") return "settled";
  if (isSnoozeActive(s, ctx.now)) return "snoozed";
  return "active";
}

/**
 * Groups filtered sessions into non-empty lifecycle sections in canonical order,
 * preserving each section's relative item order (Implements: DESK-10, DSK-124).
 */
export function groupHistory<T extends Pick<SessionInfo, "id" | "pinned" | "lifecycle" | "snoozeUntil" | "watchPr">>(
  list: T[],
  ctx: HistoryGroupContext = {},
): HistoryGroup<T>[] {
  const buckets: Record<LifecycleGroup, T[]> = {
    pinned: [],
    working: [],
    active: [],
    snoozed: [],
    settled: [],
  };
  for (const item of list) {
    buckets[sessionGroup(item, ctx)].push(item);
  }
  return LIFECYCLE_GROUPS.filter((kind) => buckets[kind].length > 0).map((kind) => ({
    kind,
    items: buckets[kind],
  }));
}

/** Computes the target wake Date for a snooze preset (undefined when clearing). */
export function snoozeTarget(preset: SnoozePreset, now: Date = new Date()): Date | undefined {
  if (preset === "clear") return undefined;
  if (preset === "1h") return new Date(now.getTime() + 60 * 60 * 1000);
  const next = new Date(now);
  next.setDate(next.getDate() + 1);
  next.setHours(9, 0, 0, 0);
  return next;
}

/**
 * The sessions a filter and a search show, in the list's order. Every word
 * of the search must appear, in any case, in the title, the snapshot's
 * name, the agent, or any applied skill name.
 */
export function filterHistory<
  T extends Pick<SessionInfo, "title" | "snapshot" | "agent" | "origin"> & {
    skills?: readonly Pick<SkillUsageSummary, "name">[];
  },
>(list: T[], filter: HistoryFilter, query: string): T[] {
  const words = query.toLocaleLowerCase().split(/\s+/).filter(Boolean);
  return list.filter((s) => {
    if (filter === "chats" && isWorkerRun(s)) return false;
    if (filter === "workers" && !isWorkerRun(s)) return false;
    const skillNames = s.skills?.map((sk) => sk.name).join(" ") ?? "";
    const text = `${s.title} ${s.snapshot} ${s.agent} ${skillNames}`.toLocaleLowerCase();
    return words.every((w) => text.includes(w));
  });
}

/** How many sessions each filter has, for its label. */
export function historyCounts(list: Pick<SessionInfo, "origin">[]): Record<HistoryFilter, number> {
  const workers = list.filter(isWorkerRun).length;
  return { all: list.length, chats: list.length - workers, workers };
}

/**
 * The ticked sessions still listed that can be deleted: never the chat in
 * view (start or load another first).
 */
export function deletable<T extends Pick<SessionInfo, "id">>(list: T[], ticked: ReadonlySet<string>, current?: string): T[] {
  return list.filter((s) => ticked.has(s.id) && s.id !== current);
}

/**
 * Ticking "all shown": every shown session but the current one is ticked,
 * or, when all of them already are, none of them.
 */
export function toggleAll(shown: Pick<SessionInfo, "id">[], ticked: ReadonlySet<string>, current?: string): Set<string> {
  const ids = shown.map((s) => s.id).filter((id) => id !== current);
  const next = new Set(ticked);
  const all = ids.length > 0 && ids.every((id) => ticked.has(id));
  for (const id of ids) {
    if (all) next.delete(id);
    else next.add(id);
  }
  return next;
}
