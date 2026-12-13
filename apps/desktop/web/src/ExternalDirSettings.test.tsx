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

import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { configChangedEvent, filesTouchedEvent } from "./events";
import { ExternalDirMode, ExternalDirScope, type ExternalDir } from "./gen/blitz/v1/workspace_pb";
import { t } from "./i18n";

const state = vi.hoisted(() => ({
  dirs: [] as Pick<ExternalDir, "path" | "mode" | "scope" | "active">[],
  needsReopen: false,
}));

vi.mock("./desktop", () => ({
  chooseWorkspace: async () => "",
}));

vi.mock("./api", () => ({
  workspaces: {
    listExternalDirs: async () => ({
      dirs: state.dirs,
      needsReopen: state.needsReopen,
      sandboxWarnings: [],
    }),
    addExternalDir: async ({ path, mode }: { path: string; mode: ExternalDirMode }) => {
      state.dirs = [...state.dirs, { path, mode, scope: ExternalDirScope.WORKSPACE, active: true }];
      return { dirs: state.dirs, reopened: false, needsReopen: false };
    },
    updateExternalDir: async ({ path, mode }: { path: string; mode: ExternalDirMode }) => {
      state.dirs = state.dirs.map((d) => (d.path === path ? { ...d, mode } : d));
      return { dirs: state.dirs, reopened: false, needsReopen: false };
    },
    removeExternalDir: async ({ path }: { path: string }) => {
      state.dirs = state.dirs.filter((d) => d.path !== path);
      return { dirs: state.dirs, reopened: false, needsReopen: false };
    },
    closeWorkspace: async () => ({}),
    getSandbox: async () => ({ summary: [], warnings: [] }),
  },
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let ExternalDirSettings: typeof import("./ExternalDirSettings").ExternalDirSettings;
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
    "HTMLInputElement",
    "HTMLSelectElement",
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "CustomEvent",
    "getComputedStyle",
  ]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ ExternalDirSettings } = await import("./ExternalDirSettings"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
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
  state.dirs = [];
  state.needsReopen = false;
});

async function renderSettings(dir = "/repo") {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => {
    root!.render(
      <SnackbarProvider>
        <ExternalDirSettings dir={dir} />
      </SnackbarProvider>,
    );
    await new Promise<void>((r) => setTimeout(r, 20));
  });
  return host;
}

describe("ExternalDirSettings UI", () => {
  it("hides the reload workspace button and banner when all external dirs are active", async () => {
    state.dirs = [{ path: "/opt/ext", mode: ExternalDirMode.READ_ONLY, scope: ExternalDirScope.WORKSPACE, active: true }];
    state.needsReopen = false;

    const el = await renderSettings();
    await vi.waitFor(() => expect(el.textContent).toContain("/opt/ext"));
    expect(el.textContent).not.toContain(t("desktop.extdirs.reload_workspace"));
    expect(el.textContent).not.toContain(t("desktop.extdirs.needs_reopen"));
  });

  it("shows the reload workspace button and banner when reload is needed", async () => {
    state.dirs = [{ path: "/opt/ext", mode: ExternalDirMode.READ_ONLY, scope: ExternalDirScope.WORKSPACE, active: false }];
    state.needsReopen = true;

    const el = await renderSettings();
    await vi.waitFor(() => expect(el.textContent).toContain(t("desktop.extdirs.needs_reopen")));
    expect(el.textContent).toContain(t("desktop.extdirs.reload_workspace"));
  });

  it("dispatches configChanged and filesTouched on add, update, and remove", async () => {
    state.dirs = [{ path: "/opt/ext", mode: ExternalDirMode.READ_ONLY, scope: ExternalDirScope.WORKSPACE, active: true }];
    const events: string[] = [];
    const onCfg = (e: Event) => events.push(`cfg:${(e as CustomEvent<{ dir: string }>).detail.dir}`);
    const onTouched = (e: Event) => events.push(`touched:${(e as CustomEvent<{ dir: string }>).detail.dir}`);
    window.addEventListener(configChangedEvent, onCfg);
    window.addEventListener(filesTouchedEvent, onTouched);

    try {
      const el = await renderSettings("/repo");
      await vi.waitFor(() => expect(el.textContent).toContain("/opt/ext"));

      // Toggle mode -> updateExternalDir
      const toggleBtn = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.extdirs.toggle_mode")}"]`);
      expect(toggleBtn).not.toBeNull();
      await act(async () => {
        toggleBtn!.click();
        await new Promise<void>((r) => setTimeout(r, 20));
      });
      expect(events).toEqual(["cfg:/repo", "touched:/repo"]);
      events.length = 0;

      // Remove -> removeExternalDir
      const removeBtn = el.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.extdirs.remove")}"]`);
      expect(removeBtn).not.toBeNull();
      await act(async () => {
        removeBtn!.click();
        await new Promise<void>((r) => setTimeout(r, 20));
      });
      expect(events).toEqual(["cfg:/repo", "touched:/repo"]);
      events.length = 0;

      // Stage and submit -> addExternalDir
      const input = el.querySelector<HTMLInputElement>(`input[aria-label="${t("desktop.extdirs.path_label")}"]`);
      expect(input).not.toBeNull();
      await act(async () => {
        const setter = Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype, "value")?.set;
        setter?.call(input, "/opt/new-ext");
        input!.dispatchEvent(new Event("input", { bubbles: true }));
        await new Promise<void>((r) => setTimeout(r, 10));
      });
      const stageBtn = [...el.querySelectorAll("button")].find((b) => b.textContent?.includes(t("desktop.extdirs.stage")));
      expect(stageBtn).toBeDefined();
      await act(async () => {
        stageBtn!.click();
        await new Promise<void>((r) => setTimeout(r, 10));
      });
      const submitBtn = [...el.querySelectorAll("button")].find((b) => b.textContent?.includes(t("desktop.extdirs.submit_pending")));
      expect(submitBtn).toBeDefined();
      await act(async () => {
        submitBtn!.click();
        await new Promise<void>((r) => setTimeout(r, 20));
      });
      expect(events).toEqual(["cfg:/repo", "touched:/repo"]);
    } finally {
      window.removeEventListener(configChangedEvent, onCfg);
      window.removeEventListener(filesTouchedEvent, onTouched);
    }
  });
});
