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

// Unit tests for the generalized editor host bridge (.agents/specs/014 JB-01):
// verifies both the JetBrains JCEF adapter and VS Code regression behavior.

import { Window } from "happy-dom";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import {
  editorConfig,
  editorHost,
  editorHostKind,
  editorIsDark,
  onEditorMessage,
  onEditorThemeChange,
  resetEditorHost,
  toEditor,
  type EditorConfig,
  type FromEditor,
  type JetBrainsBridge,
  type ToEditor,
} from "./host";

const win = new Window({ url: "http://127.0.0.1:4321/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

const flushMutations = () => new Promise<void>((r) => setTimeout(r, 10));

function setWindowGlobals(opts: {
  blitzEditor?: EditorConfig;
  acquireVsCodeApi?: () => { postMessage(msg: unknown): void };
  blitzJetBrains?: JetBrainsBridge;
}) {
  const w = win as unknown as Window & {
    blitzEditor?: EditorConfig;
    acquireVsCodeApi?: () => { postMessage(msg: unknown): void };
    blitzJetBrains?: JetBrainsBridge;
  };
  w.blitzEditor = opts.blitzEditor;
  w.acquireVsCodeApi = opts.acquireVsCodeApi;
  w.blitzJetBrains = opts.blitzJetBrains;
}

beforeAll(() => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "MutationObserver", "MessageEvent", "CustomEvent", "Event"]) {
    vi.stubGlobal(name, w[name]);
  }
});

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

beforeEach(() => {
  resetEditorHost();
  setWindowGlobals({});
  win.document.body.className = "";
  delete win.document.body.dataset.jetbrainsTheme;
});

afterEach(() => {
  resetEditorHost();
  setWindowGlobals({});
});

describe("host bridge outside an editor (JB-01)", () => {
  it("reports no editor config or host adapter when blitzEditor is absent", () => {
    expect(editorConfig()).toBeUndefined();
    expect(editorHostKind()).toBeUndefined();
    expect(editorHost()).toBeUndefined();
    expect(editorIsDark()).toBe(false);
    expect(() => toEditor({ type: "ready" })).not.toThrow();
  });
});

describe("VS Code host adapter regression (JB-01)", () => {
  const baseConfig: EditorConfig = { dir: "/w/app", api: "http://127.0.0.1:4321", token: "tok" };

  it("defaults to vscode when host is omitted and caches acquireVsCodeApi", () => {
    const sent: unknown[] = [];
    const acquire = vi.fn(() => ({ postMessage: (m: unknown) => sent.push(m) }));
    setWindowGlobals({ blitzEditor: baseConfig, acquireVsCodeApi: acquire });

    expect(editorHostKind()).toBe("vscode");
    expect(editorHost()?.kind).toBe("vscode");

    const msgs: ToEditor[] = [
      { type: "ready" },
      { type: "open", path: "src/main.ts", line: 10, column: 2 },
      { type: "diff", diff: "--- a/x\n+++ b/x\n", title: "edit x" },
      { type: "notify", title: "Done", body: "Finished" },
    ];
    for (const m of msgs) toEditor(m);

    expect(acquire).toHaveBeenCalledTimes(1);
    expect(sent).toEqual(msgs);
  });

  it("delivers compose and addToContext messages while ignoring unknown events", () => {
    setWindowGlobals({ blitzEditor: { ...baseConfig, host: "vscode" } });
    const received: FromEditor[] = [];
    const stop = onEditorMessage((m) => received.push(m));

    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "compose", text: "explain this" } }));
    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "addToContext", path: "README.md" } }));
    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "other", value: 1 } }));
    win.dispatchEvent(new win.MessageEvent("message", { data: null }));
    stop();
    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "compose", text: "after stop" } }));

    expect(received).toEqual([
      { type: "compose", text: "explain this" },
      { type: "addToContext", path: "README.md" },
    ]);
  });

  it.each([
    ["vscode-dark", true],
    ["vscode-high-contrast", true],
    ["vscode-light", false],
    ["", false],
  ])("detects VS Code dark theme from body class %j -> %s", (cls, want) => {
    setWindowGlobals({ blitzEditor: baseConfig });
    win.document.body.className = cls;
    expect(editorIsDark()).toBe(want);
  });

  it("notifies on VS Code body class changes and stops after unsubscribe", async () => {
    setWindowGlobals({ blitzEditor: baseConfig });
    const seen: boolean[] = [];
    const stop = onEditorThemeChange((d) => seen.push(d));

    win.document.body.className = "vscode-dark";
    await flushMutations();
    win.document.body.className = "vscode-light";
    await flushMutations();
    stop();
    win.document.body.className = "vscode-dark";
    await flushMutations();

    expect(seen).toEqual([true, false]);
  });
});

