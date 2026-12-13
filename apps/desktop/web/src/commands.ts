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

// Slash commands in the composer: the built-in ones the window runs
// through the service's API (as the terminal's REPL does), and the
// workspace's custom commands and skills, which run as turns.
import { t } from "./i18n";
import { builtinsInOrder, commandGroups, terminalOnly, type CommandGroup } from "./slashCommands";

/** A slash command as the composer offers it. */
export interface CommandSpec {
  name: string; // without the slash
  args?: string; // shown after the name
  description: string;
  /** "builtin" runs in the window; the others run as a command turn. */
  source: "builtin" | "project" | "user" | "bundled" | "skill";
  /** A built-in's group in /help (slashCommands.ts). */
  group?: CommandGroup;
}

/** The built-in commands, by group then name, described in the window's language. */
export const builtins = (): CommandSpec[] =>
  builtinsInOrder().map((b) => ({ name: b.name, args: b.args, description: t(b.describe ?? `desktop.cmd.${b.name}`), source: "builtin", group: b.group }));

/** A workspace's command as ListCommands gives it. */
export interface ListedCommand {
  name: string;
  argumentHint: string;
  description: string;
  source: string;
}

/** The workspace's commands (ListCommands) as the composer and the palette offer them. */
export const listedCommands = (cs: readonly ListedCommand[]): CommandSpec[] =>
  cs.map((c) => ({ name: c.name, args: c.argumentHint || undefined, description: c.description || t("desktop.cmd.run", { name: c.name }), source: (c.source || "project") as CommandSpec["source"] }));

/** The window runs on macOS (its shortcuts use ⌘; elsewhere Ctrl). */
const onMac = typeof navigator !== "undefined" && /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);

/** A Cmd/Ctrl shortcut as the platform writes it: ⇧⌘F on macOS, Ctrl+Shift+F elsewhere. */
export const shortcutLabel = (key: string, shift = false, mac = onMac) => (mac ? `${shift ? "⇧" : ""}⌘${key}` : `Ctrl+${shift ? "Shift+" : ""}${key}`);

/** The terminal drawer's key (TRM-30b), Control on every system: ⌃` on macOS, Ctrl+` elsewhere. */
export const terminalShortcut = (mac = onMac) => (mac ? "⌃`" : "Ctrl+`");

/** A composer line as a command, or undefined when it isn't one. */
export function parseCommand(line: string): { name: string; args: string } | undefined {
  const t = line.trim();
  if (!t.startsWith("/") || t.startsWith("//")) return undefined;
  // Names are letters, digits, "-", "_", ":" and ".", a digit first too
  // (/3d-render), as the engine's commands.validName; "/usr/bin …" is a path.
  const m = /^\/([A-Za-z0-9][\w:.-]*)(?:\s+([\s\S]*))?$/.exec(t);
  if (!m) return undefined;
  const name = m[1].toLowerCase();
  const args = (m[2] ?? "").trim();
  // /skills update, /agents update and /rules update are the bundled
  // /skills-update, /agents-update and /rules-update, as the engine's
  // commands.Alias reads them: the page needs the name to find the
  // command before it sends the line.
  const update = /^update(?:\s+([\s\S]*))?$/i.exec(args);
  if ((name === "skills" || name === "agents" || name === "rules") && update) return { name: `${name}-update`, args: (update[1] ?? "").trim() };
  if (name === "set") return { name: "config", args }; // the terminal's other name for it
  return { name, args };
}

/**
 * The commands offered while the user types "/prefix" (no space yet;
 * leading whitespace allowed, as parseCommand trims it): the one named
 * exactly first, then prefix matches, then the rest containing it.
 */
export function matchCommands(draft: string, all: CommandSpec[]): CommandSpec[] {
  const m = /^\s*\/(\S*)$/.exec(draft);
  if (!m) return [];
  const q = m[1].toLowerCase();
  // The command typed in full first: Enter runs /mode, not /model.
  const starts = all.filter((c) => c.name.startsWith(q)).sort((a, b) => Number(b.name === q) - Number(a.name === q));
  const contains = all.filter((c) => !c.name.startsWith(q) && (c.name.includes(q) || (q.length > 2 && c.description.toLowerCase().includes(q))));
  return [...starts, ...contains];
}

/** A categorized group of slash commands, matching /help's structure. */
export interface CommandSection {
  /** Stable identifier for the group ("group:<id>" or "source:<src>"). */
  id: string;
  /** Localized category heading. */
  title: string;
  commands: CommandSpec[];
}

