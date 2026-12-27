/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Simple and advanced (Show advanced, in the Settings title bar):
// what a newcomer sees, and what waits until asked for. Hidden settings
// keep working with what they're set to; hiding never resets anything.
// The smaller choices (a row, a button) are made where they're drawn,
// with useAdvanced (state.tsx); the larger ones are here.

/** The Settings dialog's sections, each a tab of an entry (settingsEntries) or, MCP servers, inside one. */
// Implements: DESK-12, DSK-126, PLG-55, OAUTH-14
export const allSections = ["providers", "tiers", "organization", "personality", "voice", "appearance", "agents", "skills", "evals", "connectors", "mcp", "plugins", "browser", "workers", "permissions", "secrets", "oauth", "service", "logs", "about"] as const;
/** A section of the Settings dialog. */
export type SectionId = (typeof allSections)[number];

/**
 * Resources' tabs in Settings (every workspace's): agents, skills, evals
 * (for both agents and skills), and connectors (with MCP servers).
 */
export const resourceTabs = ["agents", "skills", "evals", "connectors"] as const;
/** A tab of Resources. */
export type ResourceTab = (typeof resourceTabs)[number];

/**
 * Settings' side list (desktop.settings.entry.<id>): AI Providers, AI
 * Personalization, Appearance, Resources, Plugins, Browser, Jobs,
 * Permissions (rules and secrets), System (service and logs), and About.
 */
export const settingsEntries = [
  { id: "providers", tabs: ["providers", "tiers", "oauth", "organization"] },
  { id: "personality", tabs: ["personality", "voice"] },
  { id: "appearance", tabs: ["appearance"] },
  { id: "resources", tabs: resourceTabs },
  { id: "plugins", tabs: ["plugins"] },
  { id: "browser", tabs: ["browser"] },
  { id: "jobs", tabs: ["workers"] },
  { id: "permissions", tabs: ["permissions", "secrets"] },
  { id: "system", tabs: ["service", "logs"] },
  { id: "about", tabs: ["about"] },
] as const satisfies readonly { id: string; tabs: readonly SectionId[] }[];
/** An entry of Settings' side list. */
export type EntryId = (typeof settingsEntries)[number]["id"];

/** The tab a section shows in: its own, with MCP servers inside Connectors. */
export const tabOf = (s: SectionId): SectionId => (s === "mcp" ? "connectors" : s);

/** The side list's entry a section is shown under. */
export function entryOf(s: SectionId): EntryId {
  const tab = tabOf(s);
  return settingsEntries.find((e) => (e.tabs as readonly SectionId[]).includes(tab))?.id ?? "providers";
}

const simpleSections: ReadonlySet<SectionId> = new Set(["providers", "tiers", "organization", "appearance", "personality", "voice", "plugins", "connectors", "oauth", "about"]);

/** An entry's tabs shown: every one, or what a newcomer needs. */
export function shownTabs(entry: EntryId, advanced: boolean): SectionId[] {
  const e = settingsEntries.find((x) => x.id === entry);
  return (e?.tabs ?? []).filter((s) => advanced || simpleSections.has(s));
}

/** The side list's entries shown: those with a tab shown. */
export function shownEntries(advanced: boolean): EntryId[] {
  return settingsEntries.map((e) => e.id).filter((id) => shownTabs(id, advanced).length > 0);
}

/**
 * The section to open on: the one asked for, unless its tab is hidden
 * (then the first). MCP servers show with advanced settings only.
 */
export function sectionShown(asked: SectionId, advanced: boolean): SectionId {
  if (asked === "mcp" && !advanced) return "connectors";
  return shownTabs(entryOf(asked), advanced).includes(tabOf(asked)) ? asked : allSections[0];
}

/**
 * Studio's Resources tabs: agents, skills, evals, and connectors
 * (workspace secrets sit under Guardrails in Studio's vertical menu;
 * browser profiles live in global Settings).
 */
export const studioTabs = ["agents", "skills", "evals", "connectors"] as const satisfies readonly SectionId[];
/** A tab of Studio's Resources. */
export type StudioTab = (typeof studioTabs)[number];

/**
 * Studio's Resources tabs shown: every one with advanced settings; a
 * newcomer, who opens Studio only on its Settings (the workspace settings
 * icon, the status bar), sees the connectors, as Settings shows them.
 */
export function studioResourceTabs(advanced: boolean): StudioTab[] {
  return studioTabs.filter((s) => advanced || simpleSections.has(s));
}

/** The top bar's menus, in order. */
export type MenuId = "workspaces" | "changes" | "help";

/** The top bar's menus shown: Workspaces (or the active workspace's name), Changes and Help (Studio opens from the workspace settings icon). */
export function menuIds(_advanced: boolean): MenuId[] {
  return ["workspaces", "changes", "help"];
}

/**
 * Whether a provider's sign-in choice (API key, Google Cloud, an Anthropic
 * account) and its fields are shown: always with advanced settings, and
 * in simple mode when it signs in some other way than an API key, so the
 * form never hides how it's set.
 */
export function showsSignIn(advanced: boolean, method: string): boolean {
  return advanced || (method !== "" && method !== "api_key");
}
