/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-10, SES-62, SES-63, DSK-124
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SessionInfoSchema, SkillUsageSummarySchema, type SessionInfo } from "./gen/blitz/v1/session_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let HistoryContent: typeof import("./HistoryMenu").HistoryContent;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("./i18n").t;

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
  ({ HistoryContent } = await import("./HistoryMenu"));
  ({ t } = await import("./i18n"));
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

function makeSession(id: string, title: string, overrides?: MessageInitShape<typeof SessionInfoSchema>): SessionInfo {
  return create(SessionInfoSchema, {
    id,
    title,
    workspace: "/repo",
    messageCount: 2,
    ...overrides,
  });
}

function menuItems(): HTMLButtonElement[] {
  return [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')];
}

describe("HistoryContent collapsible lifecycle grouping and actions (DESK-10, SES-62, SES-63, DSK-124)", () => {
  it("groups sessions into Pinned, Working, Active, Snoozed, and collapsible Settled sections", () => {
    const future = timestampFromDate(new Date(Date.now() + 2 * 3600_000));
    const sessions = [
      makeSession("s-pin", "Pinned design", { pinned: true }),
      makeSession("s-pr", "PR watcher", { prNumber: 42, watchPr: true }),
      makeSession("s-bg", "Background job"),
      makeSession("s-active", "Active chat"),
      makeSession("s-snooze", "Later task", { lifecycle: "snoozed", snoozeUntil: future }),
      makeSession("s-settled", "Done task", { lifecycle: "settled" }),
    ];

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryContent
          list={sessions}
          current="s-active"
          backgroundSessions={new Set(["s-bg"])}
          onLoad={() => {}}
          onDelete={() => {}}
          onUpdateLifecycle={() => {}}
        />,
      ),
    );

    const groupHeads = [...host.querySelectorAll<HTMLButtonElement>(".history-group-head")];
    expect(groupHeads.map((h) => h.querySelector(".history-group-label")?.textContent)).toEqual([
      t("desktop.chat.group.pinned"),
      t("desktop.chat.group.working"),
      t("desktop.chat.group.active"),
      t("desktop.chat.group.snoozed"),
      t("desktop.chat.group.settled"),
    ]);

    // Working section holds both the watched PR and the background run.
    const workingSection = host.querySelector(".history-group-working")!;
    expect(workingSection.textContent).toContain("PR watcher");
    expect(workingSection.textContent).toContain("PR #42");
    expect(workingSection.textContent).toContain("Background job");

    // Settled starts collapsed when non-settled sections exist; clicking its header expands it.
    const settledHead = groupHeads[4];
    expect(settledHead.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector(".history-group-settled .history-row")).toBeNull();
    act(() => settledHead.click());
    expect(settledHead.getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector(".history-group-settled")?.textContent).toContain("Done task");

    // Collapsing Active hides its rows.
    const activeHead = groupHeads[2];
    expect(activeHead.getAttribute("aria-expanded")).toBe("true");
    act(() => activeHead.click());
    expect(activeHead.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector(".history-group-active .history-row")).toBeNull();
  });

  it("invokes onUpdateLifecycle for pin, snooze, wake, settle, and reactivate actions", () => {
    const onUpdateLifecycle = vi.fn();
    const future = timestampFromDate(new Date(Date.now() + 3600_000));
    const active = makeSession("s-active", "Active chat");
    const snoozed = makeSession("s-snooze", "Snoozed chat", { lifecycle: "snoozed", snoozeUntil: future });
    const settled = makeSession("s-settled", "Settled chat", { lifecycle: "settled" });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryContent
          list={[active, snoozed, settled]}
          onLoad={() => {}}
          onDelete={() => {}}
          onUpdateLifecycle={onUpdateLifecycle}
        />,
      ),
    );

    // Quick pin button on Active chat.
    const activeRow = host.querySelector(".history-group-active .history-row")!;
    const pinBtn = activeRow.querySelector<HTMLButtonElement>(".history-pin")!;
    act(() => pinBtn.click());
    expect(onUpdateLifecycle).toHaveBeenCalledWith(active, { pinned: true });

    // Snooze 1 hour via row lifecycle menu.
    const activeMore = activeRow.querySelector<HTMLButtonElement>(".history-more")!;
    act(() => activeMore.click());
    const snooze1h = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.lifecycle.snooze_1h")))!;
    expect(snooze1h).toBeDefined();
    act(() => snooze1h.click());
    expect(onUpdateLifecycle).toHaveBeenLastCalledWith(
      active,
      expect.objectContaining({ lifecycle: "snoozed", snoozeUntil: expect.any(Date) }),
    );

    // Settle active chat.
    act(() => activeMore.click());
    const settleItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.lifecycle.settle")))!;
    act(() => settleItem.click());
    expect(onUpdateLifecycle).toHaveBeenLastCalledWith(active, { lifecycle: "settled" });

    // Wake now (clear snooze) on snoozed chat.
    const snoozedMore = host.querySelector<HTMLButtonElement>(".history-group-snoozed .history-more")!;
    act(() => snoozedMore.click());
    const wakeItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.lifecycle.snooze_clear")))!;
    expect(wakeItem).toBeDefined();
    act(() => wakeItem.click());
    expect(onUpdateLifecycle).toHaveBeenLastCalledWith(snoozed, { lifecycle: "" });

    // Expand settled section and reactivate settled chat.
    const settledHead = host.querySelector<HTMLButtonElement>(".history-group-settled .history-group-head")!;
    act(() => settledHead.click());
    const settledMore = host.querySelector<HTMLButtonElement>(".history-group-settled .history-more")!;
    act(() => settledMore.click());
    const reactivateItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.lifecycle.reactivate")))!;
    expect(reactivateItem).toBeDefined();
    act(() => reactivateItem.click());
    expect(onUpdateLifecycle).toHaveBeenLastCalledWith(settled, { lifecycle: "" });
  });

  it("renders skill pills with Type 1/2/3 badges, +N overflow tooltip, and filters sessions by skill name", () => {
    const withSkills = makeSession("s-skills", "Refactor auth service", {
      skills: [
        create(SkillUsageSummarySchema, { name: "code-review", skillType: 1, appliedType: 1, activations: 1 }),
        create(SkillUsageSummarySchema, { name: "go", skillType: 2, appliedType: 2, activations: 2, refsRead: 3 }),
        create(SkillUsageSummarySchema, { name: "testing-tdd", skillType: 3, appliedType: 3, activations: 1, refsRead: 1, scriptsRun: 2, failures: 1 }),
        create(SkillUsageSummarySchema, { name: "playwright", skillType: 3, appliedType: 2, activations: 1, refsRead: 2, scriptsRun: 0, meta: true }),
      ],
    });
    const plain = makeSession("s-plain", "Quick note");

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryContent
          list={[withSkills, plain]}
          onLoad={() => {}}
          onDelete={() => {}}
        />,
      ),
    );

    const pills = [...host.querySelectorAll<HTMLElement>(".history-skill-pill")];
    expect(pills).toHaveLength(3);
    expect(pills.map((p) => p.querySelector(".history-skill-name")?.textContent)).toEqual(["code-review", "go", "testing-tdd"]);
    expect(pills.map((p) => p.querySelector(".history-skill-type")?.getAttribute("data-skill-type"))).toEqual(["1", "2", "3"]);
    expect(pills[2].classList.contains("is-failed")).toBe(true);

    const more = host.querySelector<HTMLElement>(".history-skill-more");
    expect(more).not.toBeNull();
    expect(more!.textContent).toBe("+1");
    const fullTip = more!.getAttribute("title") ?? "";
    expect(fullTip).toContain("code-review");
    expect(fullTip).toContain("go");
    expect(fullTip).toContain("3 refs");
    expect(fullTip).toContain("testing-tdd");
    expect(fullTip).toContain("2 scripts");
    expect(fullTip).toContain("1 failed");
    expect(fullTip).toContain("playwright");

    // Searching by an overflowed skill name filters the list to that session.
    const search = host.querySelector<HTMLInputElement>('input[type="search"]')!;
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(search, "playwright");
      search.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const titles = [...host.querySelectorAll(".history-item-title")].map((el) => el.textContent);
    expect(titles).toEqual(["Refactor auth service"]);
  });

  it("exposes View reasoning in the session row menu and invokes onViewReasoning", () => {
    const onViewReasoning = vi.fn();
    const onClose = vi.fn();
    const s1 = makeSession("s-1", "Inspect graph");

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <HistoryContent
          list={[s1]}
          onLoad={() => {}}
          onDelete={() => {}}
          onUpdateLifecycle={() => {}}
          onViewReasoning={onViewReasoning}
          onClose={onClose}
        />,
      ),
    );

    const more = host.querySelector<HTMLButtonElement>(".history-more")!;
    act(() => more.click());
    const viewItem = menuItems().find((b) => b.textContent?.includes(t("desktop.chat.view_reasoning")));
    expect(viewItem).toBeDefined();
    act(() => viewItem!.click());
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onViewReasoning).toHaveBeenCalledWith("s-1");
  });
});
