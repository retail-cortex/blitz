// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// React hook managing workspace and global scratch lists with live WatchScratches
// streaming and CRUD/transfer/promote mutations (Implements: SCR-01..SCR-10).
import { useCallback, useEffect, useRef, useState } from "react";
import { scratches } from "../api";
import { message } from "../errors";
import {
  ScratchScope,
  WatchScratchesResponse_EventType,
  type ScratchEntry,
  type ScratchRef,
  type WatchScratchesResponse,
} from "../gen/blitz/v1/scratch_pb";
import { replaceScratchExtension } from "./scratchTabs";

const encoder = new TextEncoder();
const watchRetryMs = 2000;

/** State and operations for workspace and global scratches (Implements: SCR-01..SCR-10). */
export interface ScratchesModel {
  dir: string;
  workspace: ScratchEntry[];
  global: ScratchEntry[];
  loading: boolean;
  error: string;
  refresh: () => Promise<void>;
  create: (scope: ScratchScope, ext: string, initialContent?: string) => Promise<ScratchEntry>;
  createBuffer: (scope: ScratchScope, opts?: { initialContent?: string; overwrite?: boolean }) => Promise<ScratchEntry>;
  rename: (ref: ScratchRef, newName: string) => Promise<ScratchEntry>;
  changeType: (ref: ScratchRef, ext: string) => Promise<ScratchEntry>;
  remove: (ref: ScratchRef) => Promise<void>;
  transfer: (source: ScratchRef, targetScope: ScratchScope, copyOnly: boolean) => Promise<ScratchEntry>;
  promote: (ref: ScratchRef, targetRelativePath: string, copyOnly: boolean) => Promise<string>;
}

/** Options for useScratches. */
export interface UseScratchesOptions {
  /** Called when WatchScratches streams a real CREATED/UPDATED/DELETED event. */
  onEvent?: (ev: WatchScratchesResponse) => void;
  /** Retry delay for watch stream reconnects (default 2000ms). */
  retryMs?: number;
}

function entryTimeMs(e: ScratchEntry): number {
  return Number(e.updatedAt?.seconds ?? 0n) * 1000 + Math.floor((e.updatedAt?.nanos ?? 0) / 1e6);
}

function upsertEntry(list: ScratchEntry[], next: ScratchEntry): ScratchEntry[] {
  const name = next.ref?.name;
  if (!name) return list;
  const filtered = list.filter((e) => e.ref?.name !== name);
  const merged = [next, ...filtered];
  merged.sort((a, b) => entryTimeMs(b) - entryTimeMs(a) || (a.ref?.name ?? "").localeCompare(b.ref?.name ?? ""));
  return merged;
}

function removeEntry(list: ScratchEntry[], name: string): ScratchEntry[] {
  return list.filter((e) => e.ref?.name !== name);
}

/**
 * Loads workspace and global scratches, subscribes to WatchScratches for live
 * sync with CLI/external edits, and provides CRUD/transfer/promote helpers.
 * Handles project-less mode (dir === "") by fetching only Global scratches.
 * Implements: SCR-01..SCR-10.
 */
