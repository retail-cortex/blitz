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

import { describe, expect, it } from "vitest";
import { t } from "./i18n";
import {
  allCommands,
  builtins,
  commandArgHint,
  defaultCommandPick,
  filterPalette,
  groupCommands,
  helpText,
  knownCommand,
  listedCommands,
  matchCommands,
  paletteResults,
  parseCommand,
  searchesFiles,
  shortcutLabel,
  terminalShortcut,
  type CommandSpec,
} from "./commands";

const custom: CommandSpec[] = [
  { name: "review", description: "Review changes", source: "bundled" },
  { name: "db:migrate", args: "<name>", description: "Write a migration", source: "project" },
  { name: "plan", description: "A project command shadowed by the built-in", source: "project" },
];

describe("commands", () => {
  // N26 desktop-1#31: the palette showed ⌘ on Linux and Windows too.
  it.each([
    { mac: true, shift: true, want: "⇧⌘F" },
    { mac: true, shift: false, want: "⌘F" },
    { mac: false, shift: true, want: "Ctrl+Shift+F" },
    { mac: false, shift: false, want: "Ctrl+F" },
  ])("writes a shortcut as the platform does ($want)", ({ mac, shift, want }) => expect(shortcutLabel("F", shift, mac)).toBe(want));
  it("writes the terminal drawer's key with Control on every system", () => expect([terminalShortcut(true), terminalShortcut(false)]).toEqual(["⌃`", "Ctrl+`"]));
  // N26 desktop-1#3: the composer said "Run /x" in English.
  it("offers the workspace's commands, a missing description through i18n", () => {
    expect(listedCommands([{ name: "deploy", argumentHint: "<env>", description: "", source: "" }, { name: "x", argumentHint: "", description: "Do x", source: "user" }])).toEqual([
      { name: "deploy", args: "<env>", description: t("desktop.cmd.run", { name: "deploy" }), source: "project" },
      { name: "x", args: undefined, description: "Do x", source: "user" },
    ]);
  });
  it("parses a composer line", () => {
    expect(parseCommand("/compact the API design")).toEqual({ name: "compact", args: "the API design" });
    expect(parseCommand("  /Undo  ")).toEqual({ name: "undo", args: "" });
    expect(parseCommand("/plan add\nmulti-line goal")).toEqual({ name: "plan", args: "add\nmulti-line goal" });
    expect(parseCommand("fix /etc/hosts")).toBeUndefined();
    expect(parseCommand("/")).toBeUndefined();
    expect(parseCommand("//not a command")).toBeUndefined();
    expect(parseCommand("/usr/bin is odd")).toBeUndefined(); // a path, not a command
    expect(parseCommand("/3d-render the logo")).toEqual({ name: "3d-render", args: "the logo" }); // a digit first, as the engine allows
    // /skills update and /agents update: the bundled update commands.
    expect(parseCommand("/skills update the auth spec")).toEqual({ name: "skills-update", args: "the auth spec" });
    expect(parseCommand("/Agents UPDATE")).toEqual({ name: "agents-update", args: "" });
    expect(parseCommand("/rules update")).toEqual({ name: "rules-update", args: "" });
    expect(parseCommand("/skills updated")).toEqual({ name: "skills", args: "updated" });
    expect(parseCommand("/review update")).toEqual({ name: "review", args: "update" });
    expect(parseCommand("/set effort=high")).toEqual({ name: "config", args: "effort=high" });
  });

  it("offers matches while the name is typed", () => {
    const all = allCommands(custom);
    expect(matchCommands("/co", all).map((c) => c.name)).toEqual(["compact", "context", "copy", "cost", "connect", "config"]);
    expect(matchCommands("/snap", all).map((c) => c.name)).toEqual(["session"]); // by its description
    expect(matchCommands("/mode", allCommands([])).map((c) => c.name)[0]).toBe("mode"); // typed in full, ahead of /model
    expect(matchCommands("/migr", all).map((c) => c.name)).toEqual(["db:migrate"]);
    expect(matchCommands("/cost now", all)).toEqual([]); // past the name
    expect(matchCommands("hello", all)).toEqual([]);
    expect(matchCommands("/", all)).toHaveLength(all.length);
    expect(matchCommands("  /co", all).map((c) => c.name)).toEqual(["compact", "context", "copy", "cost", "connect", "config"]); // a stray space
    expect(matchCommands("\n/", all)).toHaveLength(all.length); // a stray new line
    expect(matchCommands("text\n/", all)).toEqual([]); // not the whole message
  });

  it("groups matched commands into /help's categories without truncating", () => {
    const all = allCommands([
      ...custom,
      { name: "deploy", description: "Deploy app", source: "user" },
      { name: "ext", description: "Custom source", source: "custom-src" as CommandSpec["source"] },
    ]);
    const sections = groupCommands(matchCommands("/", all));
    const titles = sections.map((s) => s.title);
    expect(titles.indexOf(t("help.group.session"))).toBe(0);
    expect(titles.indexOf(t("help.group.agents"))).toBeGreaterThan(titles.indexOf(t("help.group.session")));
    expect(titles.indexOf(t("help.group.settings"))).toBeGreaterThan(titles.indexOf(t("help.group.safety")));
    expect(titles.indexOf(t("help.source.bundled"))).toBeGreaterThan(titles.indexOf(t("help.group.settings")));
    expect(titles.indexOf(t("help.source.project"))).toBeGreaterThan(titles.indexOf(t("help.source.bundled")));
    expect(titles.indexOf(t("help.source.user"))).toBeGreaterThan(titles.indexOf(t("help.source.project")));
    expect(titles.some((title) => title.includes(t("desktop.help.custom")))).toBe(true);
    expect(sections.flatMap((s) => s.commands)).toHaveLength(all.length);

    // Filtered queries omit empty groups.
    const coSections = groupCommands(matchCommands("/co", all));
    expect(coSections.map((s) => s.id)).toEqual(["group:session", "group:extensions", "group:settings"]);
    expect(coSections[0].commands.map((c) => c.name)).toEqual(["compact", "context", "copy", "cost"]);
  });

  it("selects the exact or prefix command in grouped visual order", () => {
    const all = allCommands(custom);
    const modeFlat = groupCommands(matchCommands("/mode", all)).flatMap((s) => s.commands);
    const modePick = defaultCommandPick("/mode", modeFlat);
    expect(modeFlat[modePick].name).toBe("mode");

    const allFlat = groupCommands(matchCommands("/", all)).flatMap((s) => s.commands);
    expect(defaultCommandPick("/", allFlat)).toBe(0);

    const modFlat = groupCommands(matchCommands("/mod", all)).flatMap((s) => s.commands);
    expect(modFlat[defaultCommandPick("/mod", modFlat)].name).toBe("model");

    const snapFlat = groupCommands(matchCommands("/snap", all)).flatMap((s) => s.commands);
    expect(defaultCommandPick("/snap", snapFlat)).toBe(0);
  });

  it("provides usage hints and completable options for /cmd arguments", () => {
    const all = allCommands(custom);
    expect(commandArgHint("/mode", all)).toBeNull();
    expect(commandArgHint("/unknown ", all)).toBeNull();
    expect(commandArgHint("hello world", all)).toBeNull();
    expect(commandArgHint("/plan line1\nline2", all)).toBeNull();

    const modeHint = commandArgHint("/mode ", all)!;
    expect(modeHint.usage).toBe("/mode [auto|default|accept-edits|plan|dont-ask|bypass]");
    expect(modeHint.options.map((o) => o.value)).toEqual(["auto", "default", "accept-edits", "plan", "dont-ask", "bypass"]);
    expect(modeHint.options[0]).toMatchObject({ value: "auto", insert: "/mode auto", exact: false });

    const modeExact = commandArgHint("/mode plan", all)!;
    expect(modeExact.options).toHaveLength(1);
    expect(modeExact.options[0]).toMatchObject({ value: "plan", insert: "/mode plan", exact: true });

    const effortHint = commandArgHint("/effort h", all)!;
    expect(effortHint.options.map((o) => o.value)).toEqual(["high"]);
    expect(effortHint.options[0].insert).toBe("/effort high");

    const themeHint = commandArgHint("/theme ", all)!;
    expect(themeHint.options.map((o) => o.value)).toEqual(["system", "light", "dark"]);

    const skillsHint = commandArgHint("/skills ", all)!;
    expect(skillsHint.options.map((o) => o.value)).toEqual(["list", "show", "search", "install", "registry", "update"]);
    expect(skillsHint.options.find((o) => o.value === "show")?.insert).toBe("/skills show ");
    expect(skillsHint.options.find((o) => o.value === "update")?.insert).toBe("/skills update");

    expect(commandArgHint("/agents ", all)?.options.map((o) => o.value)).toEqual(["update"]);
    expect(commandArgHint("/rules ", all)?.options.map((o) => o.value)).toEqual(["update"]);

    // Free-text commands and multi-word args still show usage + description with no options.
    const planHint = commandArgHint("/plan ", all)!;
    expect(planHint.usage).toBe("/plan <goal>");
    expect(planHint.options).toEqual([]);
    expect(commandArgHint("/skills show pdf", all)?.options).toEqual([]);

    // /set alias resolves to /config usage.
    expect(commandArgHint("/set ", all)?.command.name).toBe("config");
  });

  it("lets built-ins win and lists everything in /help", () => {
    const all = allCommands(custom);
    expect(all.filter((c) => c.name === "plan")).toHaveLength(1);
    expect(all.find((c) => c.name === "plan")?.source).toBe("builtin");
    const help = helpText(all);
    expect(help).toContain("`/db:migrate <name>`");
    expect(help).toContain("`/undo [--force]`");
    expect(help).toContain("`/mode [auto\\|default\\|accept-edits\\|plan\\|dont-ask\\|bypass]`"); // pipes escaped in the table
    expect(builtins().every((b) => help.includes(`/${b.name}`))).toBe(true);
  });
});

