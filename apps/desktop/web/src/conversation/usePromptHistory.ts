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

// Per-session composer prompt & command history with Up/Down arrow navigation.
import { useCallback, useEffect, useRef, useState } from "react";
import type { Message } from "../gen/blitz/v1/session_pb";
import { splitAttachments } from "../turns";

/** Maximum number of prompt & command history entries persisted per session. */
export const maxPromptHistory = 200;

/** Minimal session message shape needed to extract user-authored prompts. */
export type SessionHistoryMessage = Pick<Message, "role" | "kind" | "text">;

/** Normalizes CRLF and lone CR line endings to LF. */
export function normalizePromptHistoryEntry(entry: string): string {
  return entry.replace(/\r\n?/g, "\n");
}

/** Local storage key for a session's prompt & command history. */
export function historyStorageKey(dir: string, sessionId: string): string {
  return `blitz:prompt-history:${dir}:${sessionId}`;
}

/**
 * Normalizes line endings, drops blank/whitespace-only entries and consecutive
 * duplicates, and retains at most the newest `limit` entries.
 */
export function sanitizeHistoryEntries(entries: readonly string[], limit = maxPromptHistory): string[] {
  const cap = limit > 0 ? limit : maxPromptHistory;
  const out: string[] = [];
  for (const raw of entries) {
    const norm = normalizePromptHistoryEntry(raw);
    if (!norm.trim()) continue;
    if (out.length > 0 && out[out.length - 1] === norm) continue;
    out.push(norm);
  }
  return out.length > cap ? out.slice(-cap) : out;
}

function defaultStorage(): Storage | undefined {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage;
  } catch {
    return undefined;
  }
}

/** Loads persisted prompt & command history for `(dir, sessionId)` from localStorage. */
export function loadPromptHistory(
  dir: string,
  sessionId: string,
  storage: Storage | undefined = defaultStorage(),
): string[] {
  if (!dir || !sessionId || !storage) return [];
  try {
    const raw = storage.getItem(historyStorageKey(dir, sessionId));
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return sanitizeHistoryEntries(parsed.filter((x): x is string => typeof x === "string"));
  } catch {
    return [];
  }
}

/** Saves prompt & command history for `(dir, sessionId)` to localStorage (capped at 200 entries). */
export function savePromptHistory(
  dir: string,
  sessionId: string,
  entries: readonly string[],
  storage: Storage | undefined = defaultStorage(),
): void {
  if (!dir || !sessionId || !storage) return;
  try {
    const clean = sanitizeHistoryEntries(entries);
    if (clean.length === 0) {
      storage.removeItem(historyStorageKey(dir, sessionId));
      return;
    }
    storage.setItem(historyStorageKey(dir, sessionId), JSON.stringify(clean));
  } catch {
    // storage full or unavailable
  }
}

/**
 * Extracts user-authored prompts from `SessionInfo.messages` (`role === "user"`
 * and `kind === "" || kind === "steer"`), excluding system-injected `"hook"`,
 * `"plan"`, `"task"`, and other non-typed messages.
 */
export function extractSessionPrompts(messages: readonly SessionHistoryMessage[]): string[] {
  const prompts: string[] = [];
  for (const msg of messages) {
    if (msg.role !== "user") continue;
    if (msg.kind !== "" && msg.kind !== "steer") continue;
    const text = msg.kind === "" ? splitAttachments(msg.text).text : msg.text;
    prompts.push(text);
  }
  return sanitizeHistoryEntries(prompts);
}

/**
 * Merges locally persisted history (which includes `/slash` and `!shell`
 * commands absent from LLM transcripts) with prompts loaded from the session
 * transcript, preserving relative order and deduplicating consecutive repeats.
 */
export function mergeSessionHistory(
  persisted: readonly string[],
  sessionPrompts: readonly string[],
  limit = maxPromptHistory,
): string[] {
  const cleanPersisted = sanitizeHistoryEntries(persisted, limit);
  const cleanSession = sanitizeHistoryEntries(sessionPrompts, limit);
  if (cleanPersisted.length === 0) return cleanSession;
  if (cleanSession.length === 0) return cleanPersisted;

  const merged: string[] = [];
  let pIdx = 0;
  for (const prompt of cleanSession) {
    const found = cleanPersisted.indexOf(prompt, pIdx);
    if (found !== -1) {
      for (let i = pIdx; i <= found; i++) merged.push(cleanPersisted[i]);
      pIdx = found + 1;
    } else {
      merged.push(prompt);
    }
  }
  for (let i = pIdx; i < cleanPersisted.length; i++) merged.push(cleanPersisted[i]);
  return sanitizeHistoryEntries(merged, limit);
}

/**
 * Pure navigator tracking history entries, cursor position, browsing flag, and
 * the unsent draft snapshot while stepping with Up/Down arrows.
 */
export class PromptHistoryNavigator {
  private entries: string[];
  private cursor: number;
  private browsing = false;
  private savedDraft = "";
  private readonly limit: number;

  constructor(initialEntries: readonly string[] = [], limit = maxPromptHistory) {
    this.limit = limit > 0 ? limit : maxPromptHistory;
    this.entries = sanitizeHistoryEntries(initialEntries, this.limit);
    this.cursor = this.entries.length;
  }

