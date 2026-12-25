/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Shared workspace environment store, event bus, and React hook for language
// servers, runtimes, isolated ~/.blitz sandbox installs, and per-workspace
// version pins (.agents/specs/021-environment-toolchain.md;
// Implements: ENV-05, ENV-06, ENV-07).

import { Code, ConnectError } from "@connectrpc/connect";
import { useCallback, useSyncExternalStore } from "react";
import { environment } from "../api";
import { copyText } from "../clipboard";
import { message } from "../errors";
import { reopenLanguage } from "../files/language";
import { InstallPhase, ToolKind, type EnvironmentTool } from "../gen/blitz/v1/environment_pb";

/** Live installation progress for a single tool (Implements: ENV-05, ENV-06, ENV-07). */
export interface InstallProgress {
  phase: InstallPhase;
  message: string;
  percent: number;
}

/** Snapshot of workspace environment inspection and active installs (Implements: ENV-05, ENV-06, ENV-07). */
export interface EnvironmentSnapshot {
  tools: EnvironmentTool[];
  preferSandbox: boolean;
  toolsDir: string;
  binDir: string;
  loading: boolean;
  error: string;
  unsupported: boolean;
  installing: Record<string, InstallProgress>;
}

/** State and actions exposed by useEnvironment(dir) (Implements: ENV-05, ENV-06, ENV-07). */
export interface EnvironmentModel extends EnvironmentSnapshot {
  refresh: () => Promise<void>;
  installTool: (toolId: string, version?: string) => Promise<EnvironmentTool | undefined>;
  uninstallTool: (toolId: string, version?: string) => Promise<void>;
  setWorkspaceVersions: (preferSandbox?: boolean, versions?: Record<string, string>) => Promise<void>;
  copyCommand: (cmd: string) => Promise<boolean>;
}

/** Callback invoked whenever a workspace's environment changes (Implements: ENV-05, ENV-06, ENV-07). */
export type EnvironmentChangedListener = (dir?: string) => void;

interface WorkspaceSlot {
  state: EnvironmentSnapshot;
  listeners: Set<() => void>;
  inflight?: Promise<void>;
}

const emptySnapshot: EnvironmentSnapshot = {
  tools: [],
  preferSandbox: true,
  toolsDir: "",
  binDir: "",
  loading: false,
  error: "",
  unsupported: false,
  installing: {},
};

const slots = new Map<string, WorkspaceSlot>();
const changeListeners = new Set<EnvironmentChangedListener>();

function isUnimplemented(e: unknown): boolean {
  return e instanceof ConnectError && e.code === Code.Unimplemented;
}

function slotFor(dir: string): WorkspaceSlot {
  let slot = slots.get(dir);
  if (!slot) {
    slot = { state: { ...emptySnapshot, installing: {} }, listeners: new Set() };
    slots.set(dir, slot);
  }
  return slot;
}

function updateSlot(slot: WorkspaceSlot, patch: Partial<EnvironmentSnapshot>) {
  slot.state = { ...slot.state, ...patch };
  for (const listener of [...slot.listeners]) listener();
}

function setInstalling(slot: WorkspaceSlot, toolId: string, progress: InstallProgress | undefined) {
  const next = { ...slot.state.installing };
  if (progress) next[toolId] = progress;
  else delete next[toolId];
  updateSlot(slot, { installing: next });
}

function dispatchChangeListeners(dir?: string) {
  for (const listener of [...changeListeners]) listener(dir);
}

/**
 * Subscribes to environment change notifications so Initial Chat Card, Editor
 * Banner, Status Bar, and Settings stay in sync without redundant polling
 * (Implements: ENV-05, ENV-06, ENV-07).
 */
export function onEnvironmentChanged(listener: EnvironmentChangedListener): () => void {
  changeListeners.add(listener);
  return () => {
    changeListeners.delete(listener);
  };
}

/**
 * Broadcasts that workspace environment state changed, notifying subscribers
 * and refreshing active workspace hooks (Implements: ENV-05, ENV-06, ENV-07).
 */
export function notifyEnvironmentChanged(dir?: string): void {
  dispatchChangeListeners(dir);
  for (const [slotDir, slot] of slots) {
    if (slot.listeners.size > 0 && (!dir || slotDir === dir)) {
      void refreshWorkspace(slotDir);
    }
  }
}

/** Copies an install command to the clipboard, returning false when unavailable (Implements: ENV-05, ENV-07). */
export async function copyCommand(cmd: string): Promise<boolean> {
  if (!cmd) return false;
  try {
    await copyText(cmd);
    return true;
  } catch {
    return false;
  }
}

function languageForReopen(tool: EnvironmentTool | undefined): string | undefined {
  if (tool?.kind === ToolKind.LSP && tool.language) return tool.language;
  return undefined;
}

function getEnvironmentClient() {
  try {
    return environment;
  } catch {
    return undefined;
  }
}

async function refreshWorkspace(dir: string): Promise<void> {
  if (!dir) return;
  const slot = slotFor(dir);
  if (slot.inflight) return slot.inflight;
  const envApi = getEnvironmentClient();
  if (!envApi?.checkEnvironment) {
    updateSlot(slot, { tools: [], loading: false, error: "", unsupported: true });
    return;
  }
  const execute = async () => {
    updateSlot(slot, { loading: true });
    try {
      const res = await envApi.checkEnvironment({ workspaceDir: dir });
      updateSlot(slot, {
        tools: res.tools,
        preferSandbox: res.preferSandbox,
        toolsDir: res.toolsDir,
        binDir: res.binDir,
        loading: false,
        error: "",
        unsupported: false,
      });
    } catch (e) {
      if (isUnimplemented(e)) {
        updateSlot(slot, { tools: [], loading: false, error: "", unsupported: true });
      } else {
        updateSlot(slot, { loading: false, error: message(e), unsupported: false });
      }
    }
  };
  const run = execute();
  slot.inflight = run;
  return run.finally(() => {
    if (slot.inflight === run) slot.inflight = undefined;
  });
}