function sourceTitle(src: string): string {
  const key = `help.source.${src}`;
  const exact = t(key);
  if (exact !== key) return exact;
  const base = src.split(/[: ]/)[0];
  const baseKey = `help.source.${base}`;
  const fallback = t(baseKey);
  if (fallback !== baseKey) return `${fallback}: ${src.slice(base.length + 1)}`;
  return src ? `${t("desktop.help.custom")} · ${src}` : t("desktop.help.custom");
}

/**
 * Groups slash commands into /help's categories: built-ins in commandGroups order
 * (sorted by name within each group), followed by custom/workspace commands grouped
 * by source.
 */
export function groupCommands(commands: readonly CommandSpec[]): CommandSection[] {
  const byName = (a: CommandSpec, b: CommandSpec) => a.name.localeCompare(b.name);
  const sections: CommandSection[] = [];
  for (const g of commandGroups) {
    const list = commands.filter((c) => c.source === "builtin" && c.group === g).sort(byName);
    if (list.length > 0) sections.push({ id: `group:${g}`, title: t(`help.group.${g}`), commands: list });
  }
  const ungroupedBuiltins = commands.filter((c) => c.source === "builtin" && (!c.group || !commandGroups.includes(c.group))).sort(byName);
  if (ungroupedBuiltins.length > 0) sections.push({ id: "group:other", title: t("desktop.commands"), commands: ungroupedBuiltins });
  const custom = commands.filter((c) => c.source !== "builtin");
  if (custom.length > 0) {
    const sources = [...new Set(custom.map((c) => c.source))].sort((a, b) => sourceRank(a) - sourceRank(b) || a.localeCompare(b));
    for (const src of sources) {
      const list = custom.filter((c) => c.source === src).sort(byName);
      if (list.length > 0) sections.push({ id: `source:${src}`, title: sourceTitle(src), commands: list });
    }
  }
  return sections;
}

/**
 * Default selected index in the rendered command list for the current draft:
 * exact command name first (so Enter runs /mode rather than completing /model),
 * then first prefix match, else 0.
 */
export function defaultCommandPick(draft: string, commands: readonly CommandSpec[]): number {
  if (commands.length === 0) return 0;
  const q = /^\s*\/(\S*)$/.exec(draft)?.[1].toLowerCase() ?? "";
  if (!q) return 0;
  const exact = commands.findIndex((c) => c.name === q);
  if (exact >= 0) return exact;
  const starts = commands.findIndex((c) => c.name.startsWith(q));
  return starts >= 0 ? starts : 0;
}

interface ArgSpec {
  value: string;
  detailKey?: string;
  needsArg?: boolean;
}

/** Fixed subcommands and options for built-in slash commands, offered for Tab/Enter completion. */
const commandArgSpecs: Readonly<Record<string, readonly ArgSpec[]>> = {
  mode: [
    { value: "auto", detailKey: "desktop.mode.auto.detail" },
    { value: "default", detailKey: "desktop.mode.default.detail" },
    { value: "accept-edits", detailKey: "desktop.mode.accept-edits.detail" },
    { value: "plan", detailKey: "desktop.mode.plan.detail" },
    { value: "dont-ask", detailKey: "desktop.mode.dont-ask.detail" },
    { value: "bypass", detailKey: "desktop.mode.bypass.detail" },
  ],
  effort: [
    { value: "minimal", detailKey: "desktop.effort.minimal.detail" },
    { value: "low", detailKey: "desktop.effort.low.detail" },
    { value: "medium", detailKey: "desktop.effort.medium.detail" },
    { value: "high", detailKey: "desktop.effort.high.detail" },
    { value: "max", detailKey: "desktop.effort.max.detail" },
    { value: "auto", detailKey: "desktop.effort.auto.detail" },
  ],
  theme: [
    { value: "system", detailKey: "desktop.palette.theme_system" },
    { value: "light", detailKey: "desktop.palette.theme_light" },
    { value: "dark", detailKey: "desktop.palette.theme_dark" },
  ],
  skills: [
    { value: "list" },
    { value: "show", needsArg: true },
    { value: "search", needsArg: true },
    { value: "install", needsArg: true },
    { value: "registry" },
    { value: "update" },
  ],
  agents: [{ value: "update" }],
  rules: [{ value: "update" }],
  session: [{ value: "save", needsArg: true }],
  optimize: [
    { value: "status" },
    { value: "on" },
    { value: "off" },
    { value: "coding" },
    { value: "general" },
    { value: "tokens", needsArg: true },
    { value: "filler", needsArg: true },
  ],
  tiers: [
    { value: "status" },
    { value: "on" },
    { value: "off" },
    { value: "lightweight", needsArg: true },
    { value: "mid", needsArg: true },
    { value: "frontier", needsArg: true },
    { value: "escalate", needsArg: true },
    { value: "compress", needsArg: true },
    { value: "verify", needsArg: true },
    { value: "effort", needsArg: true },
  ],
  goal: [{ value: "clear" }],
  graph: [
    { value: "overview" },
    { value: "query", needsArg: true },
    { value: "neighbors", needsArg: true },
    { value: "path", needsArg: true },
    { value: "community", needsArg: true },
  ],
  loop: [{ value: "stop", needsArg: true }],
  search: [
    { value: "files", needsArg: true },
    { value: "documents", needsArg: true },
    { value: "chats", needsArg: true },
    { value: "notes", needsArg: true },
    { value: "all", needsArg: true },
    { value: "web", needsArg: true },
    { value: "session", needsArg: true },
    { value: "status" },
    { value: "reindex" },
  ],
  tasks: [
    { value: "show", needsArg: true },
    { value: "stop", needsArg: true },
  ],
  attach: [{ value: "clear" }],
  memory: [
    { value: "reload" },
    { value: "show" },
    { value: "add", needsArg: true },
    { value: "notes" },
    { value: "forget", needsArg: true },
  ],
  approvals: [
    { value: "revoke", needsArg: true },
    { value: "clear" },
  ],
  permissions: [
    { value: "allow", needsArg: true },
    { value: "ask", needsArg: true },
    { value: "deny", needsArg: true },
    { value: "remove", needsArg: true },
  ],
  envs: [
    { value: "prune" },
    { value: "remove", needsArg: true },
  ],
  license: [{ value: "full" }, { value: "third-party" }],
  undo: [{ value: "--force" }],
};

