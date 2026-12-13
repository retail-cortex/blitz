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

// Implements: DESK-07, DSK-110, DSK-112
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { viewEvent, type ViewDetail } from "./events";
import { SessionInfoSchema, SessionService } from "./gen/blitz/v1/session_pb";
import { PullOutcome, WorktreeInfoSchema, WorkspaceService } from "./gen/blitz/v1/workspace_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let WorktreesDrawer: typeof import("./WorktreesDrawer").WorktreesDrawer;
let MenuBar: typeof import("./MenuBar").MenuBar;
let AppStateProvider: typeof import("./state").AppStateProvider;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("./i18n").t;
let savePrefs: typeof import("./desktop").savePrefs;
let defaultPrefs: typeof import("./prefs").defaultPrefs;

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
    "HTMLInputElement",
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "ResizeObserver",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "FocusEvent",
    "CustomEvent",
    "getComputedStyle",
    "localStorage",
  ]) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ WorktreesDrawer } = await import("./WorktreesDrawer"));
  ({ MenuBar } = await import("./MenuBar"));
  ({ AppStateProvider } = await import("./state"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("./i18n"));
  ({ savePrefs } = await import("./desktop"));
  ({ defaultPrefs } = await import("./prefs"));
}, 60_000);

afterAll(() => {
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
});

function buttons(container: ParentNode = document.body): HTMLButtonElement[] {
  return [...container.querySelectorAll<HTMLButtonElement>("button")];
}

describe("WorktreesDrawer (DESK-07, DSK-110, DSK-112)", () => {
  it("renders explainer card and non-repository message when workspace is not a git repo", async () => {
    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, { listSessions: () => ({ sessions: [] }) });
        service(WorkspaceService, {
          listWorktrees: () => ({ worktrees: [] }),
          getGitStatus: () => ({ repo: false, branch: "", changed: 0 }),
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <WorktreesDrawer dir="/plain" onClose={() => {}} />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.textContent).toContain(t("desktop.worktrees.not_repo")));
    expect(host.textContent).toContain(t("desktop.worktrees.explainer_title"));
    expect(host.textContent).toContain(t("desktop.worktrees.explainer"));
  });

  const aheadTitle = "Ahead Feature Chat";
  it("renders unused, missing, dirty, and ahead worktrees and supports pruning, removing, and merging", async () => {
    let currentWorktrees = [
      create(WorktreeInfoSchema, { name: "wt-unused", path: "/repo/.blitz/worktrees/wt-unused", branch: "blitz/wt-unused", missing: false, dirty: false, commitsAhead: 0, subject: "" }),
      create(WorktreeInfoSchema, { name: "wt-missing", path: "/repo/.blitz/worktrees/wt-missing", branch: "blitz/wt-missing", missing: true, dirty: false, commitsAhead: 0, subject: "" }),
      create(WorktreeInfoSchema, { name: "wt-dirty", path: "/repo/.blitz/worktrees/wt-dirty", branch: "blitz/wt-dirty", missing: false, dirty: true, commitsAhead: 1, subject: "wip edits" }),
      create(WorktreeInfoSchema, { name: "wt-ahead", path: "/repo/.blitz/worktrees/wt-ahead", branch: "blitz/wt-ahead", missing: false, dirty: false, commitsAhead: 2, subject: "feat: ahead work" }),
    ];
    const settleCalls: { name: string; force: boolean; deleteBranch: boolean; forceDeleteBranch: boolean }[] = [];
    const mergeCalls: { branch: string; squash: boolean; message: string }[] = [];

    setTransport(
      createRouterTransport(({ service }) => {
        service(SessionService, {
          listSessions: () => ({
            sessions: [
              create(SessionInfoSchema, {
                id: "s-ahead",
                title: aheadTitle,
                workspace: "/repo",
                worktree: "wt-ahead",
                worktreePath: "/repo/.blitz/worktrees/wt-ahead",
                worktreeBranch: "blitz/wt-ahead",
              }),
            ],
          }),
        });
        service(WorkspaceService, {
          listWorktrees: () => ({ worktrees: currentWorktrees }),
          getGitStatus: () => ({ repo: true, branch: "main", changed: 0 }),
          mergeBranch: (req) => {
            mergeCalls.push({ branch: req.branch, squash: req.squash, message: req.message });
            return { outcome: PullOutcome.MERGED, commits: 1 };
          },
          settleWorktree: (req) => {
            settleCalls.push({
              name: req.name,
              force: req.force,
              deleteBranch: req.deleteBranch,
              forceDeleteBranch: req.forceDeleteBranch,
            });
            currentWorktrees = currentWorktrees.filter((w) => w.name !== req.name);
            return { hookOutput: "" };
          },
        });
      }),
    );

    const viewEvents: ViewDetail[] = [];
    const onView = (e: Event) => viewEvents.push((e as CustomEvent<ViewDetail>).detail);
    window.addEventListener(viewEvent, onView);
    const onClose = vi.fn();

    try {
      host = document.body.appendChild(document.createElement("div"));
      root = createRoot(host);
      act(() => {
        root!.render(
          <SnackbarProvider>
            <WorktreesDrawer dir="/repo" onClose={onClose} />
          </SnackbarProvider>,
        );
      });

      await vi.waitFor(() => expect(host!.textContent).toContain("wt-ahead"));
      expect(host.textContent).toContain("Ahead Feature Chat");
      expect(host.textContent).toContain(t("desktop.worktrees.unlinked"));
      expect(host.textContent).toContain("feat: ahead work");
      expect(host.textContent).toContain(t("desktop.worktrees.status_missing"));
      expect(host.textContent).toContain(t("desktop.worktrees.status_dirty"));
      expect(host.textContent).toContain(t("desktop.worktrees.status_unused"));

      // 1. Prune unused (2: wt-unused and wt-missing).
      const pruneAllBtn = buttons(host).find((b) => b.textContent?.includes("Prune unused (2)"))!;
      expect(pruneAllBtn).toBeDefined();
      act(() => pruneAllBtn.click());
      const confirmPrune = [...document.body.querySelectorAll<HTMLButtonElement>(".dialog button")].find((b) =>
        b.textContent?.includes(t("desktop.worktrees.prune_confirm")),
      )!;
      expect(confirmPrune).toBeDefined();
      await act(async () => {
        confirmPrune.click();
      });
      await vi.waitFor(() => expect(host!.querySelectorAll(".worktree-card")).toHaveLength(2));
      expect(settleCalls).toEqual([
        { name: "wt-unused", force: false, deleteBranch: true, forceDeleteBranch: false },
        { name: "wt-missing", force: false, deleteBranch: true, forceDeleteBranch: false },
      ]);

      // 2. Remove dirty worktree with confirmation dialog and delete-branch checkbox.
      const dirtyCard = [...host.querySelectorAll(".worktree-card")].find((el) => el.textContent?.includes("wt-dirty"))!;
      const removeBtn = buttons(dirtyCard).find((b) => b.textContent?.includes(t("desktop.worktrees.remove")))!;
      act(() => removeBtn.click());
      expect(document.body.textContent).toContain(t("desktop.worktrees.remove_dirty_warning"));
      const deleteBranchBox = document.body.querySelector<HTMLInputElement>('.dialog input[type="checkbox"]')!;
      expect(deleteBranchBox.checked).toBe(false);
      act(() => deleteBranchBox.click());
      const confirmRemove = [...document.body.querySelectorAll<HTMLButtonElement>(".dialog button")].find((b) =>
        b.textContent?.includes(t("desktop.worktrees.remove_confirm")),
      )!;
      await act(async () => {
        confirmRemove.click();
      });
      await vi.waitFor(() => expect(host!.querySelectorAll(".worktree-card")).toHaveLength(1));
      expect(settleCalls.at(-1)).toEqual({
        name: "wt-dirty",
        force: true,
        deleteBranch: true,
        forceDeleteBranch: true,
      });

      // 3. Merge ahead worktree into main.
      const mergeBtn = buttons(host).find((b) => b.textContent?.includes("Merge into main"))!;
      await act(async () => {
        mergeBtn.click();
      });
      expect(mergeCalls).toEqual([{ branch: "blitz/wt-ahead", squash: true, message: "feat: ahead work" }]);
      expect(settleCalls.at(-1)).toEqual({
        name: "wt-ahead",
        force: false,
        deleteBranch: true,
        forceDeleteBranch: true,
      });
      await vi.waitFor(() => expect(host!.textContent).toContain(t("desktop.worktrees.empty")));
    } finally {
      window.removeEventListener(viewEvent, onView);
    }
  });
});

