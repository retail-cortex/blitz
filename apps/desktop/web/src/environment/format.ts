/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Pure formatting, catalog merging, language matching, and dismissal helpers
// shared by EnvironmentCard, EditorPane, StatusBar, and LanguageServers
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-05, ENV-06, ENV-07).

import { create } from "@bufbuild/protobuf";
import {
  EnvironmentToolSchema,
  InstallPhase,
  ToolKind,
  ToolSource,
  ToolStatus,
  type EnvironmentTool,
} from "../gen/blitz/v1/environment_pb";
import { t } from "../i18n";
import type { InstallProgress } from "./useEnvironment";

const DISMISSED_STORAGE_KEY = "blitz.desktop.env-card-dismissed";

/** Canonical metadata for the 9 Blitz-supported toolchains (Implements: ENV-03, ENV-07). */
export interface SupportedToolSpec {
  readonly id: string;
  readonly displayName: string;
  readonly kind: ToolKind;
  readonly language: string;
}

/** All 9 Blitz-supported toolchains in canonical display order (Implements: ENV-03, ENV-07). */
export const SUPPORTED_TOOL_SPECS: readonly SupportedToolSpec[] = [
  { id: "gopls", displayName: "gopls (Go)", kind: ToolKind.LSP, language: "go" },
  { id: "node", displayName: "Node.js", kind: ToolKind.RUNTIME, language: "node" },
  { id: "pnpm", displayName: "pnpm", kind: ToolKind.RUNTIME, language: "node" },
  { id: "typescript-language-server", displayName: "TypeScript Language Server", kind: ToolKind.LSP, language: "typescript" },
  { id: "typescript", displayName: "TypeScript", kind: ToolKind.RUNTIME, language: "typescript" },
  { id: "pyright", displayName: "Pyright (Python)", kind: ToolKind.LSP, language: "python" },
  { id: "rust-analyzer", displayName: "rust-analyzer (Rust)", kind: ToolKind.LSP, language: "rust" },
  { id: "r-languageserver", displayName: "R languageserver", kind: ToolKind.LSP, language: "r" },
  { id: "starpls", displayName: "starpls (Starlark)", kind: ToolKind.LSP, language: "starlark" },
];

const LANGUAGE_ALIASES: Readonly<Record<string, string>> = {
  go: "go",
  golang: "go",
  typescript: "typescript",
  ts: "typescript",
  tsx: "typescript",
  javascript: "typescript",
  js: "typescript",
  jsx: "typescript",
  python: "python",
  py: "python",
  rust: "rust",
  rs: "rust",
  r: "r",
  starlark: "starlark",
  bazel: "starlark",
  bzl: "starlark",
};

const PHASE_KEYS: Readonly<Partial<Record<InstallPhase, string>>> = {
  [InstallPhase.DOWNLOADING]: "desktop.env.phase.downloading",
  [InstallPhase.VERIFYING]: "desktop.env.phase.verifying",
  [InstallPhase.INSTALLING]: "desktop.env.phase.installing",
  [InstallPhase.RESTARTING_LSP]: "desktop.env.phase.restarting_lsp",
  [InstallPhase.DONE]: "desktop.env.phase.done",
  [InstallPhase.FAILED]: "desktop.env.phase.failed",
};

/** Normalizes editor or LSP language labels to canonical catalog language IDs (Implements: ENV-06, ENV-07). */
export function normalizeLanguage(language: string): string {
  const key = language.trim().toLowerCase();
  return LANGUAGE_ALIASES[key] ?? key;
}

/** Finds the matching LSP (or fallback runtime) tool for a language name (Implements: ENV-06, ENV-07). */
export function findToolForLanguage(tools: readonly EnvironmentTool[], language: string): EnvironmentTool | undefined {
  const norm = normalizeLanguage(language);
  if (!norm) return undefined;
  return (
    tools.find((tool) => tool.kind === ToolKind.LSP && normalizeLanguage(tool.language) === norm) ??
    tools.find((tool) => normalizeLanguage(tool.language) === norm)
  );
}

/** Returns workspace-detected tools that are missing or mismatched (Implements: ENV-05). */
export function missingDetectedTools(tools: readonly EnvironmentTool[]): EnvironmentTool[] {
  return tools.filter(
    (tool) => tool.detectedInWorkspace && (tool.status === ToolStatus.MISSING || tool.status === ToolStatus.VERSION_MISMATCH),
  );
}