export function useScratches(dir: string, options: UseScratchesOptions = {}): ScratchesModel {
  const [workspace, setWorkspace] = useState<ScratchEntry[]>([]);
  const [global, setGlobal] = useState<ScratchEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const dirRef = useRef(dir);
  dirRef.current = dir;
  const onEventRef = useRef(options.onEvent);
  onEventRef.current = options.onEvent;
  const retryMs = options.retryMs ?? watchRetryMs;

  const applyEvent = useCallback((ev: WatchScratchesResponse) => {
    const entry = ev.entry;
    const ref = entry?.ref;
    if (!entry || !ref || ev.type === WatchScratchesResponse_EventType.UNSPECIFIED) return;
    if (ref.scope === ScratchScope.GLOBAL) {
      if (ev.type === WatchScratchesResponse_EventType.DELETED) setGlobal((xs) => removeEntry(xs, ref.name));
      else setGlobal((xs) => upsertEntry(xs, entry));
    } else if (ref.scope === ScratchScope.WORKSPACE && (!ref.workspaceId || ref.workspaceId === dirRef.current)) {
      if (ev.type === WatchScratchesResponse_EventType.DELETED) setWorkspace((xs) => removeEntry(xs, ref.name));
      else setWorkspace((xs) => upsertEntry(xs, entry));
    }
  }, []);

  const refresh = useCallback(async () => {
    if (!scratches?.listScratches) {
      setWorkspace([]);
      setGlobal([]);
      setLoading(false);
      return;
    }
    const targetDir = dir;
    setLoading(true);
    try {
      const [wsRes, globRes] = await Promise.all([
        targetDir
          ? scratches.listScratches({ scope: ScratchScope.WORKSPACE, workspaceId: targetDir })
          : Promise.resolve({ entries: [] as ScratchEntry[] }),
        scratches.listScratches({ scope: ScratchScope.GLOBAL, workspaceId: "" }),
      ]);
      if (dirRef.current !== targetDir) return;
      setWorkspace(wsRes.entries);
      setGlobal(globRes.entries);
      setError("");
    } catch (e) {
      if (dirRef.current !== targetDir) return;
      setError(message(e));
    } finally {
      if (dirRef.current === targetDir) setLoading(false);
    }
  }, [dir]);

  useEffect(() => {
    setWorkspace([]);
    void refresh();
  }, [refresh]);

  useEffect(() => {
    if (!scratches?.watchScratches) return;
    const ctl = new AbortController();
    const targetDir = dir;
    void (async () => {
      while (!ctl.signal.aborted) {
        try {
          for await (const ev of scratches.watchScratches({ workspaceId: targetDir }, { signal: ctl.signal })) {
            if (ctl.signal.aborted || dirRef.current !== targetDir) return;
            if (!ev.entry?.ref || ev.type === WatchScratchesResponse_EventType.UNSPECIFIED) continue;
            applyEvent(ev);
            onEventRef.current?.(ev);
          }
        } catch {
          // Stream closed or service restarted; retry shortly unless aborted.
        }
        if (ctl.signal.aborted) return;
        await new Promise((r) => setTimeout(r, retryMs));
      }
    })();
    return () => ctl.abort();
  }, [dir, applyEvent, retryMs]);

  const create = useCallback(
    async (scope: ScratchScope, ext: string, initialContent = ""): Promise<ScratchEntry> => {
      const targetScope = scope === ScratchScope.WORKSPACE && !dirRef.current ? ScratchScope.GLOBAL : scope;
      const wsId = targetScope === ScratchScope.WORKSPACE ? dirRef.current : "";
      const res = await scratches.createScratch({
        scope: targetScope,
        workspaceId: wsId,
        extension: ext,
        initialContent: initialContent ? encoder.encode(initialContent) : new Uint8Array(),
        buffer: false,
        overwrite: false,
      });
      const entry = res.entry!;
      if (entry.ref?.scope === ScratchScope.GLOBAL) setGlobal((xs) => upsertEntry(xs, entry));
      else setWorkspace((xs) => upsertEntry(xs, entry));
      return entry;
    },
    [],
  );

  const createBuffer = useCallback(
    async (scope: ScratchScope, opts: { initialContent?: string; overwrite?: boolean } = {}): Promise<ScratchEntry> => {
      const targetScope = scope === ScratchScope.WORKSPACE && !dirRef.current ? ScratchScope.GLOBAL : scope;
      const wsId = targetScope === ScratchScope.WORKSPACE ? dirRef.current : "";
      const res = await scratches.createScratch({
        scope: targetScope,
        workspaceId: wsId,
        extension: "txt",
        initialContent: opts.initialContent ? encoder.encode(opts.initialContent) : new Uint8Array(),
        buffer: true,
        overwrite: Boolean(opts.overwrite),
      });
      const entry = res.entry!;
      if (entry.ref?.scope === ScratchScope.GLOBAL) setGlobal((xs) => upsertEntry(xs, entry));
      else setWorkspace((xs) => upsertEntry(xs, entry));
      return entry;
    },
    [],
  );

  const rename = useCallback(async (ref: ScratchRef, newName: string): Promise<ScratchEntry> => {
    const res = await scratches.renameScratch({ ref, newName });
    const entry = res.entry!;
    if (ref.scope === ScratchScope.GLOBAL) {
      setGlobal((xs) => upsertEntry(removeEntry(xs, ref.name), entry));
    } else {
      setWorkspace((xs) => upsertEntry(removeEntry(xs, ref.name), entry));
    }
    return entry;
  }, []);

  const changeType = useCallback(
    async (ref: ScratchRef, ext: string): Promise<ScratchEntry> => {
      const nextName = replaceScratchExtension(ref.name, ext);
      if (nextName === ref.name) {
        const res = await scratches.readScratch({ ref });
        return res.entry!;
      }
      return rename(ref, nextName);
    },
    [rename],
  );

  const remove = useCallback(async (ref: ScratchRef): Promise<void> => {
    await scratches.deleteScratch({ ref });
    if (ref.scope === ScratchScope.GLOBAL) setGlobal((xs) => removeEntry(xs, ref.name));
    else setWorkspace((xs) => removeEntry(xs, ref.name));
  }, []);

  const transfer = useCallback(
    async (source: ScratchRef, targetScope: ScratchScope, copyOnly: boolean): Promise<ScratchEntry> => {
      const targetWorkspaceId = targetScope === ScratchScope.WORKSPACE ? dirRef.current : "";
      const res = await scratches.transferScratch({ source, targetScope, targetWorkspaceId, copyOnly });
      const entry = res.entry!;
      if (targetScope === ScratchScope.GLOBAL) setGlobal((xs) => upsertEntry(xs, entry));
      else setWorkspace((xs) => upsertEntry(xs, entry));
      if (!copyOnly) {
        if (source.scope === ScratchScope.GLOBAL) setGlobal((xs) => removeEntry(xs, source.name));
        else setWorkspace((xs) => removeEntry(xs, source.name));
      }
      return entry;
    },
    [],
  );

  const promote = useCallback(async (ref: ScratchRef, targetRelativePath: string, copyOnly: boolean): Promise<string> => {
    const res = await scratches.promoteScratch({
      ref,
      workspaceId: dirRef.current,
      targetRelativePath,
      copyOnly,
    });
    if (!copyOnly) {
      if (ref.scope === ScratchScope.GLOBAL) setGlobal((xs) => removeEntry(xs, ref.name));
      else setWorkspace((xs) => removeEntry(xs, ref.name));
    }
    return res.workspaceRelativePath;
  }, []);

  return {
    dir,
    workspace,
    global,
    loading,
    error,
    refresh,
    create,
    createBuffer,
    rename,
    changeType,
    remove,
    transfer,
    promote,
  };
}
