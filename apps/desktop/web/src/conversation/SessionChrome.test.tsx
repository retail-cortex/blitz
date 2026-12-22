/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-07, DSK-110, DSK-111, DSK-112
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SessionInfoSchema, SkillUsageSummarySchema, type SessionInfo } from "../gen/blitz/v1/session_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let SessionBar: typeof import("./SessionChrome").SessionBar;
let DeleteSessionsDialog: typeof import("./SessionChrome").DeleteSessionsDialog;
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
  ]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ SessionBar, DeleteSessionsDialog } = await import("./SessionChrome"));
  ({ t } = await import("../i18n"));
  ({ createRoot } = await import("react-dom/client"));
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

function makeSession(id: string, name: string, overrides?: MessageInitShape<typeof SessionInfoSchema>): SessionInfo {
  return create(SessionInfoSchema, {
    id,
    title: name,
    workspace: "/repo",
    ...overrides,
  });
}

function menuItems(): HTMLButtonElement[] {
  return [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')];
}

describe("SessionBar worktree threads & parallel switching (DESK-07, DSK-110, DSK-111, DSK-112)", () => {
  it("keeps HistoryMenu and New chat / New worktree chat enabled while a turn is running (DSK-111)", () => {
    const onNew = vi.fn();
    const onNewWorktree = vi.fn();
    const onLoad = vi.fn();
    const s1 = makeSession("s1", "Main chat");
    const s2 = makeSession("s2", "Feature WT", {
      worktree: "feat-1",
      worktreePath: "/repo/.blitz/worktrees/feat-1",
      worktreeBranch: "blitz/feat-1",
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SessionBar
          session={s1}
          list={[s1, s2]}
          running={true}
          runningSessions={new Set(["s1"])}
          onNew={onNew}
          onNewWorktree={onNewWorktree}
          onLoad={onLoad}
          onRename={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    const historyBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.history")}"]`)!;
    const newBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.new")}"]`)!;
    const splitTrigger = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.new_menu")}"]`)!;

    expect(historyBtn.disabled).toBe(false);
    expect(newBtn.disabled).toBe(false);
    expect(splitTrigger.disabled).toBe(false);

    // Clicking History while running opens the list, displays the worktree branch tag, and allows switching.
    act(() => historyBtn.click());
    const wtItem = [...document.body.querySelectorAll<HTMLButtonElement>(".history-row .menu-item")].find((b) => b.textContent?.includes("blitz/feat-1"));
    expect(wtItem).toBeDefined();
    act(() => wtItem!.click());
    expect(onLoad).toHaveBeenCalledWith("s2");

    // Clicking primary New chat while running triggers onNew.
    act(() => newBtn.click());
    expect(onNew).toHaveBeenCalledTimes(1);

    // Opening the split menu and picking New worktree chat triggers onNewWorktree().
    act(() => splitTrigger.click());
    const newWtItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.new_worktree")));
    expect(newWtItem).toBeDefined();
    act(() => newWtItem!.click());
    expect(onNewWorktree).toHaveBeenCalledWith();
  });

  it("opens the custom worktree dialog and forwards optional name and baseRef (DSK-110)", () => {
    const onNewWorktree = vi.fn();
    const s1 = makeSession("s1", "Main");

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SessionBar
          session={s1}
          list={[s1]}
          running={false}
          onNew={() => {}}
          onNewWorktree={onNewWorktree}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    const splitTrigger = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.chat.new_menu")}"]`)!;
    act(() => splitTrigger.click());
    const customItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.new_worktree_custom")));
    expect(customItem).toBeDefined();
    act(() => customItem!.click());

    const inputs = [...document.body.querySelectorAll<HTMLInputElement>(".dialog input.input")];
    expect(inputs).toHaveLength(2);
    const setVal = (el: HTMLInputElement, val: string) => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, val);
      el.dispatchEvent(new Event("input", { bubbles: true }));
    };
    act(() => {
      setVal(inputs[0], "auth-refactor");
      setVal(inputs[1], "origin/main");
    });

    const createBtn = [...document.body.querySelectorAll<HTMLButtonElement>(".dialog button")].find((b) => b.textContent?.includes(t("desktop.chat.worktree_create")));
    expect(createBtn).toBeDefined();
    act(() => createBtn!.click());
    expect(onNewWorktree).toHaveBeenCalledWith("auth-refactor", "origin/main");
  });

  it("renders worktree branch badge and invokes settle/merge actions (DSK-110, DSK-112)", async () => {
    const onSettleWorktree = vi.fn(async () => {});
    const wtSession = makeSession("wt-1", "Refactor auth", {
      worktree: "auth-wt",
      worktreePath: "/repo/.blitz/worktrees/auth-wt",
      worktreeBranch: "blitz/auth-wt",
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SessionBar
          session={wtSession}
          list={[wtSession]}
          running={false}
          onNew={() => {}}
          onNewWorktree={() => {}}
          onSettleWorktree={onSettleWorktree}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    const badge = host.querySelector<HTMLButtonElement>(".worktree-badge");
    expect(badge).not.toBeNull();
    expect(badge!.textContent).toContain("blitz/auth-wt");

    // Merge & settle action.
    act(() => badge!.click());
    const mergeSettle = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.worktree_merge_settle")));
    expect(mergeSettle).toBeDefined();
    await act(async () => {
      mergeSettle!.click();
    });
    expect(onSettleWorktree).toHaveBeenCalledWith("auth-wt", { merge: true, deleteBranch: true, branch: "blitz/auth-wt" });

    // Settle (keep branch) action.
    act(() => badge!.click());
    const settleKeep = menuItems().find(
      (b) => b.textContent?.includes(t("desktop.chat.worktree_settle")) && !b.textContent?.includes(t("desktop.chat.worktree_merge_settle")) && !b.textContent?.includes(t("desktop.chat.worktree_settle_delete")),
    );
    expect(settleKeep).toBeDefined();
    await act(async () => {
      settleKeep!.click();
    });
    expect(onSettleWorktree).toHaveBeenCalledWith("auth-wt", { merge: false, deleteBranch: false, branch: "blitz/auth-wt" });
  });

  it("disables settle actions in the worktree badge menu while a turn runs in that worktree (DSK-112)", () => {
    const wtSession = makeSession("wt-1", "Busy", {
      worktree: "busy-wt",
      worktreePath: "/repo/.blitz/worktrees/busy-wt",
      worktreeBranch: "blitz/busy-wt",
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SessionBar
          session={wtSession}
          list={[wtSession]}
          running={true}
          onNew={() => {}}
          onNewWorktree={() => {}}
          onSettleWorktree={() => {}}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    const badge = host.querySelector<HTMLButtonElement>(".worktree-badge")!;
    act(() => badge.click());
    const settleItems = menuItems().filter((b) => !b.textContent?.includes(t("desktop.chat.worktree_manage")));
    expect(settleItems.length).toBeGreaterThanOrEqual(3);
    expect(settleItems.every((b) => b.disabled)).toBe(true);
  });

  it("gates worktree creation and manage-worktrees menu behind advanced mode", () => {
    const onManageWorktrees = vi.fn();
    const wtSession = makeSession("wt-1", "Feature", {
      worktree: "feat-wt",
      worktreePath: "/repo/.blitz/worktrees/feat-wt",
      worktreeBranch: "blitz/feat-wt",
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SessionBar
          session={wtSession}
          list={[wtSession]}
          running={false}
          advanced={false}
          onNew={() => {}}
          onNewWorktree={() => {}}
          onSettleWorktree={() => {}}
          onManageWorktrees={onManageWorktrees}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    expect(host.querySelector(`button[aria-label="${t("desktop.chat.new_menu")}"]`)).toBeNull();
    const badge = host.querySelector<HTMLButtonElement>(".worktree-badge")!;
    expect(badge).not.toBeNull();
    act(() => badge.click());
    expect(menuItems().some((b) => b.textContent?.includes(t("desktop.chat.worktree_manage")))).toBe(false);
    act(() => badge.click());

    act(() =>
      root!.render(
        <SessionBar
          session={wtSession}
          list={[wtSession]}
          running={false}
          advanced={true}
          onNew={() => {}}
          onNewWorktree={() => {}}
          onSettleWorktree={() => {}}
          onManageWorktrees={onManageWorktrees}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    act(() => badge.click());
    const manageItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.worktree_manage")));
    expect(manageItem).toBeDefined();
    act(() => manageItem!.click());
    expect(onManageWorktrees).toHaveBeenCalledTimes(1);
  });

  it("offers worktree cleanup checkbox in DeleteSessionsDialog only for unsettled worktree sessions", () => {
    const onConfirm = vi.fn();
    const wtSession = makeSession("wt-1", "WT Chat", {
      worktree: "wt-1",
      worktreeBranch: "blitz/wt-1",
    });
    const settledSession = makeSession("wt-2", "Settled WT", {
      worktree: "wt-2",
      lifecycle: "settled",
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(<DeleteSessionsDialog deleting={[settledSession]} onCancel={() => {}} onConfirm={onConfirm} />),
    );
    expect(document.body.querySelector(".delete-worktree-opt")).toBeNull();

    act(() =>
      root!.render(<DeleteSessionsDialog deleting={[wtSession]} onCancel={() => {}} onConfirm={onConfirm} />),
    );
    const checkbox = document.body.querySelector<HTMLInputElement>('.delete-worktree-opt input[type="checkbox"]')!;
    expect(checkbox).not.toBeNull();
    expect(checkbox.checked).toBe(false);
    act(() => checkbox.click());
    const delBtn = [...document.body.querySelectorAll<HTMLButtonElement>(".dialog button")].find((b) => b.textContent === t("desktop.chat.delete"))!;
    act(() => delBtn.click());
    expect(onConfirm).toHaveBeenCalledWith([wtSession], true);
  });

  it("shows a subtle skill count badge and skill tooltip on the Reasoning button when the session has applied skills", () => {
    const toggle = vi.fn();
    const plain = makeSession("s-plain", "Plain chat");
    const skilled = makeSession("s-skilled", "Skilled chat", {
      skills: [
        create(SkillUsageSummarySchema, { name: "go", skillType: 2, appliedType: 2, activations: 1, refsRead: 1 }),
        create(SkillUsageSummarySchema, { name: "testing-tdd", skillType: 3, appliedType: 3, activations: 1, scriptsRun: 1 }),
      ],
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <SessionBar
          session={plain}
          list={[plain]}
          running={false}
          onNew={() => {}}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
          reasoning={{ open: false, toggle }}
        />,
      ),
    );

    expect(host.querySelector(".reasoning-skill-badge")).toBeNull();
    const plainBtn = host.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.reasoning.open")}"]`);
    expect(plainBtn).not.toBeNull();

    act(() =>
      root!.render(
        <SessionBar
          session={skilled}
          list={[skilled]}
          running={false}
          onNew={() => {}}
          onLoad={() => {}}
          onRename={() => {}}
          onDelete={() => {}}
          reasoning={{ open: false, toggle }}
        />,
      ),
    );

    const badge = host.querySelector<HTMLElement>(".reasoning-skill-badge");
    expect(badge).not.toBeNull();
    expect(badge!.textContent).toBe("2");
    const skilledBtn = host.querySelector<HTMLButtonElement>(".reasoning-trigger button")!;
    expect(skilledBtn.getAttribute("title")).toContain("2 skills");
    expect(skilledBtn.getAttribute("title")).toContain("go, testing-tdd");
    act(() => skilledBtn.click());
    expect(toggle).toHaveBeenCalledTimes(1);
  });
});
