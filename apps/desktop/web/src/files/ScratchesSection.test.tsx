// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Tests for the Explorer ScratchesSection: workspace + collapsible Global
// subgroup, sorting/grouping, context menu, and drag payload
// (Implements: SCR-01, SCR-02, SCR-06, SCR-07, SCR-08, SCR-09, SCR-12).
import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { ScratchEntrySchema, ScratchRefSchema, ScratchScope, type ScratchEntry } from "../gen/blitz/v1/scratch_pb";
import { groupScratchesByType, sortScratches } from "./ScratchesSection";
import { scratchDrag } from "./scratchTabs";
import type { ScratchesModel } from "./useScratches";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let ScratchesSection: typeof import("./ScratchesSection").ScratchesSection;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("../i18n").t;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLInputElement", "HTMLButtonElement", "Event", "KeyboardEvent", "MouseEvent", "DragEvent", "FocusEvent", "getComputedStyle"]) {
    const v = w[name];
    if (v !== undefined) vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ ScratchesSection } = await import("./ScratchesSection"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("../i18n"));
}, 60_000);

afterAll(async () => {
  await new Promise((r) => setTimeout(r, 20));
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = undefined;
  scratchDrag.current = null;
});

function entry(scope: ScratchScope, name: string, updatedIso: string, sizeBytes = 100): ScratchEntry {
  const dot = name.lastIndexOf(".");
  return create(ScratchEntrySchema, {
    ref: create(ScratchRefSchema, { scope, workspaceId: scope === ScratchScope.WORKSPACE ? "/ws/app" : "", name }),
    extension: dot > 0 ? name.slice(dot + 1) : "txt",
    languageId: "plaintext",
    sizeBytes: BigInt(sizeBytes),
    updatedAt: timestampFromDate(new Date(updatedIso)),
    path: `/tmp/${name}`,
  });
}

function makeModel(workspace: ScratchEntry[], global: ScratchEntry[]): ScratchesModel {
  return {
    dir: "/ws/app",
    workspace,
    global,
    loading: false,
    error: "",
    refresh: vi.fn(async () => {}),
    create: vi.fn(async () => workspace[0]),
    createBuffer: vi.fn(async () => workspace[0]),
    rename: vi.fn(async (ref, newName) => entry(ref.scope, newName, "2026-06-01T12:00:00Z")),
    changeType: vi.fn(async () => workspace[0]),
    remove: vi.fn(async () => {}),
    transfer: vi.fn(async (source, targetScope) => entry(targetScope, source.name, "2026-06-01T12:00:00Z")),
    promote: vi.fn(async (_ref, rel) => rel),
  };
}

