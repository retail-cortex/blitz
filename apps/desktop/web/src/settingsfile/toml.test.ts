/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { findSetting, keyAt, readTomlString, searchSettings, settingsCompletions, splitKey, tableAt, type SettingRef } from "./toml";

const file = `# settings
[llm]
provider = "gemini"
  max_retries=3 # a comment

[llm.gemini]
model = "x"
[model_settings."gpt-5.1"]
top_p = 0.9
[permissions]
allow = [
  "shell(ls)",
]
deny = ["shell(rm [x])"]
[[hooks.pre_tool]]
command = "echo"
ui.theme = "dark"
`;

describe("keyAt", () => {
  it.each([
    { line: 1, want: null },
    { line: 2, want: { path: ["llm"], from: 1, to: 4 } },
    { line: 3, want: { path: ["llm", "provider"], from: 0, to: 8 } },
    { line: 4, want: { path: ["llm", "max_retries"], from: 2, to: 13 } },
    { line: 5, want: null },
    { line: 7, want: { path: ["llm", "gemini", "model"], from: 0, to: 5 } },
    { line: 8, want: { path: ["model_settings", "gpt-5.1"], from: 1, to: 25 } },
    { line: 9, want: { path: ["model_settings", "gpt-5.1", "top_p"], from: 0, to: 5 } },
    { line: 11, want: { path: ["permissions", "allow"], from: 0, to: 5 } },
    { line: 12, want: null },
    { line: 14, want: { path: ["permissions", "deny"], from: 0, to: 4 } },
    { line: 15, want: { path: ["hooks", "pre_tool"], from: 2, to: 16 } },
    { line: 16, want: { path: ["hooks", "pre_tool", "command"], from: 0, to: 7 } },
    { line: 17, want: { path: ["hooks", "pre_tool", "ui", "theme"], from: 0, to: 8 } },
    { line: 99, want: null },
  ])("line $line", ({ line, want }) => {
    expect(keyAt(file, line)).toEqual(want);
  });
});

describe("splitKey", () => {
  it.each([
    ["llm", ["llm"]],
    ["llm.gemini", ["llm", "gemini"]],
    [` model_settings . "a.b" `, ["model_settings", "a.b"]],
    [`pricing.'claude-opus-5'.x`, ["pricing", "claude-opus-5", "x"]],
  ])("%s", (s, want) => {
    expect(splitKey(s)).toEqual(want);
  });
});

const ref: SettingRef[] = [
  { key: "llm", type: "table", default: "", doc: "Providers." },
  { key: "llm.provider", type: "string", default: '"gemini"', doc: "The model provider." },
  { key: "model_settings.<model>.top_p", type: "number", default: "", doc: "Nucleus sampling." },
  { key: "hooks.pre_tool[]", type: "array of tables", default: "", doc: "Hooks before a tool." },
  { key: "hooks.pre_tool[].command", type: "string", default: "", doc: "Run with bash." },
];

describe("findSetting", () => {
  it.each([
    [["llm"], "llm"],
    [["llm", "provider"], "llm.provider"],
    [["model_settings", "gpt-5.1", "top_p"], "model_settings.<model>.top_p"],
    [["hooks", "pre_tool"], "hooks.pre_tool[]"],
    [["hooks", "pre_tool", "command"], "hooks.pre_tool[].command"],
    [["llm", "nope"], undefined],
  ])("%j", (key, want) => {
    expect(findSetting(ref, key)?.key).toBe(want);
  });
});

describe("searchSettings", () => {
  it.each([
    ["", 5],
    ["model provider", 1],
    ["HOOKS bash", 1],
    ["sampling top", 1],
    ["nothing", 0],
  ])("%s", (q, n) => {
    expect(searchSettings(ref, q)).toHaveLength(n);
  });
});

describe("tableAt", () => {
  it.each([
    [1, []],
    [3, ["llm"]],
    [8, ["llm", "gemini"]],
    [10, ["model_settings", "gpt-5.1"]],
    [17, ["hooks", "pre_tool"]],
  ])("line %i", (line, want) => expect(tableAt(file, line)).toEqual(want));
});

describe("settingsCompletions", () => {
  const more: SettingRef[] = [
    ...ref,
    { key: "llm.max_retries", type: "integer", default: "3", doc: "Retries." },
    { key: "llm.stream", type: "boolean", default: "true", doc: "Streams." },
    { key: "ui", type: "table", default: "", doc: "The interface." },
  ];
  const labels = (text: string, line: number, before: string) => settingsCompletions(text, line, before, more)?.options.map((o) => o.label);
  const doc = "[llm]\nprovider = \"x\"\n\n[[hooks.pre_tool]]\n\n";
  it.each([
    { name: "tables in a header", line: 3, before: "[", want: ["llm", "ui"] },
    { name: "tables typed so far", line: 3, before: "[ l", want: ["llm"] },
    { name: "arrays of tables in [[", line: 3, before: "[[h", want: ["hooks.pre_tool"] },
    { name: "the table's keys not set yet", line: 3, before: "", want: ["max_retries", "stream"] },
    { name: "keys typed so far", line: 3, before: "  st", want: ["stream"] },
    { name: "an array of tables' keys", line: 5, before: "", want: ["command"] },
    { name: "booleans", line: 3, before: "stream = ", want: ["true", "false"] },
    { name: "a value typed so far", line: 3, before: "stream = f", want: ["false"] },
    { name: "the default", line: 3, before: "max_retries =", want: ["3"] },
    { name: "a quoted default", line: 3, before: 'provider = "g', want: ['"gemini"'] },
    { name: "nothing in a comment", line: 3, before: "# st", want: undefined },
    { name: "nothing for an unknown key", line: 3, before: "nope = ", want: undefined },
  ])("$name", ({ line, before, want }) => expect(labels(doc, line, before)).toEqual(want));

  it("inserts what TOML needs, from where the word starts", () => {
    const c = settingsCompletions(doc, 3, "  st", more)!;
    expect(c.from).toBe(2);
    expect(c.options[0].apply).toBe("stream = ");
    expect(c.options[0].setting?.doc).toBe("Streams.");
    expect(settingsCompletions(doc, 3, 'provider = "g', more)!.from).toBe(11);
  });
});

describe("readTomlString", () => {
  it.each([
    { name: "table entry", text: '[tools]\nterminal_shell = "wsl:Ubuntu-24.04"\n', path: ["tools", "terminal_shell"], want: "wsl:Ubuntu-24.04" },
    { name: "escaped Windows path", text: '[tools]\nterminal_shell = "C:\\\\Program Files\\\\Git\\\\bin\\\\bash.exe" # comment\n', path: ["tools", "terminal_shell"], want: "C:\\Program Files\\Git\\bin\\bash.exe" },
    { name: "single-quoted literal", text: "[tools]\nterminal_shell = 'C:\\Windows\\System32\\wsl.exe'\n", path: ["tools", "terminal_shell"], want: "C:\\Windows\\System32\\wsl.exe" },
    { name: "top-level dotted key", text: 'tools.terminal_shell = "wsl"\n', path: ["tools", "terminal_shell"], want: "wsl" },
    { name: "different table ignored", text: '[other]\nterminal_shell = "sh"\n', path: ["tools", "terminal_shell"], want: "" },
    { name: "commented out", text: '[tools]\n# terminal_shell = "wsl"\n', path: ["tools", "terminal_shell"], want: "" },
    { name: "absent", text: "", path: ["tools", "terminal_shell"], want: "" },
  ])("$name", ({ text, path, want }) => {
    expect(readTomlString(text, path)).toBe(want);
  });
});
