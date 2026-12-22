// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// In-memory fake ScratchService for ?fake development mode and unit tests
// (Implements: SCR-01..SCR-10).
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError, type ServiceImpl } from "@connectrpc/connect";
import {
  ScratchEntrySchema,
  ScratchRefSchema,
  ScratchScope,
  ScratchService,
  WatchScratchesResponseSchema,
  WatchScratchesResponse_EventType,
  type ScratchEntry,
  type ScratchRef,
  type WatchScratchesResponse,
} from "../gen/blitz/v1/scratch_pb";
import { ErrorInfoSchema } from "../gen/blitz/v1/turn_pb";
import { extensionFromPath, languageIdForExtension } from "../files/scratchTabs";

interface StoredScratch {
  scope: ScratchScope;
  workspaceId: string;
  name: string;
  content: Uint8Array;
  updatedAt: Date;
}

/** Seed entry for configuring fakeScratchService in tests or ?fake mode. */
export interface FakeScratchSeed {
  scope: ScratchScope;
  workspaceId?: string;
  name: string;
  content: string | Uint8Array;
  updatedAt?: Date;
}

/** Options configuring fakeScratchService. */
export interface FakeScratchServiceOptions {
  /** Initial scratch entries to populate in memory. */
  initial?: FakeScratchSeed[];
  /** Callback invoked when a scratch is promoted into a workspace repository. */
  onPromote?: (workspaceId: string, relativePath: string, content: Uint8Array) => void;
}

const encoder = new TextEncoder();
const maxBuffers = 5;

function toBytes(v: string | Uint8Array | undefined): Uint8Array {
  if (!v) return new Uint8Array();
  return typeof v === "string" ? encoder.encode(v) : new Uint8Array(v);
}

function connectErr(code: Code, reason: string, message: string, metadata: Record<string, string> = {}): ConnectError {
  const err = new ConnectError(message, code);
  err.details.push({ desc: ErrorInfoSchema, value: create(ErrorInfoSchema, { reason, metadata }) });
  return err;
}

function fakeInvalid(message: string, reason = "INVALID_ARGUMENT"): ConnectError {
  return connectErr(Code.InvalidArgument, reason, message);
}

function validateName(name: string) {
  if (!name || name === "." || name === ".." || /[\\/\0]/.test(name)) {
    throw fakeInvalid(`invalid scratch name: ${name}`);
  }
}

function validateScope(scope: ScratchScope, workspaceId: string) {
  if (scope !== ScratchScope.WORKSPACE && scope !== ScratchScope.GLOBAL) {
    throw fakeInvalid(`invalid scratch scope: ${scope}`);
  }
  if (scope === ScratchScope.WORKSPACE && !workspaceId) {
    throw fakeInvalid("workspace_id is required for workspace scratches", "INVALID_WORKSPACE");
  }
}

function toEntry(s: StoredScratch): ScratchEntry {
  const ext = extensionFromPath(s.name);
  const wsId = s.scope === ScratchScope.WORKSPACE ? s.workspaceId : "";
  const path =
    s.scope === ScratchScope.GLOBAL
      ? `/home/me/.blitz/scratches/${s.name}`
      : `/home/me/.blitz/workspaces/${encodeURIComponent(wsId)}/scratches/${s.name}`;
  return create(ScratchEntrySchema, {
    ref: create(ScratchRefSchema, {
      scope: s.scope,
      workspaceId: wsId,
      name: s.name,
    }),
    extension: ext,
    languageId: languageIdForExtension(ext),
    sizeBytes: BigInt(s.content.byteLength),
    updatedAt: timestampFromDate(s.updatedAt),
    path,
  });
}

function scratchKey(scope: ScratchScope, workspaceId: string, name: string): string {
  return scope === ScratchScope.GLOBAL ? `global:${name}` : `workspace:${workspaceId}:${name}`;
}