describe("filterPalette", () => {
  const noop = () => {};
  const items = [
    { group: "Commands", label: "/cost", detail: "Tokens and cost", run: noop },
    { group: "Commands", label: "/compact", detail: "Summarize older turns", run: noop },
    { group: "Workspaces", label: "Shop", detail: "/Users/me/shop", run: noop },
    { group: "Settings", label: "Dark theme", run: noop },
  ];
  it("matches every word, label starts first", () => {
    expect(filterPalette(items, "").length).toBe(4);
    expect(filterPalette(items, "co").map((i) => i.label)).toEqual(["/cost", "/compact"]);
    expect(filterPalette(items, "older sum").map((i) => i.label)).toEqual(["/compact"]);
    expect(filterPalette(items, "shop").map((i) => i.label)).toEqual(["Shop"]);
    expect(filterPalette(items, "theme").map((i) => i.label)).toEqual(["Dark theme"]);
    expect(filterPalette(items, "workspaces").map((i) => i.label)).toEqual(["Shop"]); // by group
    expect(filterPalette(items, "nothing like it")).toEqual([]);
    // A label match beats a description match, whatever the group order.
    const withView = [{ group: "Commands", label: "/review", detail: "Review the uncommitted changes", run: noop }, { group: "View", label: "Show the changes", run: noop }];
    expect(filterPalette(withView, "changes").map((i) => i.label)).toEqual(["Show the changes", "/review"]);
  });
});

