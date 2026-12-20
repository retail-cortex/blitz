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

import { Window } from "happy-dom";
import { act, createElement } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import {
  extractSessionPrompts,
  historyStorageKey,
  loadPromptHistory,
  maxPromptHistory,
  mergeSessionHistory,
  PromptHistoryNavigator,
  savePromptHistory,
  type SessionHistoryMessage,
  usePromptHistory,
} from "./usePromptHistory";

function makeMemoryStorage(): Storage {
  const data = new Map<string, string>();
  return {
    get length() {
      return data.size;
    },
    clear: () => data.clear(),
    getItem: (k: string) => data.get(k) ?? null,
    key: (i: number) => [...data.keys()][i] ?? null,
    removeItem: (k: string) => {
      data.delete(k);
    },
    setItem: (k: string, v: string) => {
      data.set(k, v);
    },
  };
}

describe("prompt history pure helpers", () => {
  it("extracts user-authored prompts and steers while excluding system-injected and model messages", () => {
    const messages: SessionHistoryMessage[] = [
      { role: "user", kind: "", text: "first prompt\r\nsecond line" },
      { role: "model", kind: "", text: "assistant answer" },
      { role: "user", kind: "hook", text: "stop hook prompt" },
      { role: "user", kind: "plan", text: "approved plan go-ahead" },
      { role: "user", kind: "task", text: "background task finished" },
      { role: "user", kind: "spoken", text: "voice transcript" },
      { role: "user", kind: "steer", text: "focus on tests" },
      { role: "user", kind: "steer", text: "focus on tests" },
      { role: "user", kind: "", text: "   \n\t  " },
      { role: "user", kind: "", text: "inspect screenshot\n[images: shot.png]" },
    ];

    expect(extractSessionPrompts(messages)).toEqual([
      "first prompt\nsecond line",
      "focus on tests",
      "inspect screenshot",
    ]);
  });

  it.each([
    {
      name: "seeds from session prompts when local history is empty",
      persisted: [],
      session: ["alpha", "beta"],
      want: ["alpha", "beta"],
    },
    {
      name: "keeps local slash and shell commands when session transcript is empty",
      persisted: ["/help", "!git status"],
      session: [],
      want: ["/help", "!git status"],
    },
    {
      name: "preserves interleaved local slash and shell commands alongside session prompts",
      persisted: ["first", "/help", "!git status", "second", "/si status"],
      session: ["first", "second"],
      want: ["first", "/help", "!git status", "second", "/si status"],
    },
    {
      name: "appends newer session prompts from CLI or another tab while keeping local commands",
      persisted: ["first", "/help", "second"],
      session: ["first", "second", "third from cli"],
      want: ["first", "/help", "second", "third from cli"],
    },
    {
      name: "prepends earlier session prompts missing from local storage",
      persisted: ["/help", "second"],
      session: ["zero", "first", "second"],
      want: ["zero", "first", "/help", "second"],
    },
  ])("mergeSessionHistory: $name", ({ persisted, session, want }) => {
    expect(mergeSessionHistory(persisted, session)).toEqual(want);
  });

  it("navigates backward/forward, preserves and restores unsent drafts, and clamps at oldest entry", () => {
    const nav = new PromptHistoryNavigator(["first", "/help", "!git status"]);

    expect(nav.isBrowsing).toBe(false);
    expect(nav.next()).toBeNull();

    // First prev snapshots draft and recalls newest entry.
    expect(nav.prev("wip draft")).toBe("!git status");
    expect(nav.isBrowsing).toBe(true);
    expect(nav.prev("!git status")).toBe("/help");
    expect(nav.prev("/help")).toBe("first");
    // Clamped at index 0.
    expect(nav.prev("first")).toBeNull();
    expect(nav.isBrowsing).toBe(true);

    // Step forward and restore unsent draft.
    expect(nav.next()).toBe("/help");
    expect(nav.isBrowsing).toBe(true);
    expect(nav.next()).toBe("!git status");
    expect(nav.isBrowsing).toBe(true);
    expect(nav.next()).toBe("wip draft");
    expect(nav.isBrowsing).toBe(false);
    expect(nav.next()).toBeNull();
  });

  it("suppresses blanks and consecutive duplicates, normalizes CRLF, and enforces the 200-entry cap", () => {
    const nav = new PromptHistoryNavigator();
    expect(nav.prev("draft")).toBeNull();

    expect(nav.push("   \r\n\t ")).toBe(false);
    expect(nav.push("line1\r\nline2")).toBe(true);
    expect(nav.push("line1\nline2")).toBe(false);
    expect(nav.push("/help")).toBe(true);
    // Non-consecutive duplicate is allowed.
    expect(nav.push("line1\nline2")).toBe(true);
    expect(nav.items).toEqual(["line1\nline2", "/help", "line1\nline2"]);

    // Cap enforcement at 200 entries keeps the newest entries.
    const capped = new PromptHistoryNavigator();
    for (let i = 1; i <= maxPromptHistory + 25; i++) {
      capped.push(`prompt-${i}`);
    }
    expect(capped.items).toHaveLength(maxPromptHistory);
    expect(capped.items[0]).toBe("prompt-26");
    expect(capped.items[capped.items.length - 1]).toBe(`prompt-${maxPromptHistory + 25}`);
  });

  it("persists to localStorage per (dir, sessionId), enforces cap, and handles corrupted JSON", () => {
    const storage = makeMemoryStorage();

    savePromptHistory("/repo-a", "sess-1", ["first", "/help", "!ls", "/help", "   ", "first\r\nmore"], storage);
    savePromptHistory("/repo-a", "sess-2", ["other session"], storage);
    savePromptHistory("/repo-b", "sess-1", ["other repo"], storage);

    expect(storage.getItem(historyStorageKey("/repo-a", "sess-1"))).not.toBeNull();
    expect(loadPromptHistory("/repo-a", "sess-1", storage)).toEqual(["first", "/help", "!ls", "/help", "first\nmore"]);
    expect(loadPromptHistory("/repo-a", "sess-2", storage)).toEqual(["other session"]);
    expect(loadPromptHistory("/repo-b", "sess-1", storage)).toEqual(["other repo"]);

    // Saving empty clears key.
    savePromptHistory("/repo-a", "sess-2", [], storage);
    expect(storage.getItem(historyStorageKey("/repo-a", "sess-2"))).toBeNull();

    // Cap enforcement in savePromptHistory.
    const many = Array.from({ length: maxPromptHistory + 10 }, (_, i) => `item-${i + 1}`);
    savePromptHistory("/repo-a", "sess-cap", many, storage);
    const loaded = loadPromptHistory("/repo-a", "sess-cap", storage);
    expect(loaded).toHaveLength(maxPromptHistory);
    expect(loaded[0]).toBe("item-11");
    expect(loaded[loaded.length - 1]).toBe(`item-${maxPromptHistory + 10}`);

    // Corrupted JSON and non-array payloads fail closed.
    storage.setItem(historyStorageKey("/repo-a", "sess-bad"), "{invalid");
    expect(loadPromptHistory("/repo-a", "sess-bad", storage)).toEqual([]);
    storage.setItem(historyStorageKey("/repo-a", "sess-obj"), '{"a":1}');
    expect(loadPromptHistory("/repo-a", "sess-obj", storage)).toEqual([]);
  });
});