/** A completable subcommand or fixed option for a slash command's argument. */
export interface CommandArgOption {
  /** The argument token to insert (e.g. "plan", "high", "update"). */
  value: string;
  /** Optional localized description shown beside the option. */
  detail?: string;
  /** Full draft text to set when chosen. */
  insert: string;
  /** Whether the current draft already matches this option verbatim. */
  exact: boolean;
}

/** Usage hint and completable argument options when typing "/cmd …". */
export interface CommandArgHint {
  command: CommandSpec;
  /** Formatted usage string ("/<name> <args>" or "/<name>"). */
  usage: string;
  /** Matching fixed subcommands/options for the first argument token. */
  options: CommandArgOption[];
}

/**
 * Returns a usage hint and any matching completable subcommands/options when the
 * user has typed "/cmd " (a known command followed by a space on a single line).
 */
export function commandArgHint(draft: string, all: readonly CommandSpec[]): CommandArgHint | null {
  const m = /^\s*\/([A-Za-z0-9][\w:.-]*)\s+([\s\S]*)$/.exec(draft);
  if (!m) return null;
  const rest = m[2];
  if (rest.includes("\n")) return null;
  const rawName = m[1].toLowerCase();
  const name = rawName === "set" ? "config" : rawName;
  const command = all.find((c) => c.name === name);
  if (!command) return null;

  const usage = command.args ? `/${command.name} ${command.args}` : `/${command.name}`;
  const specs = commandArgSpecs[command.name];
  const options: CommandArgOption[] = [];

  if (specs && !/\s/.test(rest)) {
    const q = rest.toLowerCase();
    const trimmed = draft.trim().toLowerCase();
    const resolved = specs.map((s) => ({ spec: s, detail: s.detailKey ? t(s.detailKey) : undefined }));
    const matching = q
      ? [
          ...resolved
            .filter(({ spec }) => spec.value.toLowerCase().startsWith(q))
            .sort((a, b) => Number(b.spec.value.toLowerCase() === q) - Number(a.spec.value.toLowerCase() === q)),
          ...resolved.filter(
            ({ spec, detail }) =>
              !spec.value.toLowerCase().startsWith(q) &&
              (spec.value.toLowerCase().includes(q) || (q.length >= 2 && !!detail && detail.toLowerCase().includes(q))),
          ),
        ]
      : resolved;
    for (const { spec, detail } of matching) {
      const base = `/${command.name} ${spec.value}`;
      options.push({
        value: spec.value,
        detail,
        insert: `${base}${spec.needsArg ? " " : ""}`,
        exact: trimmed === base.toLowerCase(),
      });
    }
  }

  return { command, usage, options };
}

/**
 * The engine's bundled commands the page itself starts (the welcome
 * tiles, Set up this workspace): known before, or without, the service's
 * list, which a workspace still opening may not have sent yet.
 */
