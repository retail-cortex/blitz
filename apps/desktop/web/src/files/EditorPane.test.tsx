/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import path from "node:path";
import { EditorState } from "@codemirror/state";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";

const stubs = vi.hoisted(() => ({
  openDocument: vi.fn(async (_path: string) => {}),
  uploads: 0,
  saves: [] as string[],
  langStatus: undefined as import("./language").LanguageStatus | undefined,
  langListeners: new Set<() => void>(),
  checkEnvironment: undefined as (() => Promise<unknown>) | undefined,
  installTool: undefined as ((req: unknown) => AsyncIterable<unknown>) | undefined,
}));

vi.mock("../api", () => ({
  files: {
    readPreview: async () => ({ mime: "application/pdf", data: new Uint8Array([37, 80, 68, 70]) }),
    uploadFile: async () => {
      stubs.uploads++;
      return { path: "img.png" };
    },
    writeFile: async () => ({ version: "v2" }),
    statFiles: async () => ({ versions: {} }),
  },
  environment: {
    get checkEnvironment() {
      return stubs.checkEnvironment;
    },
    get installTool() {
      return stubs.installTool;
    },
  },
}));
vi.mock("../desktop", async (orig) => ({
  ...(await orig<typeof import("../desktop")>()),
  canCall: (name: string) => name === "OpenDocument" || name === "PrintPDF",
  canPreview: () => false,
  openDocument: (p: string) => stubs.openDocument(p),
}));
vi.mock("./language", async (orig) => ({
  ...(await orig<typeof import("./language")>()),
  languageSession: () => ({
    status: () => stubs.langStatus,
    subscribe: (_path: string, f: () => void) => {
      stubs.langListeners.add(f);
      return () => stubs.langListeners.delete(f);
    },
  }),
  reopenLanguage: vi.fn(async () => {}),
}));
vi.mock("../state", async (orig) => {
  const { defaultPrefs } = await import("../prefs");
  const app = { prefs: { ...defaultPrefs, advanced: false }, theme: "light", update: () => {} };
  return { ...(await orig<typeof import("../state")>()), useApp: () => app, useAdvanced: () => false };
});

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");
let EditorPane: typeof import("./EditorPane").EditorPane;
let Preview: typeof import("./Preview").Preview;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("../i18n").t;
let resetEnvironmentStoreForTest: typeof import("../environment/useEnvironment").resetEnvironmentStoreForTest;
type EditorModel = import("./useEditor").EditorModel;
type Tab = import("./useEditor").Tab;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "HTMLTextAreaElement", "Text", "DocumentFragment", "MutationObserver", "ResizeObserver", "Range", "Selection", "Event", "KeyboardEvent", "MouseEvent", "DragEvent", "ClipboardEvent", "CustomEvent", "FocusEvent", "getComputedStyle", "URL", "Blob", "File"]) {
    const v = w[name];
    if (v !== undefined) vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("getSelection", () => win.getSelection());
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ EditorPane } = await import("./EditorPane"));
  ({ Preview } = await import("./Preview"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("../i18n"));
  ({ resetEnvironmentStoreForTest } = await import("../environment/useEnvironment"));
}, 60_000);

afterAll(async () => {
  await new Promise((r) => setTimeout(r, 50));
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = undefined;
  stubs.openDocument.mockClear();
  stubs.uploads = 0;
  stubs.saves.length = 0;
  stubs.langStatus = undefined;
  stubs.langListeners.clear();
  stubs.checkEnvironment = undefined;
  stubs.installTool = undefined;
  resetEnvironmentStoreForTest();
});