describe("paletteResults", () => {
  const noop = () => {};
  const files = [
    { group: "Files", label: "discount.go", detail: "internal/cart", run: noop },
    { group: "Files", label: "discount_test.go", detail: "internal/cart", run: noop },
  ];
  const items = [
    { group: "Commands", label: "/diff", detail: "Show the changes", run: noop },
    { group: "Chats", label: "Fix the discount rounding", run: noop },
    { group: "Settings", label: "Dark theme", run: noop },
  ];
  it.each([
    { name: "files first, then what matches", query: "disc", want: ["discount.go", "discount_test.go", "Fix the discount rounding"] },
    { name: "files aren't filtered again", query: "dsc", want: ["discount.go", "discount_test.go"] },
    { name: "a command shows no files", query: "/di", want: ["/diff"] },
    { name: "nothing typed: no files", query: "  ", want: ["/diff", "Fix the discount rounding", "Dark theme"] },
  ])("$name", ({ query, want }) => {
    expect(paletteResults(files, items, query).map((i) => i.label)).toEqual(want);
  });

  it("passages come after the files, before the rest; never for a command", () => {
    const text = [{ group: "In the workspace", label: "internal/cart/cart.go:42", detail: "discount applied per line", run: noop }];
    expect(paletteResults(files, items, "disc", text).map((i) => i.label)).toEqual(["discount.go", "discount_test.go", "internal/cart/cart.go:42", "Fix the discount rounding"]);
    expect(paletteResults(files, items, "/di", text).map((i) => i.label)).toEqual(["/diff"]);
  });

  it.each([
    ["cart", true],
    ["discount.go:12", true],
    ["/ext/ro/lib.ts", true],
    ["C:/ext/ro/lib.ts", true],
    ["", false],
    ["   ", false],
    ["/", false],
    ["//", false],
    ["/help", false],
    ["/compact", false],
    [" /cost", false],
  ])("searches files for %j: %s", (query, want) => {
    expect(searchesFiles(query)).toBe(want);
  });
});

describe("help", () => {
  it("lists the built-ins in the terminal's groups, then the custom commands by source, and what's terminal-only", () => {
    const text = helpText(allCommands([
      { name: "zeta", description: "z", source: "project" },
      { name: "alpha", description: "a", source: "project" },
      { name: "spec", description: "s", source: "bundled" },
    ]));
    const at = (s: string) => text.indexOf(s);
    expect(at("**Session**")).toBeGreaterThan(0);
    expect(at("**Session**")).toBeLessThan(at("**Agents and models**"));
    expect(at("**Permissions and safety**")).toBeLessThan(at("**Settings**"));
    expect(at("`/compact")).toBeLessThan(at("`/copy"));
    expect(at("**Built into Blitz**")).toBeLessThan(at("**This project's**"));
    expect(at("`/alpha`")).toBeLessThan(at("`/zeta`"));
    expect(text).toContain("`/clear`");
    expect(text).toContain("!<command>"); // the composer runs it: said, not listed as terminal-only
  });
});


describe("knownCommand", () => {
  it.each([
    ["setup", [], true],
    ["reflect", [], true],
    ["deploy", [], false],
    ["deploy", [{ name: "deploy", description: "Ship it", source: "project" }], true],
  ] as [string, CommandSpec[], boolean][])("%s with %j", (name, all, want) => expect(knownCommand(name, all)).toBe(want));
});
