/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: DESK-14
import { Window } from "happy-dom";
import { act, useState } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { PaneOrder } from "./paneLayout";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let PaneOrderControl: typeof import("./PaneOrderControl").PaneOrderControl;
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
    "Text",
    "DocumentFragment",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "FocusEvent",
    "DragEvent",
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
  ({ PaneOrderControl } = await import("./PaneOrderControl"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("./i18n"));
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

function renderControl(initial: PaneOrder, onSpy?: (next: PaneOrder) => void) {
  function Harness() {
    const [order, setOrder] = useState<PaneOrder>(initial);
    return (
      <PaneOrderControl
        value={order}
        onChange={(next) => {
          setOrder(next);
          onSpy?.(next);
        }}
      />
    );
  }
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  act(() => {
    root!.render(<Harness />);
  });
  return host;
}

const slotOrder = (el: HTMLElement) =>
  [...el.querySelectorAll<HTMLElement>(".pane-order-slot")].map((s) => s.dataset.pane);

const findButton = (el: HTMLElement, ariaName: string) =>
  el.querySelector<HTMLButtonElement>(`button[aria-label="${ariaName}"]`);

describe("PaneOrderControl (DESK-14)", () => {
  it("renders default order with disabled boundary buttons and no Reset button", () => {
    const el = renderControl(["files", "content", "chat"]);
    expect(slotOrder(el)).toEqual(["files", "content", "chat"]);
    expect(el.querySelector('.pane-order-slot[data-pane="content"]')?.classList.contains("pane-order-flex")).toBe(true);

    const filesLeft = findButton(el, t("desktop.settings.pane_order.move_left", { pane: t("desktop.settings.pane_order.files") }));
    const filesRight = findButton(el, t("desktop.settings.pane_order.move_right", { pane: t("desktop.settings.pane_order.files") }));
    const chatLeft = findButton(el, t("desktop.settings.pane_order.move_left", { pane: t("desktop.settings.pane_order.chat") }));
    const chatRight = findButton(el, t("desktop.settings.pane_order.move_right", { pane: t("desktop.settings.pane_order.chat") }));

    expect(filesLeft?.disabled).toBe(true);
    expect(filesRight?.disabled).toBe(false);
    expect(chatLeft?.disabled).toBe(false);
    expect(chatRight?.disabled).toBe(true);
    expect(el.querySelector(".pane-order-footer")).toBeNull();
  });

  it("moves frames via Move left and Move right buttons and resets to default", () => {
    const seen: PaneOrder[] = [];
    const el = renderControl(["files", "content", "chat"], (n) => seen.push(n));

    const filesRight = findButton(el, t("desktop.settings.pane_order.move_right", { pane: t("desktop.settings.pane_order.files") }))!;
    act(() => filesRight.click());
    expect(slotOrder(el)).toEqual(["content", "files", "chat"]);

    const chatLeft = findButton(el, t("desktop.settings.pane_order.move_left", { pane: t("desktop.settings.pane_order.chat") }))!;
    act(() => chatLeft.click());
    expect(slotOrder(el)).toEqual(["content", "chat", "files"]);

    const resetBtn = el.querySelector<HTMLButtonElement>(".pane-order-footer button");
    expect(resetBtn).not.toBeNull();
    act(() => resetBtn!.click());
    expect(slotOrder(el)).toEqual(["files", "content", "chat"]);
    expect(el.querySelector(".pane-order-footer")).toBeNull();
    expect(seen).toEqual([
      ["content", "files", "chat"],
      ["content", "chat", "files"],
      ["files", "content", "chat"],
    ]);
  });

  it("moves frames via ArrowLeft and ArrowRight keyboard navigation on focused slots", () => {
    const el = renderControl(["files", "content", "chat"]);
    const contentSlot = el.querySelector<HTMLElement>('.pane-order-slot[data-pane="content"]')!;

    act(() => {
      contentSlot.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
    });
    expect(slotOrder(el)).toEqual(["content", "files", "chat"]);

    const movedContent = el.querySelector<HTMLElement>('.pane-order-slot[data-pane="content"]')!;
    act(() => {
      movedContent.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    });
    expect(slotOrder(el)).toEqual(["files", "content", "chat"]);
  });

  it("reorders frames via drag-and-drop between slots", () => {
    const el = renderControl(["files", "content", "chat"]);
    const filesSlot = el.querySelector<HTMLElement>('.pane-order-slot[data-pane="files"]')!;
    const chatSlot = el.querySelector<HTMLElement>('.pane-order-slot[data-pane="chat"]')!;
    const store = new Map<string, string>();
    const dt = {
      effectAllowed: "",
      dropEffect: "",
      setData: (k: string, v: string) => store.set(k, v),
      getData: (k: string) => store.get(k) ?? "",
    };

    const dragEvent = (type: string) => {
      const ev = new Event(type, { bubbles: true, cancelable: true });
      Object.defineProperty(ev, "dataTransfer", { value: dt });
      return ev;
    };

    act(() => {
      filesSlot.dispatchEvent(dragEvent("dragstart"));
    });
    expect(filesSlot.classList.contains("dragging")).toBe(true);

    act(() => {
      chatSlot.dispatchEvent(dragEvent("dragover"));
    });
    expect(chatSlot.classList.contains("drop-target")).toBe(true);

    act(() => {
      chatSlot.dispatchEvent(dragEvent("drop"));
    });
    expect(slotOrder(el)).toEqual(["content", "chat", "files"]);
    expect(el.querySelector(".dragging")).toBeNull();
    expect(el.querySelector(".drop-target")).toBeNull();
  });
});