function fakeModel(tabs: Tab[], active: string, states: Map<string, EditorState>): EditorModel {
  return {
    dir: path.posix.join("/ws", "app"),
    tabs,
    active,
    layout: {
      root: { kind: "group", id: "g1", tabs: tabs.map((x) => x.path), active },
      focusedGroupId: "g1",
    },
    target: null,
    wrap: false,
    setWrap: () => {},
    state: (p) => states.get(p),
    keepState: (p, s) => void states.set(p, s),
    subscribeDoc: () => () => {},
    clearTarget: () => {},
    open: () => {},
    openTo: () => {},
    activate: () => {},
    focusGroup: () => {},
    activateInGroup: () => {},
    splitTab: () => {},
    close: () => {},
    closeMany: () => {},
    closeInGroup: () => {},
    closeManyInGroup: () => {},
    moveTab: () => {},
    setSplitRatio: () => {},
    save: async (p) => {
      stubs.saves.push(p);
      return false;
    },
    reload: async () => {},
    check: async () => {},
    refreshMeta: async () => {},
    moved: () => {},
    openScratch: () => {},
    movedScratch: async () => {},
    handleScratchEvent: () => {},
    activeSelection: () => null,
    openWeb: () => "web:1",
    openAgentWeb: () => {},
    setWeb: () => {},
    setText: () => {},
    dirtyCount: tabs.filter((x) => x.dirty).length,
  };
}

