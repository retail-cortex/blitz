// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Tests for ScratchTypePicker, PromoteScratchDialog, BufferOverwriteDialog, and
// LargeScratchAttachDialog (Implements: SCR-01, SCR-04, SCR-06, SCR-07, SCR-10, SCR-12).
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let ScratchTypePicker: typeof import("./ScratchTypePicker").ScratchTypePicker;
let PromoteScratchDialog: typeof import("./ScratchTypePicker").PromoteScratchDialog;
let BufferOverwriteDialog: typeof import("./ScratchTypePicker").BufferOverwriteDialog;
let LargeScratchAttachDialog: typeof import("./ScratchTypePicker").LargeScratchAttachDialog;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("../i18n").t;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLInputElement", "HTMLButtonElement", "Event", "KeyboardEvent", "MouseEvent", "FocusEvent", "getComputedStyle"]) {
    const v = w[name];
    if (v !== undefined) vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ ScratchTypePicker, PromoteScratchDialog, BufferOverwriteDialog, LargeScratchAttachDialog } = await import("./ScratchTypePicker"));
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
});

function setInputValue(el: HTMLInputElement, value: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

describe("ScratchTypePicker and Scratch dialogs", () => {
  it("filters languages, supports keyboard navigation and Enter/Esc (SCR-01, SCR-04, SCR-06)", () => {
    const onSelect = vi.fn();
    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    act(() =>
      root!.render(
        <ScratchTypePicker mode="new" scopeLabel="Workspace" defaultExt="sql" onSelect={onSelect} onClose={onClose} />,
      ),
    );

    const options = [...host.querySelectorAll<HTMLButtonElement>('[role="option"]')];
    expect(options.length).toBeGreaterThan(10);
    // defaultExt "sql" is promoted to the first item (SCR-04).
    expect(options[0].textContent).toContain(".sql");

    const input = host.querySelector<HTMLInputElement>("input")!;
    act(() => setInputValue(input, "go"));
    const filtered = [...host.querySelectorAll<HTMLButtonElement>('[role="option"]')];
    expect(filtered[0].textContent).toContain("Go");

    // ArrowDown moves selection, ArrowUp returns to Go, Enter picks Go.
    act(() => input.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true })));
    act(() => input.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true })));
    act(() => input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true })));
    expect(onSelect).toHaveBeenCalledWith("go");

    // Custom extension fallback works when typing an unlisted extension.
    act(() => setInputValue(input, "zig"));
    const customOpts = [...host.querySelectorAll<HTMLButtonElement>('[role="option"]')];
    expect(customOpts.some((o) => o.textContent?.includes(".zig"))).toBe(true);
    act(() => customOpts[0].click());
    expect(onSelect).toHaveBeenCalledWith("zig");

    // Escape closes the modal via useModal.
    act(() => document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(onClose).toHaveBeenCalled();
  });

  it("PromoteScratchDialog submits workspace-relative path for Move and Copy (SCR-07)", () => {
    const onPromote = vi.fn();
    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    act(() => root!.render(<PromoteScratchDialog initialPath="scratch.sql" onPromote={onPromote} onClose={onClose} />));

    const pathInput = host.querySelector<HTMLInputElement>('input[type="text"], input:not([type])')!;
    act(() => setInputValue(pathInput, "queries/report.sql"));
    const checkbox = host.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    act(() => checkbox.click());

    const copyBtn = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.scratches.promote_copy")),
    );
    expect(copyBtn).toBeDefined();
    act(() => copyBtn!.click());
    expect(onPromote).toHaveBeenCalledWith("queries/report.sql", true);
  });

  it("BufferOverwriteDialog confirms non-empty buffer_1.txt overwrite (SCR-10)", () => {
    const onConfirm = vi.fn();
    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    act(() => root!.render(<BufferOverwriteDialog onConfirm={onConfirm} onClose={onClose} />));
    expect(host.textContent).toContain("buffer_1.txt");

    const confirmBtn = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.scratches.buffer_overwrite_confirm")),
    );
    act(() => confirmBtn!.click());
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });

  it("LargeScratchAttachDialog warns when file exceeds 5 MB limit (SCR-12)", () => {
    const onConfirm = vi.fn();
    const onClose = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    act(() =>
      root!.render(
        <LargeScratchAttachDialog name="dump.json" sizeBytes={6 * 1024 * 1024} onConfirm={onConfirm} onClose={onClose} />,
      ),
    );
    expect(host.textContent).toContain("dump.json");

    const confirmBtn = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) =>
      b.textContent?.includes(t("desktop.scratches.large_attach_confirm")),
    );
    act(() => confirmBtn!.click());
    expect(onConfirm).toHaveBeenCalledTimes(1);
  });
});