describe("ScratchesSection (SCR-01, SCR-02, SCR-06..SCR-09, SCR-12)", () => {
  it("sorts by Last Modified or Name and groups by file type (SCR-09)", () => {
    const a = entry(ScratchScope.WORKSPACE, "zeta.sql", "2026-06-02T10:00:00Z");
    const b = entry(ScratchScope.WORKSPACE, "alpha.go", "2026-06-01T10:00:00Z");
    const c = entry(ScratchScope.WORKSPACE, "beta.sql", "2026-06-03T10:00:00Z");

    expect(sortScratches([a, b, c], "modified").map((e) => e.ref?.name)).toEqual(["beta.sql", "zeta.sql", "alpha.go"]);
    expect(sortScratches([a, b, c], "name").map((e) => e.ref?.name)).toEqual(["alpha.go", "beta.sql", "zeta.sql"]);

    const grouped = groupScratchesByType([a, b, c]);
    expect(grouped.map((g) => g.ext)).toEqual(["go", "sql"]);
    expect(grouped[1].entries.map((e) => e.ref?.name)).toEqual(["zeta.sql", "beta.sql"]);
  });

  it("renders workspace scratches, collapses empty Global subgroup by default, and triggers + buttons (SCR-01, SCR-02, SCR-09)", () => {
    const ws = [
      entry(ScratchScope.WORKSPACE, "zeta.sql", "2026-06-02T10:00:00Z"),
      entry(ScratchScope.WORKSPACE, "alpha.go", "2026-06-01T10:00:00Z"),
    ];
    const model = makeModel(ws, []);
    const onNew = vi.fn();
    const onOpen = vi.fn();

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <ScratchesSection
            dir="/ws/app"
            scratches={model}
            active="scratch:workspace:zeta.sql"
            onOpen={onOpen}
            onNewScratch={onNew}
            onChangeType={vi.fn()}
            onPromote={vi.fn()}
            onAttach={vi.fn()}
          />
        </SnackbarProvider>,
      ),
    );

    const rows = () => [...host!.querySelectorAll<HTMLButtonElement>(".scratch-row")].map((r) => r.querySelector(".tree-name")?.textContent);
    expect(rows()).toEqual(["zeta.sql", "alpha.go"]);

    // Global subgroup is collapsed by default when empty.
    const globalToggle = host.querySelector<HTMLButtonElement>(".scratches-subhead .scratches-toggle")!;
    expect(globalToggle.getAttribute("aria-expanded")).toBe("false");

    // Toggle sort to Name.
    const sortBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.scratches.sort_name")}"]`)!;
    act(() => sortBtn.click());
    expect(rows()).toEqual(["alpha.go", "zeta.sql"]);

    // Toggle Group by Type.
    const groupBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.scratches.group_by_type")}"]`)!;
    act(() => groupBtn.click());
    const groupHeads = [...host.querySelectorAll(".scratch-type-group-head")].map((el) => el.textContent);
    expect(groupHeads).toEqual([".go", ".sql"]);

    // Workspace + and Global + buttons invoke onNewScratch with the right scope.
    const wsPlus = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.scratches.new")}"]`)!;
    act(() => wsPlus.click());
    expect(onNew).toHaveBeenCalledWith(ScratchScope.WORKSPACE);

    const globalPlus = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.scratches.new_global")}"]`)!;
    act(() => globalPlus.click());
    expect(onNew).toHaveBeenCalledWith(ScratchScope.GLOBAL);

    // Clicking a row opens its synthetic scratch path.
    act(() => host!.querySelector<HTMLButtonElement>('[data-scratch-path="scratch:workspace:alpha.go"]')!.click());
    expect(onOpen).toHaveBeenCalledWith("scratch:workspace:alpha.go");
  });

  it("opens context menu actions and sets drag payload for folder promotion (SCR-06, SCR-07, SCR-08, SCR-12)", async () => {
    const ws = [entry(ScratchScope.WORKSPACE, "query.sql", "2026-06-02T10:00:00Z")];
    const model = makeModel(ws, []);
    const onChangeType = vi.fn();
    const onPromote = vi.fn();
    const onAttach = vi.fn();
    const onMovedScratch = vi.fn();

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SnackbarProvider>
          <ScratchesSection
            dir="/ws/app"
            scratches={model}
            active={null}
            onOpen={vi.fn()}
            onNewScratch={vi.fn()}
            onChangeType={onChangeType}
            onPromote={onPromote}
            onAttach={onAttach}
            onMovedScratch={onMovedScratch}
          />
        </SnackbarProvider>,
      ),
    );

    const row = host.querySelector<HTMLButtonElement>('[data-scratch-path="scratch:workspace:query.sql"]')!;

    // Drag start populates scratchDrag payload for FilesShelf folder drop.
    const dragEvt = new Event("dragstart", { bubbles: true }) as DragEvent;
    const setData = vi.fn();
    Object.defineProperty(dragEvt, "dataTransfer", { value: { setData, effectAllowed: "" } });
    act(() => void row.dispatchEvent(dragEvt));
    expect(scratchDrag.current).toEqual({ scope: ScratchScope.WORKSPACE, workspaceId: "/ws/app", name: "query.sql" });
    expect(setData).toHaveBeenCalled();

    // Context menu exposes Change Type, Promote, Move to Global, Attach, Delete.
    act(() => row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 20, clientY: 20 })));
    const menuText = document.body.textContent ?? "";
    expect(menuText).toContain(t("desktop.scratches.change_type"));
    expect(menuText).toContain(t("desktop.scratches.promote"));
    expect(menuText).toContain(t("desktop.scratches.menu.move_to_global"));
    expect(menuText).toContain(t("desktop.scratches.attach"));
    expect(menuText).toContain(t("desktop.files.delete"));

    // Click Attach to Session.
    const attachBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) =>
      b.textContent?.includes(t("desktop.scratches.attach")),
    )!;
    act(() => attachBtn.click());
    expect(onAttach).toHaveBeenCalledWith(ws[0]);

    // Re-open menu and click Delete.
    act(() => row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, clientX: 20, clientY: 20 })));
    const deleteBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) =>
      b.textContent?.includes(t("desktop.files.delete")),
    )!;
    await act(async () => deleteBtn.click());
    expect(model.remove).toHaveBeenCalledWith(ws[0].ref);
    expect(onMovedScratch).toHaveBeenCalledWith("scratch:workspace:query.sql", null);
  });
});