  /** Whether the navigator is currently positioned on a recalled history entry. */
  get isBrowsing(): boolean {
    return this.browsing;
  }

  /** Snapshot of stored history entries, oldest first. */
  get items(): readonly string[] {
    return this.entries;
  }

  /** Replaces stored entries and resets browsing state. */
  replace(entries: readonly string[]): string[] {
    this.entries = sanitizeHistoryEntries(entries, this.limit);
    this.reset();
    return [...this.entries];
  }

  /** Appends a submitted entry (skipping blanks and consecutive duplicates) and resets browsing. */
  push(entry: string): boolean {
    const norm = normalizePromptHistoryEntry(entry);
    this.reset();
    if (!norm.trim()) return false;
    if (this.entries.length > 0 && this.entries[this.entries.length - 1] === norm) return false;
    this.entries.push(norm);
    if (this.entries.length > this.limit) {
      this.entries = this.entries.slice(-this.limit);
    }
    return true;
  }

  /**
   * Steps backward to an older history entry. On the first step, snapshots
   * `currentDraft` so stepping back forward with `next()` restores it.
   */
  prev(currentDraft: string): string | null {
    if (this.entries.length === 0) return null;
    if (!this.browsing) {
      this.savedDraft = currentDraft;
      this.browsing = true;
      this.cursor = this.entries.length - 1;
      return this.entries[this.cursor];
    }
    if (this.cursor <= 0) return null;
    this.cursor -= 1;
    return this.entries[this.cursor];
  }

  /**
   * Steps forward to a newer history entry, restoring the snapshotted draft
   * and exiting browsing mode once stepping past the newest entry.
   */
  next(): string | null {
    if (!this.browsing) return null;
    this.cursor += 1;
    if (this.cursor >= this.entries.length) {
      const draft = this.savedDraft;
      this.reset();
      return draft;
    }
    return this.entries[this.cursor];
  }

  /** Exits browsing mode and discards any snapshotted draft. */
  reset(): void {
    this.cursor = this.entries.length;
    this.browsing = false;
    this.savedDraft = "";
  }
}

/**
 * Manages per-session prompt & command history in localStorage, seeding from
 * loaded session messages and exposing Up/Down navigation callbacks.
 */
export function usePromptHistory(dir: string, sessionId: string) {
  const dirRef = useRef(dir);
  dirRef.current = dir;
  const sessionIdRef = useRef(sessionId);
  sessionIdRef.current = sessionId;

  const cacheRef = useRef<Map<string, string[]>>(new Map());
  const navRef = useRef<PromptHistoryNavigator | null>(null);
  if (navRef.current === null) {
    const initial = loadPromptHistory(dir, sessionId);
    if (dir && sessionId) cacheRef.current.set(historyStorageKey(dir, sessionId), initial);
    navRef.current = new PromptHistoryNavigator(initial);
  }
  const [isBrowsing, setIsBrowsing] = useState(false);

  useEffect(() => {
    const key = dir && sessionId ? historyStorageKey(dir, sessionId) : "";
    const entries = key ? (cacheRef.current.get(key) ?? loadPromptHistory(dir, sessionId)) : [];
    if (key) cacheRef.current.set(key, entries);
    navRef.current!.replace(entries);
    setIsBrowsing(false);
  }, [dir, sessionId]);

  const seed = useCallback((targetSessionId: string, messages: readonly SessionHistoryMessage[]) => {
    const activeDir = dirRef.current;
    if (!activeDir || !targetSessionId) return;
    const key = historyStorageKey(activeDir, targetSessionId);
    const persisted = cacheRef.current.get(key) ?? loadPromptHistory(activeDir, targetSessionId);
    const merged = mergeSessionHistory(persisted, extractSessionPrompts(messages));
    cacheRef.current.set(key, merged);
    savePromptHistory(activeDir, targetSessionId, merged);
    if (targetSessionId === sessionIdRef.current) {
      navRef.current!.replace(merged);
      setIsBrowsing(false);
    }
  }, []);

  const record = useCallback((entry: string) => {
    const nav = navRef.current!;
    const added = nav.push(entry);
    setIsBrowsing(false);
    const activeDir = dirRef.current;
    const activeSessionId = sessionIdRef.current;
    if (added && activeDir && activeSessionId) {
      const items = [...nav.items];
      cacheRef.current.set(historyStorageKey(activeDir, activeSessionId), items);
      savePromptHistory(activeDir, activeSessionId, items);
    }
  }, []);

  const prev = useCallback((currentDraft: string): string | null => {
    const nav = navRef.current!;
    const recalled = nav.prev(currentDraft);
    setIsBrowsing(nav.isBrowsing);
    return recalled;
  }, []);

  const next = useCallback((): string | null => {
    const nav = navRef.current!;
    const recalled = nav.next();
    setIsBrowsing(nav.isBrowsing);
    return recalled;
  }, []);

  const reset = useCallback(() => {
    const nav = navRef.current!;
    nav.reset();
    setIsBrowsing(false);
  }, []);

  return {
    record,
    prev,
    next,
    reset,
    isBrowsing,
    seed,
  };
}