describe("EditorPane and Preview multi-root support", () => {
  it("renders read-only gating, dual chips for blocked-in-RO, anchored breadcrumbs, and hides external git revisions", () => {
    const extRO = path.posix.join("/ext", "ro");
    const specPath = path.posix.join(extRO, "docs", "spec.md");
    const envPath = path.posix.join(extRO, ".env");
    const extRoots = [{ path: extRO, readOnly: true }];
    const states = new Map<string, EditorState>([
      [specPath, EditorState.create({ doc: "# Spec\n", extensions: [EditorState.readOnly.of(true)] })],
      [envPath, EditorState.create({ doc: "KEY=val\n", extensions: [EditorState.readOnly.of(true)] })],
    ]);
    const roTab: Tab = {
      path: specPath,
      name: "spec.md",
      loading: false,
      version: "v1",
      size: 7,
      binary: false,
      tooLarge: false,
      agentRule: "read_only",
      readOnly: true,
      dirty: true,
      conflict: "v2",
    };
    const blockedTab: Tab = {
      path: envPath,
      name: ".env",
      loading: false,
      version: "v1",
      size: 8,
      binary: false,
      tooLarge: false,
      agentRule: "blocked",
      readOnly: true,
      dirty: false,
    };

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    const revealed: string[] = [];

    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([roTab, blockedTab], roTab.path, states)} externalRoots={extRoots} onReveal={(p) => revealed.push(p)} />
        </SnackbarProvider>,
      ),
    );

    const crumbs = [...host.querySelectorAll<HTMLButtonElement>(".crumbs button")];
    expect(crumbs.map((b) => b.textContent)).toEqual(["ro", "docs", "spec.md"]);
    act(() => crumbs[0].click());
    expect(revealed).toEqual([extRO]);

    const chips = [...host.querySelectorAll(".editor-head .chip")].map((c) => c.textContent?.trim());
    expect(chips).toContain(t("desktop.files.external_read_only"));
    expect(chips).not.toContain(t("desktop.files.rule.read_only"));

    const saveBtn = [...host.querySelectorAll<HTMLButtonElement>(".editor-head button")].find((b) => b.textContent?.includes(t("desktop.files.save")));
    expect(saveBtn?.disabled).toBe(true);
    const exportBtn = host.querySelector<HTMLButtonElement>(`.editor-head button[aria-label="${t("desktop.files.export")}"]`);
    expect(exportBtn?.disabled).toBe(true);
    const barButtons = [...host.querySelectorAll<HTMLButtonElement>(".editor-bar button")].map((b) => b.textContent);
    expect(barButtons).not.toContain(t("desktop.files.overwrite"));
    expect(barButtons).toContain(t("desktop.files.reload"));

    // Context menu on external tab omits Git revisions.
    const tabEl = host.querySelector<HTMLElement>('.editor-tab[role="tab"]')!;
    act(() => tabEl.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 10, clientY: 10 })));
    expect(document.body.textContent).not.toContain(t("desktop.files.revisions.open"));

    // Read-only source Markdown editor refuses docDrop image drops without uploading.
    const editorHost = host.querySelector<HTMLElement>(".editor-host")!;
    const dropEvt = new Event("drop", { bubbles: true, cancelable: true }) as DragEvent;
    Object.defineProperty(dropEvt, "dataTransfer", {
      value: { types: ["Files"], files: [new File(["png"], "pic.png", { type: "image/png" })], getData: () => "" },
    });
    act(() => void editorHost.dispatchEvent(dropEvt));
    expect(stubs.uploads).toBe(0);

    // Blocked file in a read-only external root shows both badges.
    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([roTab, blockedTab], blockedTab.path, states)} externalRoots={extRoots} onReveal={(p) => revealed.push(p)} />
        </SnackbarProvider>,
      ),
    );
    const blockedChips = [...host.querySelectorAll(".editor-head .chip")].map((c) => c.textContent?.trim());
    expect(blockedChips).toContain(t("desktop.files.external_read_only"));
    expect(blockedChips).toContain(t("desktop.files.rule.blocked"));
  });

  it("opens external files in the system viewer using their canonical path directly", async () => {
    const extOgg = path.posix.join("/ext", "ro", "doc.ogg");
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <Preview dir={path.posix.join("/ws", "app")} path={extOgg} kind="audio" />
        </SnackbarProvider>,
      ),
    );
    await vi.waitFor(() => expect(host!.querySelector(".preview-audio button")).not.toBeNull());
    act(() => host!.querySelector<HTMLButtonElement>(".preview-audio button")!.click());
    expect(stubs.openDocument).toHaveBeenCalledWith(extOgg);
  });

  // Implements: DESK-03, DSK-120
  it("shows Comment in chat action for selected lines in EditorPane and dispatches review_comment chip", async () => {
    const { addWebEvent } = await import("../events");
    const dispatched: import("../events").AddWebDetail[] = [];
    const listener = (e: Event) => dispatched.push((e as CustomEvent<import("../events").AddWebDetail>).detail);
    window.addEventListener(addWebEvent, listener);
    try {
      const code = "line one\nline two\nline three\n";
      const states = new Map<string, EditorState>([
        ["src/app.ts", EditorState.create({ doc: code, selection: { anchor: 9, head: 28 } })],
      ]);
      const codeTab: Tab = {
        path: "src/app.ts",
        name: "app.ts",
        loading: false,
        version: "v1",
        size: code.length,
        binary: false,
        tooLarge: false,
        agentRule: "",
        readOnly: false,
        dirty: false,
      };
      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() =>
        root!.render(
          <SnackbarProvider>
            <EditorPane model={fakeModel([codeTab], codeTab.path, states)} onReveal={() => {}} />
          </SnackbarProvider>,
        ),
      );

      const commentBtn = [...host.querySelectorAll<HTMLButtonElement>(".editor-head button")].find((b) =>
        b.textContent?.includes(t("desktop.review.comment_in_chat")),
      );
      expect(commentBtn).toBeDefined();
      act(() => commentBtn!.click());

      const input = host.querySelector<HTMLTextAreaElement>(".editor-comment-box textarea");
      expect(input).not.toBeNull();
      act(() => {
        Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(input!, "Simplify this logic.");
        input!.dispatchEvent(new Event("input", { bubbles: true }));
      });
      const submitBtn = [...host.querySelectorAll<HTMLButtonElement>(".editor-comment-box button")].find((b) =>
        b.textContent?.includes(t("desktop.review.submit")),
      );
      expect(submitBtn).toBeDefined();
      act(() => submitBtn!.click());

      expect(dispatched).toHaveLength(1);
      expect(dispatched[0].dir).toBe(path.posix.join("/ws", "app"));
      expect(dispatched[0].block?.kind).toBe("review_comment");
      expect(dispatched[0].block?.url).toBe("src/app.ts:2-3");
      expect(dispatched[0].block?.title).toBe("src/app.ts (L2–3)");
      expect(dispatched[0].block?.text).toBe("line two\nline three\n\nComment: Simplify this logic.");
    } finally {
      window.removeEventListener(addWebEvent, listener);
    }
  });

  // Implements: SCR-06, SCR-07, SCR-12, SCR-13
  it("renders Scratch and Global tab badges, sandbox toggle gating, and >5 MB soft attach warning", async () => {
    const { ScratchScope } = await import("../gen/blitz/v1/scratch_pb");
    const { addWebEvent } = await import("../events");
    const dispatched: import("../events").AddWebDetail[] = [];
    const listener = (e: Event) => dispatched.push((e as CustomEvent<import("../events").AddWebDetail>).detail);
    window.addEventListener(addWebEvent, listener);
    try {
      const wsPath = "scratch:workspace:query.sql";
      const globPath = "scratch:global:notes.md";
      const states = new Map<string, EditorState>([
        [wsPath, EditorState.create({ doc: "SELECT 1;\n" })],
        [globPath, EditorState.create({ doc: "# Global\n" })],
      ]);
      const wsTab: Tab = {
        path: wsPath,
        name: "query.sql",
        loading: false,
        version: "1",
        size: 10,
        binary: false,
        tooLarge: false,
        agentRule: "",
        readOnly: false,
        dirty: false,
        scratch: { scope: ScratchScope.WORKSPACE, workspaceId: path.posix.join("/ws", "app"), name: "query.sql" },
      };
      const globTab: Tab = {
        path: globPath,
        name: "notes.md",
        loading: false,
        version: "1",
        size: 6 * 1024 * 1024, // > 5 MB soft limit (SCR-12)
        binary: false,
        tooLarge: false,
        agentRule: "",
        readOnly: false,
        dirty: false,
        scratch: { scope: ScratchScope.GLOBAL, workspaceId: "", name: "notes.md" },
      };
      const onChangeType = vi.fn();
      const onPromote = vi.fn();

      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() =>
        root!.render(
          <SnackbarProvider>
            <EditorPane
              model={fakeModel([wsTab, globTab], wsPath, states)}
              onReveal={() => {}}
              onChangeScratchType={onChangeType}
              onPromoteScratch={onPromote}
            />
          </SnackbarProvider>,
        ),
      );

      // Workspace tab has Scratch badge only; Global tab has both Scratch and Global badges (§5.1).
      const tabs = [...host.querySelectorAll<HTMLElement>('.editor-tab[role="tab"]')];
      expect([...tabs[0].querySelectorAll(".scratch-tab-badge")].map((b) => b.textContent)).toEqual([t("desktop.scratches.badge")]);
      expect([...tabs[1].querySelectorAll(".scratch-tab-badge")].map((b) => b.textContent)).toEqual([
        t("desktop.scratches.badge"),
        t("desktop.scratches.badge_global"),
      ]);

      // Workspace scratch: sandbox read-only toggle is enabled and reflected in attached block (SCR-12, SCR-13).
      const sandboxToggle = host.querySelector<HTMLInputElement>('.scratch-sandbox-toggle input[type="checkbox"]')!;
      expect(sandboxToggle.disabled).toBe(false);
      act(() => sandboxToggle.click());

      const attachBtn = [...host.querySelectorAll<HTMLButtonElement>(".editor-head button")].find((b) =>
        b.textContent?.includes(t("desktop.scratches.attach")),
      )!;
      act(() => attachBtn.click());
      expect(dispatched).toHaveLength(1);
      expect(dispatched[0].block?.kind).toBe("scratch");
      expect(dispatched[0].block?.url).toBe("scratch:workspace:query.sql?sandbox_read_only=true");
      expect(dispatched[0].block?.title).toBe("query.sql");

      // Switch to global scratch (>5 MB): sandbox toggle is disabled (SCR-13) and attach prompts soft warning (SCR-12).
      act(() =>
        root!.render(
          <SnackbarProvider>
            <EditorPane
              model={fakeModel([wsTab, globTab], globPath, states)}
              onReveal={() => {}}
              onChangeScratchType={onChangeType}
              onPromoteScratch={onPromote}
            />
          </SnackbarProvider>,
        ),
      );
      const globalSandboxToggle = host.querySelector<HTMLInputElement>('.scratch-sandbox-toggle input[type="checkbox"]')!;
      expect(globalSandboxToggle.disabled).toBe(true);

      const globalAttachBtn = [...host.querySelectorAll<HTMLButtonElement>(".editor-head button")].find((b) =>
        b.textContent?.includes(t("desktop.scratches.attach")),
      )!;
      act(() => globalAttachBtn.click());
      // Not dispatched yet — waiting on >5 MB soft warning confirmation dialog.
      expect(dispatched).toHaveLength(1);
      expect(document.body.textContent).toContain(t("desktop.scratches.large_attach_title"));

      const confirmAttach = [...document.body.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
        b.textContent?.includes(t("desktop.scratches.large_attach_confirm")),
      )!;
      act(() => confirmAttach.click());
      expect(dispatched).toHaveLength(2);
      expect(dispatched[1].block?.kind).toBe("global_scratch");
      expect(dispatched[1].block?.url).toBe("scratch:global:notes.md");
      expect(dispatched[1].block?.title).toBe("notes.md");
    } finally {
      window.removeEventListener(addWebEvent, listener);
    }
  });

  it("resets scroll to top for newly opened tabs and restores per-tab source scroll", () => {
    const mkTab = (name: string): Tab => ({
      path: path.posix.join("/ws", "app", name),
      name,
      loading: false,
      version: "1",
      size: 20,
      binary: false,
      tooLarge: false,
      agentRule: "",
      readOnly: false,
      dirty: false,
    });
    const t1 = mkTab("a.ts");
    const t2 = mkTab("b.ts");
    const states = new Map([
      [t1.path, EditorState.create({ doc: "line1\nline2\n" })],
      [t2.path, EditorState.create({ doc: "other1\nother2\n" })],
    ]);

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([t1], t1.path, states)} onReveal={() => {}} />
        </SnackbarProvider>,
      ),
    );

    const scroller = host.querySelector<HTMLElement>(".cm-scroller");
    expect(scroller).not.toBeNull();
    scroller!.scrollTop = 240;
    scroller!.scrollLeft = 18;

    // Opening a second tab starts at the top (0, 0) instead of inheriting tab 1's scroll.
    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([t1, t2], t2.path, states)} onReveal={() => {}} />
        </SnackbarProvider>,
      ),
    );
    expect(scroller!.scrollTop).toBe(0);
    expect(scroller!.scrollLeft).toBe(0);

    // Switching back to tab 1 restores its saved scroll position.
    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([t1, t2], t1.path, states)} onReveal={() => {}} />
        </SnackbarProvider>,
      ),
    );
    expect(scroller!.scrollTop).toBe(240);
    expect(scroller!.scrollLeft).toBe(18);

    // Closing tab 1 clears its saved scroll position so reopening it starts at the top.
    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([t2], t2.path, states)} onReveal={() => {}} />
        </SnackbarProvider>,
      ),
    );
    expect(scroller!.scrollTop).toBe(0);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([t2, t1], t1.path, states)} onReveal={() => {}} />
        </SnackbarProvider>,
      ),
    );
    expect(scroller!.scrollTop).toBe(0);
    expect(scroller!.scrollLeft).toBe(0);
  });

  // Implements: ENV-06
  it("renders dismissible inline LSP bar when server is MISSING, streams install progress, and auto-hides on READY", async () => {
    const { create } = await import("@bufbuild/protobuf");
    const { ServerState } = await import("../gen/blitz/v1/language_pb");
    const { EnvironmentToolSchema, InstallPhase, InstallToolEventSchema, ToolKind, ToolSource, ToolStatus } = await import(
      "../gen/blitz/v1/environment_pb"
    );
    const { openSettingsEvent } = await import("../events");

    let installed = false;
    let releaseInstall!: () => void;
    const installGate = new Promise<void>((resolve) => {
      releaseInstall = resolve;
    });
    const goplsMissing = create(EnvironmentToolSchema, {
      id: "gopls",
      displayName: "gopls (Go)",
      kind: ToolKind.LSP,
      language: "go",
      detectedInWorkspace: true,
      status: ToolStatus.MISSING,
      source: ToolSource.NONE,
      sandboxInstallable: true,
      installCommand: "go install golang.org/x/tools/gopls@latest",
    });
    const goplsReady = create(EnvironmentToolSchema, {
      ...goplsMissing,
      status: ToolStatus.READY,
      source: ToolSource.BLITZ_SANDBOX,
      installedVersion: "0.18.1",
    });

    stubs.langStatus = {
      language: "go",
      state: ServerState.MISSING,
      detail: "",
      install: "go install golang.org/x/tools/gopls@latest",
      errors: 0,
      warnings: 0,
    };
    stubs.checkEnvironment = async () => ({
      tools: [installed ? goplsReady : goplsMissing],
      preferSandbox: true,
      toolsDir: "/home/dev/.blitz/tools",
      binDir: "/home/dev/.blitz/bin",
    });
    stubs.installTool = async function* () {
      yield create(InstallToolEventSchema, { phase: InstallPhase.DOWNLOADING, message: "Downloading", progressPercent: 50 });
      await installGate;
      installed = true;
      yield create(InstallToolEventSchema, { phase: InstallPhase.DONE, message: "Installed", progressPercent: 100, tool: goplsReady });
    };

    const goTab: Tab = {
      path: "main.go",
      name: "main.go",
      loading: false,
      version: "1",
      size: 13,
      binary: false,
      tooLarge: false,
      agentRule: "",
      readOnly: false,
      dirty: false,
    };
    const states = new Map([["main.go", EditorState.create({ doc: "package main\n" })]]);
    const cursors: Array<import("../status").Cursor | undefined> = [];
    const openedSettings: Array<{ section: string; scope?: string }> = [];
    const onSettings = (e: Event) => openedSettings.push((e as CustomEvent<{ section: string; scope?: string }>).detail);
    window.addEventListener(openSettingsEvent, onSettings);

    try {
      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      await act(async () => {
        root!.render(
          <SnackbarProvider>
            <EditorPane model={fakeModel([goTab], goTab.path, states)} onReveal={() => {}} onCursor={(c) => cursors.push(c)} />
          </SnackbarProvider>,
        );
        await new Promise((r) => setTimeout(r, 0));
      });

      const bar = host.querySelector<HTMLElement>(".editor-lsp-bar");
      expect(bar).not.toBeNull();
      expect(bar!.textContent).toContain("gopls (Go)");
      expect(cursors.at(-1)?.serverState).toBe(ServerState.MISSING);

      // Clicking Settings opens language-servers section for the workspace.
      const settingsBtn = [...bar!.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
        b.textContent?.includes(t("desktop.env.banner.settings")),
      )!;
      act(() => settingsBtn.click());
      expect(openedSettings).toEqual([{ section: "language-servers", scope: path.posix.join("/ws", "app") }]);

      // Clicking Install streams live progress.
      const installBtn = [...bar!.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
        b.textContent?.includes(t("desktop.env.banner.install")),
      )!;
      await act(async () => {
        installBtn.click();
        await new Promise((r) => setTimeout(r, 0));
      });
      expect(host.querySelector(".editor-lsp-bar")?.textContent).toContain("50%");

      // Completing install and transitioning LSP to READY auto-hides the banner.
      await act(async () => {
        releaseInstall();
        await new Promise((r) => setTimeout(r, 0));
        stubs.langStatus = {
          language: "go",
          state: ServerState.READY,
          detail: "",
          install: "",
          errors: 0,
          warnings: 0,
        };
        for (const fn of stubs.langListeners) fn();
      });
      expect(host.querySelector(".editor-lsp-bar")).toBeNull();
    } finally {
      window.removeEventListener(openSettingsEvent, onSettings);
    }
  });

  // Implements: ENV-06
  it("allows dismissing the inline LSP bar", async () => {
    const { ServerState } = await import("../gen/blitz/v1/language_pb");
    stubs.langStatus = {
      language: "rust",
      state: ServerState.MISSING,
      detail: "",
      install: "rustup component add rust-analyzer",
      errors: 0,
      warnings: 0,
    };
    const rsTab: Tab = {
      path: "src/main.rs",
      name: "main.rs",
      loading: false,
      version: "1",
      size: 10,
      binary: false,
      tooLarge: false,
      agentRule: "",
      readOnly: false,
      dirty: false,
    };
    const states = new Map([["src/main.rs", EditorState.create({ doc: "fn main() {}\n" })]]);

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <EditorPane model={fakeModel([rsTab], rsTab.path, states)} onReveal={() => {}} />
        </SnackbarProvider>,
      );
      await new Promise((r) => setTimeout(r, 0));
    });

    const bar = host.querySelector<HTMLElement>(".editor-lsp-bar");
    expect(bar).not.toBeNull();
    const dismissBtn = bar!.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.env.dismiss")}"]`)!;
    act(() => dismissBtn.click());
    expect(host.querySelector(".editor-lsp-bar")).toBeNull();
  });
});