/** Returns whether a tool can be installed directly into ~/.blitz without missing prerequisites (Implements: ENV-05, ENV-06, ENV-07). */
export function canSandboxInstall(tool: EnvironmentTool): boolean {
  return tool.sandboxInstallable && !tool.missingPrerequisite;
}

/** Merges daemon-reported tools with the canonical 9 supported toolchains (Implements: ENV-07). */
export function mergeSupportedTools(tools: readonly EnvironmentTool[]): EnvironmentTool[] {
  const byId = new Map<string, EnvironmentTool>();
  for (const tool of tools) byId.set(tool.id, tool);
  const merged: EnvironmentTool[] = SUPPORTED_TOOL_SPECS.map((spec) => {
    const existing = byId.get(spec.id);
    if (existing) {
      byId.delete(spec.id);
      return existing;
    }
    return create(EnvironmentToolSchema, {
      id: spec.id,
      displayName: spec.displayName,
      kind: spec.kind,
      language: spec.language,
      detectedInWorkspace: false,
      status: ToolStatus.MISSING,
      source: ToolSource.NONE,
      sandboxInstallable: false,
    });
  });
  for (const extra of byId.values()) merged.push(extra);
  return merged;
}

/** Formats live installation progress with localized phase and optional percent (Implements: ENV-05, ENV-06, ENV-07). */
export function phaseLabel(progress: InstallProgress): string {
  const phaseKey = PHASE_KEYS[progress.phase];
  const base = phaseKey ? t(phaseKey) : t("desktop.env.installing");
  const active =
    progress.phase === InstallPhase.DOWNLOADING ||
    progress.phase === InstallPhase.VERIFYING ||
    progress.phase === InstallPhase.INSTALLING ||
    progress.phase === InstallPhase.RESTARTING_LSP;
  if (active && progress.percent > 0 && progress.percent < 100) {
    return t("desktop.env.install_progress", { phase: base, percent: progress.percent });
  }
  return base;
}

/** Formats where a resolved tool binary came from (Implements: ENV-07). */
export function sourceLabel(source: ToolSource): string {
  switch (source) {
    case ToolSource.BLITZ_SANDBOX:
      return t("desktop.env.source.blitz_sandbox");
    case ToolSource.SYSTEM_PATH:
      return t("desktop.env.source.system_path");
    default:
      return t("desktop.env.source.none");
  }
}

/** Formats a tool's availability status (Implements: ENV-05, ENV-07). */
export function statusLabel(status: ToolStatus): string {
  switch (status) {
    case ToolStatus.READY:
      return t("desktop.env.status.ready");
    case ToolStatus.VERSION_MISMATCH:
      return t("desktop.env.status.version_mismatch");
    default:
      return t("desktop.env.status.missing");
  }
}

/** Formats a tool's kind label (Implements: ENV-07). */
export function kindLabel(kind: ToolKind): string {
  return kind === ToolKind.RUNTIME ? t("desktop.env.kind.runtime") : t("desktop.env.kind.lsp");
}

function readDismissedDirs(): Set<string> {
  try {
    if (typeof localStorage === "undefined") return new Set();
    const raw = localStorage.getItem(DISMISSED_STORAGE_KEY);
    if (!raw) return new Set();
    const parsed: unknown = JSON.parse(raw);
    return Array.isArray(parsed) ? new Set(parsed.filter((x): x is string => typeof x === "string")) : new Set();
  } catch {
    return new Set();
  }
}

/** Returns whether the Environment setup card was dismissed for dir (Implements: ENV-05). */
export function isEnvironmentCardDismissed(dir: string): boolean {
  return !!dir && readDismissedDirs().has(dir);
}

/** Persists dismissal of the Environment setup card for dir (Implements: ENV-05). */
export function dismissEnvironmentCard(dir: string): void {
  if (!dir) return;
  try {
    if (typeof localStorage === "undefined") return;
    const next = readDismissedDirs();
    next.add(dir);
    localStorage.setItem(DISMISSED_STORAGE_KEY, JSON.stringify([...next]));
  } catch {
    // Ignore storage quota or sandboxed localStorage failures.
  }
}