describe("usePromptHistory hook", () => {
  const win = new Window({ url: "http://localhost/" });
  win.document.write("<!doctype html><html><head></head><body></body></html>");
  let createRoot: typeof import("react-dom/client").createRoot;
  let root: Root | undefined;
  let host: HTMLDivElement | undefined;

  beforeAll(async () => {
    const w = win as unknown as Record<string, unknown>;
    for (const name of ["window", "document", "HTMLElement", "Node", "localStorage"]) {
      vi.stubGlobal(name, w[name]);
    }
    vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
    ({ createRoot } = await import("react-dom/client"));
  });

  afterAll(() => {
    vi.unstubAllGlobals();
    void win.happyDOM.close();
  });

  afterEach(async () => {
    await act(async () => {
      root?.unmount();
    });
    host?.remove();
    root = host = undefined;
    win.localStorage.clear();
  });

  it("isolates sessions, seeds from loaded session messages while keeping commands, and resets browsing on switch", () => {
    type Api = ReturnType<typeof usePromptHistory>;
    let api!: Api;

    function Harness({ dir, sessionId }: { dir: string; sessionId: string }) {
      api = usePromptHistory(dir, sessionId);
      return null;
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    act(() => root!.render(createElement(Harness, { dir: "/repo", sessionId: "s1" })));
    act(() => {
      api.record("hello");
      api.record("/help");
      api.record("!git status");
    });

    // Enter browsing mode in s1.
    let recalled: string | null = null;
    act(() => {
      recalled = api.prev("draft");
    });
    expect(recalled).toBe("!git status");
    expect(api.isBrowsing).toBe(true);

    // Seed s2 right before switching to s2 (matching Conversation.show()).
    act(() => {
      api.seed("s2", [
        { role: "user", kind: "", text: "s2 prompt" },
        { role: "model", kind: "", text: "answer" },
        { role: "user", kind: "hook", text: "ignored hook" },
        { role: "user", kind: "steer", text: "s2 steer" },
      ]);
      root!.render(createElement(Harness, { dir: "/repo", sessionId: "s2" }));
    });

    expect(api.isBrowsing).toBe(false);
    act(() => {
      recalled = api.prev("");
    });
    expect(recalled).toBe("s2 steer");
    act(() => {
      recalled = api.prev("s2 steer");
    });
    expect(recalled).toBe("s2 prompt");
    act(() => {
      recalled = api.prev("s2 prompt");
    });
    expect(recalled).toBeNull();

    // Switch back to s1 and re-seed with its LLM transcript: local /help and !git status survive.
    act(() => {
      api.seed("s1", [{ role: "user", kind: "", text: "hello" }]);
      root!.render(createElement(Harness, { dir: "/repo", sessionId: "s1" }));
    });
    expect(api.isBrowsing).toBe(false);
    act(() => {
      recalled = api.prev("");
    });
    expect(recalled).toBe("!git status");
    act(() => {
      recalled = api.prev("!git status");
    });
    expect(recalled).toBe("/help");
    act(() => {
      recalled = api.prev("/help");
    });
    expect(recalled).toBe("hello");
  });
});