describe("MenuBar worktrees menu gating (DESK-07)", () => {
  it("shows Worktrees in Changes menu only in advanced mode", async () => {
    const onWorktrees = vi.fn();

    await savePrefs({ ...defaultPrefs, advanced: false });
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <AppStateProvider>
          <MenuBar
            dir="/repo"
            onCloseWorkspace={() => {}}
            onOpenWorkspace={() => {}}
            onChanges={() => {}}
            onWorktrees={onWorktrees}
            onSearch={() => {}}
            onSettings={() => {}}
          />
        </AppStateProvider>,
      );
    });
    await vi.waitFor(() => expect(host!.querySelector(".menubar")).not.toBeNull());
    // In simple mode, Changes is a plain button (no menu), so Worktrees… is never reachable.
    const changesBtn = buttons(host).find((b) => b.textContent?.includes(t("desktop.view.changes")))!;
    expect(changesBtn.getAttribute("aria-haspopup")).toBeNull();
    expect(document.body.textContent).not.toContain(t("desktop.menu.changes.worktrees"));

    // Now switch to advanced mode via prefs.
    await savePrefs({ ...defaultPrefs, advanced: true });
    await act(async () => {
      root!.unmount();
    });
    root = createRoot(host);
    act(() => {
      root!.render(
        <AppStateProvider>
          <MenuBar
            dir="/repo"
            onCloseWorkspace={() => {}}
            onOpenWorkspace={() => {}}
            onChanges={() => {}}
            onWorktrees={onWorktrees}
            onSearch={() => {}}
            onSettings={() => {}}
          />
        </AppStateProvider>,
      );
    });
    await vi.waitFor(() => expect(buttons(host!).find((b) => b.textContent?.includes(t("desktop.view.changes")))?.getAttribute("aria-haspopup")).toBe("menu"));
    const changesTriggerAdv = buttons(host).find((b) => b.textContent?.includes(t("desktop.view.changes")))!;
    act(() => changesTriggerAdv.click());
    const wtMenuBtn = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')].find((b) => b.textContent?.includes(t("desktop.menu.changes.worktrees")));
    expect(wtMenuBtn).toBeDefined();
    act(() => wtMenuBtn!.click());
    expect(onWorktrees).toHaveBeenCalledTimes(1);
  });
});
