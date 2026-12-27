/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-14
import { EditorView } from "@codemirror/view";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { EDITOR_TAB_DRAG_TYPE, serializeTabDrag, type SplitDirection } from "./editorGroups";
import type { EditorModel } from "./useEditor";

const fakeDisk = vi.hoisted(() => ({
  files: {
    "a.ts": "const a = 1;\n",
    "b.ts": "const b = 2;\n",
    "c.ts": "const c = 3;\n",
  } as Record<string, string>,
  closedPreviews: [] as string[],
}));

vi.mock("../api", () => ({
  files: {
    readFile: async ({ path }: { path: string }) => ({
      path,
      text: fakeDisk.files[path] ?? "",
      version: "v1",
      size: BigInt((fakeDisk.files[path] ?? "").length),
      binary: false,
      tooLarge: false,
      agentRule: "",
      readOnly: false,
    }),
    writeFile: async () => ({ version: "v2" }),
    statFiles: async () => ({ versions: {} }),
  },
  scratches: {
    readScratch: async () => ({ content: new Uint8Array(), entry: undefined }),
    writeScratch: async () => ({ entry: undefined }),
    deleteScratch: async () => ({}),
  },
}));

vi.mock("../desktop", async (orig) => ({
  ...(await orig<typeof import("../desktop")>()),
  canCall: () => false,
  canPreview: () => false,
  previewClose: async (id: string) => void fakeDisk.closedPreviews.push(id),
  onPreviewState: () => () => {},
}));

vi.mock("./WebPreview", () => ({
  WebPreview: ({ tab }: { tab: { path: string; web: { url: string } } }) => (
    <div data-testid="web-preview" data-path={tab.path} data-url={tab.web.url} />
  ),
}));

vi.mock("./language", async (orig) => ({
  ...(await orig<typeof import("./language")>()),
  languageExtension: () => [],
  languageSession: () => ({
    status: () => undefined,
    subscribe: () => () => {},
    close: () => {},
    moved: () => {},
    change: () => {},
  }),
  endLanguageSession: () => {},
}));

vi.mock("../state", async (orig) => {
  const { defaultPrefs } = await import("../prefs");
  const app = { prefs: { ...defaultPrefs, advanced: false }, theme: "light", update: () => {} };
  return { ...(await orig<typeof import("../state")>()), useApp: () => app, useAdvanced: () => false };
});

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let EditorSplitView: typeof import("./EditorSplitView").EditorSplitView;
let dropZoneForPoint: typeof import("./EditorSplitView").dropZoneForPoint;
let useEditor: typeof import("./useEditor").useEditor;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("../i18n").t;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of [
    "window",
    "document",
    "navigator",
    "Node",
    "Element",
    "HTMLElement",
    "HTMLButtonElement",
    "HTMLTextAreaElement",
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "ResizeObserver",
    "Range",
    "Selection",
    "Event",
    "KeyboardEvent",
    "MouseEvent",
    "DragEvent",
    "ClipboardEvent",
    "CustomEvent",
    "FocusEvent",
    "getComputedStyle",
    "URL",
    "Blob",
    "File",
  ]) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("getSelection", () => win.getSelection());
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ EditorSplitView, dropZoneForPoint } = await import("./EditorSplitView"));
  ({ useEditor } = await import("./useEditor"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("../i18n"));
}, 60_000);

