/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { createRouterTransport } from "@connectrpc/connect";
import { mdiPencilOutline, mdiTuneVariant } from "@mdi/js";
import { SnackbarProvider } from "@blitz/webui";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { ConfigService } from "./gen/blitz/v1/config_pb";
import { RunStatus, WorkerRunSchema, WorkerSchema, WorkerService } from "./gen/blitz/v1/worker_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let MenuBar: typeof import("./MenuBar").MenuBar;
let AppStateProvider: typeof import("./state").AppStateProvider;
let createRoot: typeof import("react-dom/client").createRoot;
let t: typeof import("./i18n").t;
let savePrefs: typeof import("./desktop").savePrefs;
let defaultPrefs: typeof import("./prefs").defaultPrefs;
let watchWorkerFailures: typeof import("./workerFailures").watchWorkerFailures;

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
  ({ MenuBar } = await import("./MenuBar"));
  ({ AppStateProvider } = await import("./state"));
  ({ createRoot } = await import("react-dom/client"));
  ({ t } = await import("./i18n"));
  ({ savePrefs } = await import("./desktop"));
  ({ defaultPrefs } = await import("./prefs"));
  ({ watchWorkerFailures } = await import("./workerFailures"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(async () => {
  watchWorkerFailures({});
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

function defaultTransport(workers: ReturnType<typeof create<typeof WorkerSchema>>[] = []) {
  setTransport(
    createRouterTransport(({ service }) => {
      service(ConfigService, {});
      service(WorkerService, { listWorkers: () => ({ workers }) });
    }),
  );
}

describe("MenuBar workspace title, settings icon, and Studio menu removal", () => {
  it("shows 'Workspaces' and no workspace settings button when no workspace is selected", async () => {
    defaultTransport();
    await savePrefs({ ...defaultPrefs, advanced: true, workspaces: [], active: "" });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <AppStateProvider>
            <MenuBar dir="" onCloseWorkspace={() => {}} onOpenWorkspace={() => {}} onSearch={() => {}} onSettings={() => {}} />
          </AppStateProvider>
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.querySelector(".menubar")).not.toBeNull());
    expect(buttons(host).some((b) => b.textContent?.includes(t("desktop.menu.workspaces")))).toBe(true);
    expect(host.querySelector(".menubar-ws-settings")).toBeNull();
    expect(buttons(host).some((b) => b.textContent?.includes(t("desktop.studio")))).toBe(false);
  });

  it("displays the active workspace name, renders mdiTuneVariant beside it and in the menu, and removes the Studio menu", async () => {
    defaultTransport();
    await savePrefs({
      ...defaultPrefs,
      advanced: true,
      active: "/repos/alpha",
      workspaces: [{ dir: "/repos/alpha", name: "Alpha Project", open: true }],
    });

    const onSettings = vi.fn();
    const onCloseStudio = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <AppStateProvider>
            <MenuBar
              dir="/repos/alpha"
              studioOpen={false}
              onCloseStudio={onCloseStudio}
              onCloseWorkspace={() => {}}
              onOpenWorkspace={() => {}}
              onSearch={() => {}}
              onSettings={onSettings}
            />
          </AppStateProvider>
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.textContent).toContain("Alpha Project"));
    const wsTrigger = buttons(host).find((b) => b.getAttribute("aria-haspopup") === "menu" && b.textContent?.includes("Alpha Project"))!;
    expect(wsTrigger).toBeDefined();
    expect(buttons(host).some((b) => b.textContent?.trim() === t("desktop.menu.workspaces"))).toBe(false);
    expect(buttons(host).some((b) => b.textContent?.includes(t("desktop.studio")))).toBe(false);

    // Top-bar workspace settings icon button uses mdiTuneVariant (not mdiPencilOutline) and opens Studio › Settings.
    const wsSettingsLabel = t("desktop.menu.workspaces.edit", { name: "Alpha Project" });
    const topSettingsBtn = host.querySelector<HTMLButtonElement>(`.menubar-ws-settings button[aria-label="${wsSettingsLabel}"]`)!;
    expect(topSettingsBtn).not.toBeNull();
    expect(topSettingsBtn.querySelector("path")?.getAttribute("d")).toBe(mdiTuneVariant);
    expect(host.innerHTML).not.toContain(mdiPencilOutline);

    act(() => topSettingsBtn.click());
    expect(onSettings).toHaveBeenCalledWith("workspaces", "/repos/alpha");
    expect(onCloseStudio).not.toHaveBeenCalled();

    // Open Workspaces dropdown and confirm the row action also uses mdiTuneVariant.
    act(() => wsTrigger.click());
    const menuEditBtn = [...document.body.querySelectorAll<HTMLButtonElement>(`.menu-row-action button[aria-label="${wsSettingsLabel}"]`)][0];
    expect(menuEditBtn).toBeDefined();
    expect(menuEditBtn.querySelector("path")?.getAttribute("d")).toBe(mdiTuneVariant);
    expect(document.body.innerHTML).not.toContain(mdiPencilOutline);

    act(() => menuEditBtn.click());
    expect(onSettings).toHaveBeenCalledTimes(2);
    expect(onSettings).toHaveBeenLastCalledWith("workspaces", "/repos/alpha");
  });

  it("falls back to directory basename when workspace has no custom name, toggles Studio closed when open, and shows failed-jobs dot", async () => {
    defaultTransport([
      create(WorkerSchema, {
        name: "nightly",
        lastRun: create(WorkerRunSchema, {
          status: RunStatus.FAILED,
          started: timestampFromDate(new Date("2026-12-23T00:00:00Z")),
        }),
      }),
    ]);
    await savePrefs({
      ...defaultPrefs,
      advanced: false,
      active: "/repos/my-repo",
      workspaces: [{ dir: "/repos/my-repo", open: true }],
    });
    watchWorkerFailures({ "/repos/my-repo": 0 });

    const onSettings = vi.fn();
    const onCloseStudio = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <AppStateProvider>
            <MenuBar
              dir="/repos/my-repo"
              studioOpen={true}
              onCloseStudio={onCloseStudio}
              onCloseWorkspace={() => {}}
              onOpenWorkspace={() => {}}
              onSearch={() => {}}
              onSettings={onSettings}
            />
          </AppStateProvider>
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.textContent).toContain("my-repo"));
    await vi.waitFor(() => expect(host!.querySelector(".menubar-ws-settings .menubar-dot")).not.toBeNull());
    const topSettingsBtn = host.querySelector<HTMLButtonElement>(".menubar-ws-settings button")!;
    expect(topSettingsBtn.getAttribute("aria-pressed")).toBe("true");
    act(() => topSettingsBtn.click());
    expect(onCloseStudio).toHaveBeenCalledTimes(1);
    expect(onSettings).not.toHaveBeenCalled();
  });
});