async function installWorkspaceTool(dir: string, toolId: string, version?: string): Promise<EnvironmentTool | undefined> {
  if (!dir || !toolId) return undefined;
  const slot = slotFor(dir);
  const envApi = getEnvironmentClient();
  if (!envApi?.installTool) {
    updateSlot(slot, { unsupported: true, error: "" });
    return undefined;
  }
  setInstalling(slot, toolId, { phase: InstallPhase.DOWNLOADING, message: "", percent: 0 });
  let done = false;
  let installedTool: EnvironmentTool | undefined;
  let failedMessage = "";
  try {
    for await (const ev of envApi.installTool({ workspaceDir: dir, toolId, version: version ?? "" })) {
      if (ev.phase === InstallPhase.UNSPECIFIED && !ev.message && !ev.tool) continue;
      setInstalling(slot, toolId, {
        phase: ev.phase,
        message: ev.message,
        percent: ev.progressPercent,
      });
      if (ev.phase === InstallPhase.DONE) {
        done = true;
        installedTool = ev.tool;
      } else if (ev.phase === InstallPhase.FAILED) {
        failedMessage = ev.message || failedMessage;
      }
    }
    if (done) {
      const existing = slot.state.tools.find((t) => t.id === toolId);
      await reopenLanguage(dir, languageForReopen(installedTool ?? existing));
      await refreshWorkspace(dir);
      dispatchChangeListeners(dir);
      return installedTool;
    }
    if (failedMessage) {
      updateSlot(slot, { error: failedMessage });
      throw new Error(failedMessage);
    }
    return undefined;
  } catch (e) {
    if (isUnimplemented(e)) {
      updateSlot(slot, { unsupported: true, error: "" });
      return undefined;
    }
    updateSlot(slot, { error: failedMessage || message(e) });
    throw e;
  } finally {
    setInstalling(slot, toolId, undefined);
  }
}

async function uninstallWorkspaceTool(dir: string, toolId: string, version?: string): Promise<void> {
  if (!dir || !toolId) return;
  const slot = slotFor(dir);
  const envApi = getEnvironmentClient();
  if (!envApi?.uninstallTool) {
    updateSlot(slot, { unsupported: true, error: "" });
    return;
  }
  const existing = slot.state.tools.find((t) => t.id === toolId);
  try {
    await envApi.uninstallTool({ workspaceDir: dir, toolId, version: version ?? "" });
    await reopenLanguage(dir, languageForReopen(existing));
    await refreshWorkspace(dir);
    dispatchChangeListeners(dir);
  } catch (e) {
    if (isUnimplemented(e)) {
      updateSlot(slot, { unsupported: true, error: "" });
      return;
    }
    updateSlot(slot, { error: message(e) });
    throw e;
  }
}

async function setWorkspaceToolchainVersions(dir: string, preferSandbox?: boolean, versions?: Record<string, string>): Promise<void> {
  if (!dir) return;
  const slot = slotFor(dir);
  const envApi = getEnvironmentClient();
  if (!envApi?.setWorkspaceVersions) {
    updateSlot(slot, { unsupported: true, error: "" });
    return;
  }
  try {
    await envApi.setWorkspaceVersions({
      workspaceDir: dir,
      ...(preferSandbox !== undefined ? { preferSandbox } : {}),
      ...(versions ? { versions } : {}),
    });
    await reopenLanguage(dir);
    await refreshWorkspace(dir);
    dispatchChangeListeners(dir);
  } catch (e) {
    if (isUnimplemented(e)) {
      updateSlot(slot, { unsupported: true, error: "" });
      return;
    }
    updateSlot(slot, { error: message(e) });
    throw e;
  }
}

/**
 * Shared React hook for inspecting and managing workspace language servers and
 * runtimes across Initial Chat Card, Editor Banner, Status Bar, and Settings
 * (Implements: ENV-05, ENV-06, ENV-07).
 */
export function useEnvironment(dir?: string): EnvironmentModel {
  const workspaceDir = dir ?? "";

  const subscribe = useCallback(
    (listener: () => void) => {
      if (!workspaceDir) return () => {};
      const slot = slotFor(workspaceDir);
      slot.listeners.add(listener);
      if (slot.listeners.size === 1) {
        void refreshWorkspace(workspaceDir);
      }
      return () => {
        slot.listeners.delete(listener);
      };
    },
    [workspaceDir],
  );

  const getSnapshot = useCallback(() => (workspaceDir ? slotFor(workspaceDir).state : emptySnapshot), [workspaceDir]);
  const snapshot = useSyncExternalStore(subscribe, getSnapshot);

  const refresh = useCallback(() => refreshWorkspace(workspaceDir), [workspaceDir]);
  const installTool = useCallback((toolId: string, version?: string) => installWorkspaceTool(workspaceDir, toolId, version), [workspaceDir]);
  const uninstallTool = useCallback((toolId: string, version?: string) => uninstallWorkspaceTool(workspaceDir, toolId, version), [workspaceDir]);
  const setWorkspaceVersions = useCallback(
    (preferSandbox?: boolean, versions?: Record<string, string>) => setWorkspaceToolchainVersions(workspaceDir, preferSandbox, versions),
    [workspaceDir],
  );

  return {
    ...snapshot,
    refresh,
    installTool,
    uninstallTool,
    setWorkspaceVersions,
    copyCommand,
  };
}

/** Resets all in-memory workspace environment store state (intended for tests). */
export function resetEnvironmentStoreForTest(): void {
  slots.clear();
  changeListeners.clear();
}