afterAll(async () => {
  await new Promise((r) => setTimeout(r, 30));
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(async () => {
  await act(async () => {
    root?.unmount();
    await new Promise<void>((r) => setTimeout(r, 10));
  });
  host?.remove();
  root = host = undefined;
  fakeDisk.closedPreviews.length = 0;
  document.body.classList.remove("resizing", "resizing-row");
});

function mountSplitView() {
  const ref: { model?: EditorModel } = {};
  const expandToggles = { count: 0 };
  function Harness() {
    const model = useEditor("/ws/split");
    ref.model = model;
    return (
      <SnackbarProvider>
        <EditorSplitView
          model={model}
          onReveal={() => {}}
          expand={{ expanded: false, toggle: () => void (expandToggles.count += 1) }}
        />
      </SnackbarProvider>
    );
  }
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  act(() => {
    root!.render(<Harness />);
  });
  return { ref, host, expandToggles };
}

describe("EditorSplitView 4-way splits, resize, focus, sync, collapse & web tabs (DESK-14)", () => {
  it.each<{
    direction: SplitDirection;
    menuKey: string;
    wantOrientation: "horizontal" | "vertical";
    wantFirstGroup: string;
    wantSecondGroup: string;
  }>([
    { direction: "right", menuKey: "desktop.files.split_right", wantOrientation: "horizontal", wantFirstGroup: "g1", wantSecondGroup: "g2" },
    { direction: "left", menuKey: "desktop.files.split_left", wantOrientation: "horizontal", wantFirstGroup: "g2", wantSecondGroup: "g1" },
    { direction: "bottom", menuKey: "desktop.files.split_bottom", wantOrientation: "vertical", wantFirstGroup: "g1", wantSecondGroup: "g2" },
    { direction: "top", menuKey: "desktop.files.split_top", wantOrientation: "vertical", wantFirstGroup: "g2", wantSecondGroup: "g1" },
  ])("splits $direction via the Split menu button with $wantOrientation orientation", async ({ menuKey, wantOrientation, wantFirstGroup, wantSecondGroup }) => {
    const { ref, host: el } = mountSplitView();
    act(() => ref.model!.open("a.ts"));
    await vi.waitFor(() => expect(ref.model!.tabs[0]?.loading).toBe(false));

    // Single group does not apply .focused highlight.
    expect(el.querySelector(".editor-pane.focused")).toBeNull();

    // Open the Split menu button in .editor-tabs and pick the direction entry.
    const splitBtn = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.files.split")}"]`)!;
    act(() => splitBtn.click());
    const menuItem = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find(
      (b) => b.textContent?.includes(t(menuKey)),
    )!;
    act(() => menuItem.click());

    const splitEl = el.querySelector<HTMLElement>(".editor-split")!;
    expect(splitEl.classList.contains(wantOrientation)).toBe(true);
    const groupIds = [...el.querySelectorAll<HTMLElement>(".editor-pane")].map((p) => p.dataset.groupId);
    expect(groupIds).toEqual([wantFirstGroup, wantSecondGroup]);
    expect(el.querySelector<HTMLElement>(".editor-pane.focused")?.dataset.groupId).toBe("g2");
  });

  it("switches focused group on click and mounts expand only on the top-rightmost group", async () => {
    const { ref, host: el } = mountSplitView();
    act(() => ref.model!.open("a.ts"));
    await vi.waitFor(() => expect(ref.model!.tabs[0]?.loading).toBe(false));

    act(() => {
      ref.model!.openTo("b.ts", "right");
      ref.model!.openTo("c.ts", "bottom");
    });
    await vi.waitFor(() => expect(ref.model!.tabs.every((x) => !x.loading)).toBe(true));

    // Layout: g1 (left) | [g2 (top-right) / g3 (bottom-right)]. Top-rightmost is g2.
    const expandBtns = el.querySelectorAll(`button[aria-label="${t("desktop.files.expand")}"]`);
    expect(expandBtns.length).toBe(1);
    expect(expandBtns[0].closest<HTMLElement>(".editor-pane")?.dataset.groupId).toBe("g2");

    // Initially g3 is focused; clicking inside g1 moves focus to g1.
    expect(el.querySelector<HTMLElement>(".editor-pane.focused")?.dataset.groupId).toBe("g3");
    const g1Pane = el.querySelector<HTMLElement>('.editor-pane[data-group-id="g1"]')!;
    act(() => {
      g1Pane.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, cancelable: true }));
      g1Pane.dispatchEvent(new FocusEvent("focus", { bubbles: true }));
    });
    await vi.waitFor(() => expect(ref.model!.layout.focusedGroupId).toBe("g1"));
    expect(el.querySelector<HTMLElement>(".editor-pane.focused")?.dataset.groupId).toBe("g1");
  });

  it("drags horizontal and vertical splitters, toggles body resizing classes, and resets to 0.5 on double-click", async () => {
    const { ref, host: el } = mountSplitView();
    act(() => ref.model!.open("a.ts"));
    await vi.waitFor(() => expect(ref.model!.tabs[0]?.loading).toBe(false));
    act(() => ref.model!.openTo("b.ts", "right"));
    await vi.waitFor(() => expect(ref.model!.tabs.every((x) => !x.loading)).toBe(true));

    const splitEl = el.querySelector<HTMLElement>(".editor-split.horizontal")!;
    vi.spyOn(splitEl, "getBoundingClientRect").mockReturnValue({
      left: 0,
      top: 0,
      right: 1000,
      bottom: 600,
      width: 1000,
      height: 600,
      x: 0,
      y: 0,
      toJSON: () => {},
    });

    const handle = el.querySelector<HTMLElement>(".editor-split-handle.horizontal")!;
    act(() => {
      handle.dispatchEvent(new MouseEvent("mousedown", { bubbles: true, button: 0, clientX: 500 }));
    });
    expect(document.body.classList.contains("resizing")).toBe(true);

    act(() => {
      window.dispatchEvent(new MouseEvent("mousemove", { bubbles: true, clientX: 700 }));
    });
    expect(handle.getAttribute("aria-valuenow")).toBe("70");

    act(() => {
      window.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
    });
    expect(document.body.classList.contains("resizing")).toBe(false);

    // Double-click resets ratio back to 0.5 (50).
    act(() => {
      handle.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    });
    expect(handle.getAttribute("aria-valuenow")).toBe("50");
  });

  it("synchronizes edits live across two CodeMirror views of the same file and keeps state alive until the last group closes", async () => {
    const { ref, host: el } = mountSplitView();
    act(() => ref.model!.open("a.ts"));
    await vi.waitFor(() => expect(ref.model!.tabs[0]?.loading).toBe(false));
    act(() => ref.model!.splitTab("g1", "a.ts", "right"));

    const panes = [...el.querySelectorAll<HTMLElement>(".editor-pane")];
    expect(panes.length).toBe(2);

    const cmRoots = [...el.querySelectorAll<HTMLElement>(".editor-host .cm-editor")];
    expect(cmRoots.length).toBe(2);
    const view1 = EditorView.findFromDOM(cmRoots[0])!;
    const view2 = EditorView.findFromDOM(cmRoots[1])!;
    expect(view1.state.doc.toString()).toBe("const a = 1;\n");
    expect(view2.state.doc.toString()).toBe("const a = 1;\n");

    // Edit in view1 -> view2 updates live without feedback loops.
    act(() => {
      view1.dispatch({ changes: { from: 10, to: 11, insert: "42" } });
    });
    expect(view1.state.doc.toString()).toBe("const a = 42;\n");
    expect(view2.state.doc.toString()).toBe("const a = 42;\n");
    expect(ref.model!.tabs[0].dirty).toBe(true);

    // Closing the tab in g2 collapses the split without prompting or discarding the dirty buffer in g1.
    const g2Close = panes[1].querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.files.close_tab", { name: "a.ts" })}"]`)!;
    act(() => g2Close.click());
    expect(el.querySelectorAll(".editor-pane").length).toBe(1);
    expect(ref.model!.tabs.length).toBe(1);
    expect(ref.model!.state("a.ts")?.doc.toString()).toBe("const a = 42;\n");
  });

  it("auto-collapses the split when the last tab in a group closes", async () => {
    const { ref, host: el } = mountSplitView();
    act(() => ref.model!.open("a.ts"));
    await vi.waitFor(() => expect(ref.model!.tabs[0]?.loading).toBe(false));
    act(() => ref.model!.openTo("b.ts", "bottom"));
    await vi.waitFor(() => expect(ref.model!.tabs.every((x) => !x.loading)).toBe(true));

    expect(el.querySelectorAll(".editor-pane").length).toBe(2);
    expect(el.querySelector(".editor-split.vertical")).not.toBeNull();

    const bClose = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.files.close_tab", { name: "b.ts" })}"]`)!;
    act(() => bClose.click());
    expect(el.querySelectorAll(".editor-pane").length).toBe(1);
    expect(el.querySelector(".editor-split")).toBeNull();
    expect(ref.model!.active).toBe("a.ts");
  });

  it("moves web: tabs on split instead of duplicating them", async () => {
    const { ref, host: el } = mountSplitView();
    act(() => ref.model!.open("a.ts"));
    await vi.waitFor(() => expect(ref.model!.tabs[0]?.loading).toBe(false));
    let webTabPath = "";
    act(() => {
      webTabPath = ref.model!.openWeb("https://example.com");
    });

    // Split the web tab to the right: moves it to g2, leaving only a.ts in g1.
    act(() => ref.model!.splitTab("g1", webTabPath, "right"));
    expect(el.querySelectorAll('[data-testid="web-preview"]').length).toBe(1);
    const g1Tabs = [...el.querySelectorAll('.editor-pane[data-group-id="g1"] .editor-tab')].map((x) => x.getAttribute("title"));
    const g2Tabs = [...el.querySelectorAll('.editor-pane[data-group-id="g2"] .editor-tab')].map((x) => x.getAttribute("title"));
    expect(g1Tabs).toEqual(["a.ts"]);
    expect(g2Tabs).toEqual([webTabPath]);
  });

  it("supports dragging a tab onto a group edge to create a split", async () => {
    const { ref, host: el } = mountSplitView();
    act(() => {
      ref.model!.open("a.ts");
      ref.model!.open("b.ts");
    });
    await vi.waitFor(() => expect(ref.model!.tabs.every((x) => !x.loading)).toBe(true));

    const slot = el.querySelector<HTMLElement>('.editor-group-slot[data-group-id="g1"]')!;
    vi.spyOn(slot, "getBoundingClientRect").mockReturnValue({
      left: 0,
      top: 0,
      right: 400,
      bottom: 400,
      width: 400,
      height: 400,
      x: 0,
      y: 0,
      toJSON: () => {},
    });

    const payload = serializeTabDrag({ groupId: "g1", path: "b.ts" });
    const dt = {
      types: [EDITOR_TAB_DRAG_TYPE],
      dropEffect: "",
      getData: (mime: string) => (mime === EDITOR_TAB_DRAG_TYPE ? payload : ""),
    };
    const makeDrag = (type: string, clientX: number, clientY: number) => {
      const ev = new MouseEvent(type, { bubbles: true, cancelable: true, clientX, clientY });
      Object.defineProperty(ev, "dataTransfer", { value: dt });
      return ev;
    };

    act(() => {
      slot.dispatchEvent(makeDrag("dragover", 360, 200));
    });
    expect(el.querySelector('.editor-drop-overlay[data-drop-zone="right"]')).not.toBeNull();

    act(() => {
      slot.dispatchEvent(makeDrag("drop", 360, 200));
    });
    expect(el.querySelectorAll(".editor-pane").length).toBe(2);
    expect(el.querySelector(".editor-split.horizontal")).not.toBeNull();
  });

  it.each([
    { x: 10, y: 200, want: "left" },
    { x: 390, y: 200, want: "right" },
    { x: 200, y: 10, want: "top" },
    { x: 200, y: 390, want: "bottom" },
    { x: 200, y: 200, want: "center" },
  ])("dropZoneForPoint($x, $y) -> $want", ({ x, y, want }) => {
    expect(dropZoneForPoint({ left: 0, top: 0, width: 400, height: 400 }, x, y)).toBe(want);
  });
});