const engineCommands: ReadonlySet<string> = new Set(["setup", "reflect", "skills-update", "agents-update", "rules-update"]);

/** Whether name is a command: one in all, or one of the engine's own. */
export function knownCommand(name: string, all: CommandSpec[]): boolean {
  return engineCommands.has(name) || all.some((c) => c.name === name);
}

/** Every command: the built-in ones first, then the workspace's (a built-in name wins). */
export function allCommands(custom: CommandSpec[]): CommandSpec[] {
  const own = builtins();
  const names = new Set(own.map((b) => b.name));
  return [...own, ...custom.filter((c) => !names.has(c.name)).sort((a, b) => a.name.localeCompare(b.name))];
}

/** /help's text, as Markdown: the built-ins in their groups, then the custom commands by source, each sorted. */
export function helpText(all: CommandSpec[]): string {
  // A "|" would end a table cell, also inside code: escape it everywhere.
  const cell = (s: string) => s.replace(/\|/g, "\\|");
  const row = (c: CommandSpec) => `| \`/${cell(c.name + (c.args ? " " + c.args : ""))}\` | ${cell(c.description)} |`;
  const head = `| ${t("desktop.help.command")} | ${t("desktop.help.does")} |\n|---|---|\n`;
  const byName = (a: CommandSpec, b: CommandSpec) => a.name.localeCompare(b.name);
  let s = `**${t("desktop.help.title")}**`;
  for (const g of commandGroups) {
    const list = all.filter((c) => c.source === "builtin" && c.group === g).sort(byName);
    if (list.length) s += `\n\n**${t(`help.group.${g}`)}**\n\n${head}` + list.map(row).join("\n");
  }
  const custom = all.filter((c) => c.source !== "builtin");
  if (custom.length) {
    s += `\n\n**${t("desktop.help.custom")}**`;
    const sources = [...new Set(custom.map((c) => c.source))].sort((a, b) => sourceRank(a) - sourceRank(b) || a.localeCompare(b));
    for (const src of sources) {
      const key = `help.source.${src}`;
      const title = t(key);
      s += `\n\n**${title === key ? src : title}**\n\n${head}` + custom.filter((c) => c.source === src).sort(byName).map(row).join("\n");
    }
  }
  s += `\n\n${t("desktop.help.terminal_only", { commands: terminalOnly.map((c) => `\`/${c}\``).join(", ") })}`;
  s += `\n\n${t("desktop.help.palette")}`;
  return s;
}

const customOrder = ["bundled", "project", "user", "plugin", "skill", "mcp"];
const sourceRank = (src: string) => {
  const i = customOrder.indexOf(src.split(/[: ]/)[0]);
  return i < 0 ? customOrder.length : i;
};

/** An entry of the command palette. */
export interface PaletteItem {
  group: string;
  label: string;
  detail?: string;
  icon?: string;
  run: () => void;
}

/**
 * The palette's items for a query: every word of it must appear in the
 * label, detail or group (ignoring case). Items whose label starts with
 * the query come first, then those whose label has every word, then the
 * rest; group order is kept within each.
 */
export function filterPalette(items: PaletteItem[], query: string): PaletteItem[] {
  const q = query.trim().toLowerCase();
  if (!q) return items;
  const words = q.split(/\s+/);
  const hits = items.filter((it) => {
    const text = `${it.label} ${it.detail ?? ""} ${it.group}`.toLowerCase();
    return words.every((w) => text.includes(w));
  });
  const tier = (it: PaletteItem) => {
    const label = it.label.toLowerCase();
    if (label.startsWith(q) || label.startsWith("/" + q)) return 0;
    return words.every((w) => label.includes(w)) ? 1 : 2;
  };
  return hits.map((it, i) => ({ it, i, t: tier(it) })).sort((a, b) => a.t - b.t || a.i - b.i).map((x) => x.it);
}

/** Whether the palette looks for files as well: a query that isn't a slash command. */
export function searchesFiles(query: string): boolean {
  const q = query.trim();
  if (!q) return false;
  if (q.startsWith("/")) return q.indexOf("/", 1) > 1;
  return true;
}

/**
 * What the palette shows for a query: the files whose names match first
 * (as FindFiles ranked them, not filtered again: it matches loosely), then
 * the passages workspace search found (as it ranked them), then the other
 * items that match. A command query ("/…") shows neither.
 */
export function paletteResults(files: PaletteItem[], items: PaletteItem[], query: string, text: PaletteItem[] = []): PaletteItem[] {
  const rest = filterPalette(items, query);
  return searchesFiles(query) ? [...files, ...text, ...rest] : rest;
}
