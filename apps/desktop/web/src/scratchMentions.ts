// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// @scratch:<filename> and @global-scratch:<filename> autocomplete helpers for
// the chat Composer, mirroring dbMentions.ts (Implements: SCR-12).
import { formatBytes } from "./bytes";

/** Minimal scratch file metadata needed for @ mention completion. */
export interface ScratchMentionItem {
  name: string;
  scope: "workspace" | "global";
  sizeBytes?: number;
  languageId?: string;
}

/** One @scratch: or @global-scratch: autocomplete suggestion. */
export interface ScratchOption {
  mention: string;
  name: string;
  scope: "workspace" | "global";
  sizeBytes: number;
  detail: string;
}

const maxOptions = 12;
const workspacePrefix = "scratch:";
const globalPrefix = "global-scratch:";

/** Whether an @mention query may be on its way to scratch: or global-scratch: (worth loading scratches). */
export function wantsScratch(query: string): boolean {
  const q = query.toLowerCase();
  if (!q) return false;
  return (
    q.startsWith(workspacePrefix) ||
    workspacePrefix.startsWith(q) ||
    q.startsWith(globalPrefix) ||
    globalPrefix.startsWith(q)
  );
}

function formatDetail(item: ScratchMentionItem, scopeLabel: string): string {
  const parts = [scopeLabel];
  if (item.languageId && item.languageId !== "plaintext") parts.push(item.languageId);
  if (item.sizeBytes !== undefined && item.sizeBytes > 0) parts.push(formatBytes(item.sizeBytes));
  return parts.join(" · ");
}

function matchByName(items: readonly ScratchMentionItem[], filter: string): ScratchMentionItem[] {
  const f = filter.toLowerCase();
  if (!f) return [...items];
  const starts = items.filter((it) => it.name.toLowerCase().startsWith(f));
  const contains = items.filter((it) => !it.name.toLowerCase().startsWith(f) && it.name.toLowerCase().includes(f));
  return [...starts, ...contains];
}

/**
 * Returns @scratch:<filename> and @global-scratch:<filename> autocomplete
 * suggestions matching the current @mention query (Implements: SCR-12).
 */
export function scratchOptions(
  query: string,
  workspace: readonly ScratchMentionItem[],
  global: readonly ScratchMentionItem[],
  labels: { workspace?: string; global?: string } = {},
): ScratchOption[] {
  const q = query.toLowerCase();
  if (!wantsScratch(q)) return [];
  const wsLabel = labels.workspace ?? "Scratch";
  const globLabel = labels.global ?? "Global Scratch";
  const out: ScratchOption[] = [];

  if (q.startsWith(workspacePrefix) || workspacePrefix.startsWith(q)) {
    const rest = q.startsWith(workspacePrefix) ? query.slice(workspacePrefix.length) : "";
    for (const item of matchByName(workspace, rest)) {
      out.push({
        mention: `${workspacePrefix}${item.name}`,
        name: item.name,
        scope: "workspace",
        sizeBytes: item.sizeBytes ?? 0,
        detail: formatDetail(item, wsLabel),
      });
    }
  }

  if (q.startsWith(globalPrefix) || globalPrefix.startsWith(q)) {
    const rest = q.startsWith(globalPrefix) ? query.slice(globalPrefix.length) : "";
    for (const item of matchByName(global, rest)) {
      out.push({
        mention: `${globalPrefix}${item.name}`,
        name: item.name,
        scope: "global",
        sizeBytes: item.sizeBytes ?? 0,
        detail: formatDetail(item, globLabel),
      });
    }
  }

  return out.slice(0, maxOptions);
}