describe("JetBrains JCEF host adapter (JB-01)", () => {
  const jbConfig: EditorConfig = {
    dir: "/w/app",
    api: "http://127.0.0.1:5123",
    token: "jb-tok",
    host: "jetbrains",
    theme: "dark",
  };

  it("detects jetbrains via config.host or window.blitzJetBrains bridge", () => {
    const bridge: JetBrainsBridge = { postMessage: vi.fn() };
    setWindowGlobals({ blitzEditor: { dir: "/w/app", api: "http://127.0.0.1:5123", token: "t" }, blitzJetBrains: bridge });
    expect(editorHostKind()).toBe("jetbrains");

    resetEditorHost();
    setWindowGlobals({ blitzEditor: jbConfig, blitzJetBrains: bridge });
    expect(editorHostKind()).toBe("jetbrains");
    expect(editorHost()?.kind).toBe("jetbrains");
  });

  it("serializes outbound ToEditor messages as JSON strings to blitzJetBrains without touching VS Code API", () => {
    const payloads: string[] = [];
    const acquire = vi.fn(() => ({ postMessage: vi.fn() }));
    setWindowGlobals({
      blitzEditor: jbConfig,
      acquireVsCodeApi: acquire,
      blitzJetBrains: { postMessage: (p) => payloads.push(p) },
    });

    const msgs: ToEditor[] = [
      { type: "ready" },
      { type: "open", path: "pkg/service/server.go", line: 42, column: 3 },
      { type: "diff", diff: "--- a/a.go\n+++ b/a.go\n", title: "update a.go" },
      { type: "notify", title: "Blitz", body: "Turn completed" },
    ];
    for (const m of msgs) toEditor(m);

    expect(acquire).not.toHaveBeenCalled();
    expect(payloads.map((p) => JSON.parse(p))).toEqual(msgs);
  });

  it("accepts both object and JSON-stringified inbound messages and filters theme/invalid payloads", () => {
    setWindowGlobals({ blitzEditor: jbConfig, blitzJetBrains: { postMessage: vi.fn() } });
    const received: FromEditor[] = [];
    const stop = onEditorMessage((m) => received.push(m));

    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "compose", text: "refactor func" } }));
    win.dispatchEvent(new win.MessageEvent("message", { data: JSON.stringify({ type: "addToContext", path: "src/App.kt" }) }));
    win.dispatchEvent(new win.MessageEvent("message", { data: JSON.stringify({ type: "theme", dark: false }) }));
    win.dispatchEvent(new win.MessageEvent("message", { data: "{not valid json" }));
    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "compose", text: 123 } }));
    stop();
    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "addToContext", path: "ignored.kt" } }));

    expect(received).toEqual([
      { type: "compose", text: "refactor func" },
      { type: "addToContext", path: "src/App.kt" },
    ]);
  });

  interface ThemeCase {
    bridgeDark?: boolean;
    bodyClass?: string;
    dataAttr?: string;
    configTheme: "light" | "dark";
  }

  const themeCases: [string, ThemeCase, boolean][] = [
    ["bridge isDark() returns true", { bridgeDark: true, bodyClass: "jetbrains-light", dataAttr: "light", configTheme: "light" }, true],
    ["bridge isDark() returns false", { bridgeDark: false, bodyClass: "jetbrains-dark", dataAttr: "dark", configTheme: "dark" }, false],
    ["body class jetbrains-dark", { bodyClass: "jetbrains-dark", configTheme: "light" }, true],
    ["body class jetbrains-light", { bodyClass: "jetbrains-light", configTheme: "dark" }, false],
    ["body dataset data-jetbrains-theme=dark", { dataAttr: "dark", configTheme: "light" }, true],
    ["body dataset data-jetbrains-theme=light", { dataAttr: "light", configTheme: "dark" }, false],
    ["config.theme=dark fallback", { configTheme: "dark" }, true],
    ["config.theme=light fallback", { configTheme: "light" }, false],
  ];

  it.each(themeCases)("resolves JetBrains dark theme precedence: %s -> %s", (_label, spec, want) => {
    const bridge: JetBrainsBridge = {
      postMessage: vi.fn(),
      ...(spec.bridgeDark !== undefined ? { isDark: () => spec.bridgeDark! } : {}),
    };
    setWindowGlobals({
      blitzEditor: { ...jbConfig, theme: spec.configTheme },
      blitzJetBrains: bridge,
    });
    if (spec.bodyClass) win.document.body.className = spec.bodyClass;
    if (spec.dataAttr) win.document.body.dataset.jetbrainsTheme = spec.dataAttr;
    expect(editorIsDark()).toBe(want);
  });

  it("subscribes to JetBrains theme changes via message, CustomEvent, and body mutations", async () => {
    setWindowGlobals({ blitzEditor: jbConfig, blitzJetBrains: { postMessage: vi.fn() } });
    const seen: boolean[] = [];
    const stop = onEditorThemeChange((d) => seen.push(d));

    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "theme", dark: false } }));
    win.dispatchEvent(new win.MessageEvent("message", { data: JSON.stringify({ type: "theme", dark: true }) }));
    win.dispatchEvent(new win.CustomEvent("blitz:theme", { detail: { dark: false } }));
    win.document.body.className = "jetbrains-dark";
    await flushMutations();
    win.document.body.className = "";
    win.document.body.dataset.jetbrainsTheme = "light";
    await flushMutations();

    stop();
    win.dispatchEvent(new win.MessageEvent("message", { data: { type: "theme", dark: true } }));
    win.dispatchEvent(new win.CustomEvent("blitz:theme", { detail: { dark: true } }));
    win.document.body.className = "jetbrains-dark";
    await flushMutations();

    expect(seen).toEqual([false, true, false, true, false]);
  });
});
