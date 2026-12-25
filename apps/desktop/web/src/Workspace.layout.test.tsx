/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-14
import { Window } from "happy-dom";
import { act, useEffect } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { SplitDirection } from "./files/editorGroups";
import type { PaneOrder } from "./paneLayout";

const state = vi.hoisted(() => ({
  paneOrder: ["files", "content", "chat"] as PaneOrder,
  filesOpen: true,
  filesEdge: "" as string,
  openFile: null as ((path: string) => void) | null,
  openTo: null as ((path: string, dir: SplitDirection) => void) | null,
  toggleChatExpand: null as (() => void) | null,
  toggleEditorExpand: null as (() => void) | null,
  conversationMounts: 0,
  conversationUnmounts: 0,
}));

vi.mock("./files/FilesShelf", () => ({
  FilesShelf: (props: {
    dir: string;
    edge?: "left" | "right";
    onOpen: (path: string) => void;
    onOpenTo?: (path: string, direction: SplitDirection) => void;
  }) => {
    state.filesEdge = props.edge ?? "right";
    state.openFile = props.onOpen;
    state.openTo = props.onOpenTo ?? null;
    return <aside className="files-shelf" data-testid="files-shelf" data-edge={props.edge ?? "right"} />;
  },
}));

vi.mock("./files/EditorPane", () => ({
  EditorPane: (props: {
    groupId?: string;
    groupTabs?: readonly { path: string }[];
    groupActive?: string | null;
    groupFocused?: boolean;
    expand?: { expanded: boolean; toggle: () => void };
  }) => {
    if (props.expand) state.toggleEditorExpand = props.expand.toggle;
    return (
      <section
        className={`editor-pane${props.groupFocused ? " focused" : ""}`}
        data-testid="editor-pane"
        data-group-id={props.groupId ?? ""}
        data-active={props.groupActive ?? ""}
        data-tabs={(props.groupTabs ?? []).map((x) => x.path).join(",")}
        data-has-expand={props.expand ? "true" : "false"}
      />
    );
  },
}));

vi.mock("./Conversation", () => ({
  Conversation: (props: { expand?: { expanded: boolean; toggle: () => void } }) => {
    state.toggleChatExpand = props.expand?.toggle ?? null;
    useEffect(() => {
      state.conversationMounts += 1;
      return () => {
        state.conversationUnmounts += 1;
      };
    }, []);
    return <div data-testid="conversation" />;
  },
}));

vi.mock("./MenuBar", () => ({
  Brand: () => <span />,
  MenuBar: () => <nav />,
}));

vi.mock("./files/links", () => ({
  FileLinksProvider: ({ children }: { children: React.ReactNode }) => <>{children}</>,
}));

vi.mock("./workspaceSettings", () => ({
  useWorkspaceSettings: () => ({
    settings: undefined,
    modelProblem: "",
    settingsError: "",
    settingsReason: "",
    project: undefined,
    reviewing: false,
    setReviewing: () => {},
    refreshSettings: () => {},
  }),
  useOnConfigChanged: () => {},
  keepPermissionMode: async () => {},
  setEffort: async () => {},
}));

vi.mock("./terminal/drawer", () => ({
  isToggleTerminalKey: () => false,
  newTerminal: async () => {},
  restoreTerminals: async () => {},
  toggleTerminals: async () => {},
  closeTerminal: async () => {},
  showTerminals: () => {},
  termChoices: () => [],
  useTermDrawer: () => ({ open: false, active: "", list: [] }),
}));

vi.mock("./terminal/TerminalDrawer", () => ({
  TerminalDrawer: () => null,
}));

vi.mock("./desktop", () => ({
  agentBrowser: { supported: () => false },
  previewClose: async () => {},
  onPreviewState: () => () => {},
}));

vi.mock("./siftRuns", () => ({
  useSiftRunAlerts: () => {},
}));