/** Returns an in-memory ConnectRPC ScratchService implementation with WatchScratches streaming. */
export function fakeScratchService(options: FakeScratchServiceOptions = {}): ServiceImpl<typeof ScratchService> & {
  /** Emits an external watch event directly (useful in tests). */
  emitExternal: (type: WatchScratchesResponse_EventType, entry: ScratchEntry) => void;
} {
  const store = new Map<string, StoredScratch>();
  const watchers = new Set<{ workspaceId: string; push: (ev: WatchScratchesResponse) => void }>();

  for (const seed of options.initial ?? []) {
    const wsId = seed.scope === ScratchScope.WORKSPACE ? (seed.workspaceId ?? "") : "";
    store.set(scratchKey(seed.scope, wsId, seed.name), {
      scope: seed.scope,
      workspaceId: wsId,
      name: seed.name,
      content: toBytes(seed.content),
      updatedAt: seed.updatedAt ?? new Date(),
    });
  }

  const broadcast = (type: WatchScratchesResponse_EventType, entry: ScratchEntry) => {
    const ev = create(WatchScratchesResponseSchema, { type, entry });
    for (const w of watchers) {
      const scope = entry.ref?.scope;
      const wsId = entry.ref?.workspaceId ?? "";
      if (scope === ScratchScope.GLOBAL || (scope === ScratchScope.WORKSPACE && w.workspaceId === wsId)) {
        w.push(ev);
      }
    }
  };

  const getStored = (ref: ScratchRef | undefined): StoredScratch => {
    if (!ref) throw fakeInvalid("scratch ref is required");
    validateScope(ref.scope, ref.workspaceId);
    validateName(ref.name);
    const key = scratchKey(ref.scope, ref.workspaceId, ref.name);
    const hit = store.get(key);
    if (!hit) throw connectErr(Code.NotFound, "FILE_NOT_FOUND", `scratch ${ref.name} not found`);
    return hit;
  };

  return {
    emitExternal: broadcast,

    listScratches: ({ scope, workspaceId }) => {
      validateScope(scope, workspaceId);
      const entries: ScratchEntry[] = [];
      for (const s of store.values()) {
        if (s.scope !== scope) continue;
        if (scope === ScratchScope.WORKSPACE && s.workspaceId !== workspaceId) continue;
        entries.push(toEntry(s));
      }
      entries.sort((a, b) => {
        const at = Number(a.updatedAt?.seconds ?? 0n) * 1e9 + (a.updatedAt?.nanos ?? 0);
        const bt = Number(b.updatedAt?.seconds ?? 0n) * 1e9 + (b.updatedAt?.nanos ?? 0);
        if (bt !== at) return bt - at;
        return (a.ref?.name ?? "").localeCompare(b.ref?.name ?? "");
      });
      return { entries };
    },

    createScratch: ({ scope, workspaceId, extension, initialContent, buffer, overwrite }) => {
      validateScope(scope, workspaceId);
      const wsId = scope === ScratchScope.WORKSPACE ? workspaceId : "";
      const bytes = toBytes(initialContent);

      if (buffer) {
        // Implements: SCR-10 — rotating buffer_1.txt..buffer_5.txt.
        for (let i = 1; i <= maxBuffers; i++) {
          const name = `buffer_${i}.txt`;
          const key = scratchKey(scope, wsId, name);
          if (!store.has(key)) {
            const item: StoredScratch = { scope, workspaceId: wsId, name, content: bytes, updatedAt: new Date() };
            store.set(key, item);
            const entry = toEntry(item);
            broadcast(WatchScratchesResponse_EventType.CREATED, entry);
            return { entry };
          }
        }
        const rotateName = "buffer_1.txt";
        const rotateKey = scratchKey(scope, wsId, rotateName);
        const existing = store.get(rotateKey);
        if (existing && existing.content.byteLength > 0 && !overwrite) {
          throw connectErr(Code.FailedPrecondition, "BUFFER_NON_EMPTY", `${rotateName} is non-empty`, { buffer: rotateName });
        }
        const rotated: StoredScratch = { scope, workspaceId: wsId, name: rotateName, content: bytes, updatedAt: new Date() };
        store.set(rotateKey, rotated);
        const entry = toEntry(rotated);
        broadcast(WatchScratchesResponse_EventType.UPDATED, entry);
        return { entry };
      }

      // Implements: SCR-03 — auto-numbered scratch[_N].<ext>.
      const normExt = extension.trim().replace(/^\.+/, "").toLowerCase() || "txt";
      if (!/^[a-z0-9][a-z0-9_+-]*$/.test(normExt)) {
        throw fakeInvalid(`invalid extension: ${extension}`);
      }
      let name = `scratch.${normExt}`;
      for (let n = 0; ; n++) {
        name = n === 0 ? `scratch.${normExt}` : `scratch_${n}.${normExt}`;
        if (!store.has(scratchKey(scope, wsId, name))) break;
      }
      const item: StoredScratch = { scope, workspaceId: wsId, name, content: bytes, updatedAt: new Date() };
      store.set(scratchKey(scope, wsId, name), item);
      const entry = toEntry(item);
      broadcast(WatchScratchesResponse_EventType.CREATED, entry);
      return { entry };
    },

    readScratch: ({ ref }) => {
      const item = getStored(ref);
      return { entry: toEntry(item), content: new Uint8Array(item.content) };
    },

    writeScratch: ({ ref, content }) => {
      if (!ref) throw fakeInvalid("scratch ref is required");
      validateScope(ref.scope, ref.workspaceId);
      validateName(ref.name);
      const wsId = ref.scope === ScratchScope.WORKSPACE ? ref.workspaceId : "";
      const key = scratchKey(ref.scope, wsId, ref.name);
      const existed = store.has(key);
      const item: StoredScratch = { scope: ref.scope, workspaceId: wsId, name: ref.name, content: toBytes(content), updatedAt: new Date() };
      store.set(key, item);
      const entry = toEntry(item);
      broadcast(existed ? WatchScratchesResponse_EventType.UPDATED : WatchScratchesResponse_EventType.CREATED, entry);
      return { entry };
    },

    renameScratch: ({ ref, newName }) => {
      const src = getStored(ref);
      validateName(newName);
      if (src.name === newName) return { entry: toEntry(src) };
      const dstKey = scratchKey(src.scope, src.workspaceId, newName);
      if (store.has(dstKey)) {
        throw connectErr(Code.AlreadyExists, "FILE_EXISTS", `scratch ${newName} already exists`);
      }
      const oldEntry = toEntry(src);
      store.delete(scratchKey(src.scope, src.workspaceId, src.name));
      const renamed: StoredScratch = { ...src, name: newName, updatedAt: new Date() };
      store.set(dstKey, renamed);
      const nextEntry = toEntry(renamed);
      broadcast(WatchScratchesResponse_EventType.DELETED, oldEntry);
      broadcast(WatchScratchesResponse_EventType.CREATED, nextEntry);
      return { entry: nextEntry };
    },

    deleteScratch: ({ ref }) => {
      const item = getStored(ref);
      const entry = toEntry(item);
      store.delete(scratchKey(item.scope, item.workspaceId, item.name));
      broadcast(WatchScratchesResponse_EventType.DELETED, entry);
      return {};
    },

    transferScratch: ({ source, targetScope, targetWorkspaceId, copyOnly }) => {
      const src = getStored(source);
      validateScope(targetScope, targetWorkspaceId);
      const dstWs = targetScope === ScratchScope.WORKSPACE ? targetWorkspaceId : "";
      const dstKey = scratchKey(targetScope, dstWs, src.name);
      if (store.has(dstKey)) {
        throw connectErr(Code.AlreadyExists, "FILE_EXISTS", `scratch ${src.name} already exists in destination`);
      }
      const next: StoredScratch = {
        scope: targetScope,
        workspaceId: dstWs,
        name: src.name,
        content: new Uint8Array(src.content),
        updatedAt: new Date(),
      };
      store.set(dstKey, next);
      const nextEntry = toEntry(next);
      broadcast(WatchScratchesResponse_EventType.CREATED, nextEntry);
      if (!copyOnly) {
        const oldEntry = toEntry(src);
        store.delete(scratchKey(src.scope, src.workspaceId, src.name));
        broadcast(WatchScratchesResponse_EventType.DELETED, oldEntry);
      }
      return { entry: nextEntry };
    },

    promoteScratch: ({ ref, workspaceId, targetRelativePath, copyOnly }) => {
      const src = getStored(ref);
      if (!workspaceId) throw fakeInvalid("workspace_id is required", "INVALID_WORKSPACE");
      const cleanPath = targetRelativePath.trim().replace(/^\/+/, "");
      if (!cleanPath || cleanPath.includes("..") || cleanPath.startsWith(".git/")) {
        throw fakeInvalid(`invalid target path: ${targetRelativePath}`, "BAD_PATH");
      }
      options.onPromote?.(workspaceId, cleanPath, new Uint8Array(src.content));
      if (!copyOnly) {
        const oldEntry = toEntry(src);
        store.delete(scratchKey(src.scope, src.workspaceId, src.name));
        broadcast(WatchScratchesResponse_EventType.DELETED, oldEntry);
      }
      return { workspaceRelativePath: cleanPath };
    },

    async *watchScratches(req, ctx) {
      const queue: WatchScratchesResponse[] = [];
      let wake: (() => void) | null = null;
      const watcher = {
        workspaceId: req.workspaceId,
        push: (ev: WatchScratchesResponse) => {
          queue.push(ev);
          const fn = wake;
          wake = null;
          fn?.();
        },
      };
      watchers.add(watcher);
      const onAbort = () => {
        const fn = wake;
        wake = null;
        fn?.();
      };
      ctx.signal.addEventListener("abort", onAbort, { once: true });
      try {
        while (!ctx.signal.aborted) {
          if (queue.length > 0) {
            yield queue.shift()!;
            continue;
          }
          await new Promise<void>((resolve) => {
            wake = resolve;
          });
        }
      } finally {
        watchers.delete(watcher);
        ctx.signal.removeEventListener("abort", onAbort);
      }
    },
  };
}