vi.mock("./api", () => ({
  files: {
    listDir: async () => ({ entries: [], externalRoots: [] }),
    readFile: async ({ path }: { path: string }) => ({
      path,
      text: `// ${path}\n`,
      version: "v1",
      size: 12n,
      binary: false,
      tooLarge: false,
      agentRule: "",
      readOnly: false,
    }),
    statFiles: async () => ({ versions: {} }),
  },
  workspaces: {},
  scratches: {
    listScratches: async () => ({ entries: [] }),
    watchScratches: async function* () {},
  },
}));

vi.mock("./state", async (orig) => {
  const { defaultPrefs } = await import("./prefs");
  const ws = { dir: "/repo", name: "repo", open: true, color: "blue" };
  return {
    ...(await orig<typeof import("./state")>()),
    useApp: () => ({
      prefs: {
        ...defaultPrefs,
        active: "/repo",
        workspaces: [ws],
        files: state.filesOpen,
        advanced: true,
        pane_order: state.paneOrder,
      },
      loaded: true,
      update: () => {},
      theme: "light" as const,
      activity: {},
      setActivity: () => {},
      prefsError: "",
      registerStop: () => {},
      stop: async () => {},
    }),
    useAdvanced: () => true,
  };
});

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let Workspace: typeof import("./Workspace").Workspace;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;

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
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "ResizeObserver",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "CustomEvent",
    "getComputedStyle",
  ]) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ Workspace } = await import("./Workspace"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

const ws = { dir: "/repo", name: "repo", open: true, color: "blue" };

async function renderWorkspace() {
  if (!host) {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
  }
  await act(async () => {
    root!.render(
      <SnackbarProvider>
        <Workspace
          ws={ws}
          visible={true}
          onOpenWorkspace={() => {}}
          onCloseWorkspace={() => {}}
          onSettings={() => {}}
          onSearch={() => {}}
        />
      </SnackbarProvider>,
    );
    await new Promise<void>((r) => setTimeout(r, 15));
  });
  return host!;
}

function visibleBodySlots(container: HTMLElement): string[] {
  const body = container.querySelector(".workspace-body")!;
  return [...body.children]
    .filter((el) => !(el as HTMLElement).hidden)
    .map((el) => {
      if (el.classList.contains("files-shelf")) return "files";
      if (el.classList.contains("workspace-center")) return "content";
      if (el.classList.contains("chat-panel")) return "chat";
      if (el.classList.contains("pane-rail")) {
        return el.classList.contains("left") ? "rail:left" : "rail:right";
      }
      return el.className;
    });
}

afterEach(async () => {
  await act(async () => {
    root?.unmount();
    await new Promise<void>((r) => setTimeout(r, 10));
  });
  host?.remove();
  root = host = undefined;
  state.paneOrder = ["files", "content", "chat"];
  state.filesOpen = true;
  state.filesEdge = "";
  state.openFile = null;
  state.openTo = null;
  state.toggleChatExpand = null;
  state.toggleEditorExpand = null;
  state.conversationMounts = 0;
  state.conversationUnmounts = 0;
});

describe("Workspace frame arrangement & 4-way split launch (DESK-14)", () => {
  it.each<{
    order: PaneOrder;
    wantFilesEdge: "left" | "right";
    wantChatHandleRight: boolean;
  }>([
    { order: ["files", "content", "chat"], wantFilesEdge: "right", wantChatHandleRight: false },
    { order: ["files", "chat", "content"], wantFilesEdge: "right", wantChatHandleRight: true },
    { order: ["content", "files", "chat"], wantFilesEdge: "left", wantChatHandleRight: false },
    { order: ["content", "chat", "files"], wantFilesEdge: "left", wantChatHandleRight: false },
    { order: ["chat", "files", "content"], wantFilesEdge: "right", wantChatHandleRight: true },
    { order: ["chat", "content", "files"], wantFilesEdge: "left", wantChatHandleRight: true },
  ])("renders horizontal DOM order $order with expected resize edges", async ({ order, wantFilesEdge, wantChatHandleRight }) => {
    state.paneOrder = order;
    const container = await renderWorkspace();
    await act(async () => {
      state.openFile?.("a.ts");
      await new Promise<void>((r) => setTimeout(r, 15));
    });

    expect(visibleBodySlots(container)).toEqual([...order]);
    expect(state.filesEdge).toBe(wantFilesEdge);
    const chatHandle = container.querySelector<HTMLElement>(".chat-panel .panel-resize")!;
    expect(chatHandle.classList.contains("right")).toBe(wantChatHandleRight);
  });

  it("places PaneRail in the hidden pane's slot when chat or editor expands", async () => {
    state.paneOrder = ["chat", "content", "files"];
    const container = await renderWorkspace();
    await act(async () => {
      state.openFile?.("a.ts");
      await new Promise<void>((r) => setTimeout(r, 15));
    });
    expect(visibleBodySlots(container)).toEqual(["chat", "content", "files"]);

    // Expanding chat hides content behind a PaneRail in content's slot (to the right of chat).
    await act(async () => {
      state.toggleChatExpand?.();
    });
    expect(visibleBodySlots(container)).toEqual(["chat", "rail:right", "files"]);

    // Restoring and expanding editor hides chat behind a PaneRail in chat's slot (to the left of content).
    await act(async () => {
      state.toggleChatExpand?.();
    });
    await act(async () => {
      state.toggleEditorExpand?.();
    });
    expect(visibleBodySlots(container)).toEqual(["rail:left", "content", "files"]);
  });

  it("reorders frames live without unmounting Conversation", async () => {
    state.paneOrder = ["files", "content", "chat"];
    const container = await renderWorkspace();
    await act(async () => {
      state.openFile?.("a.ts");
      await new Promise<void>((r) => setTimeout(r, 15));
    });
    expect(state.conversationMounts).toBe(1);
    expect(state.conversationUnmounts).toBe(0);

    state.paneOrder = ["chat", "content", "files"];
    await renderWorkspace();
    expect(visibleBodySlots(container)).toEqual(["chat", "content", "files"]);
    expect(state.conversationMounts).toBe(1);
    expect(state.conversationUnmounts).toBe(0);

    state.paneOrder = ["content", "chat", "files"];
    await renderWorkspace();
    expect(visibleBodySlots(container)).toEqual(["content", "chat", "files"]);
    expect(state.conversationMounts).toBe(1);
    expect(state.conversationUnmounts).toBe(0);
  });

  it.each<{
    direction: SplitDirection;
    wantOrientation: "horizontal" | "vertical";
    wantOrder: [string, string];
  }>([
    { direction: "right", wantOrientation: "horizontal", wantOrder: ["a.ts", "b.ts"] },
    { direction: "left", wantOrientation: "horizontal", wantOrder: ["b.ts", "a.ts"] },
    { direction: "bottom", wantOrientation: "vertical", wantOrder: ["a.ts", "b.ts"] },
    { direction: "top", wantOrientation: "vertical", wantOrder: ["b.ts", "a.ts"] },
  ])("opens files from FilesShelf to $direction split ($wantOrientation)", async ({ direction, wantOrientation, wantOrder }) => {
    const container = await renderWorkspace();
    await act(async () => {
      state.openFile?.("a.ts");
      await new Promise<void>((r) => setTimeout(r, 15));
    });
    await act(async () => {
      state.openTo?.("b.ts", direction);
      await new Promise<void>((r) => setTimeout(r, 15));
    });

    const split = container.querySelector<HTMLElement>(".workspace-center .editor-split");
    expect(split?.classList.contains(wantOrientation)).toBe(true);
    const activeFiles = [...container.querySelectorAll<HTMLElement>('[data-testid="editor-pane"]')].map((el) => el.dataset.active);
    expect(activeFiles).toEqual(wantOrder);
  });
});
