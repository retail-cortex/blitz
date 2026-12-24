/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { createRouterTransport } from "@connectrpc/connect";
import { SnackbarProvider } from "@blitz/webui";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { ConfigService } from "./gen/blitz/v1/config_pb";
import { WorkspaceService } from "./gen/blitz/v1/workspace_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let SettingsDrawer: typeof import("./SettingsDrawer").SettingsDrawer;
let AppStateProvider: typeof import("./state").AppStateProvider;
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
    "HTMLSelectElement",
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
  ({ SettingsDrawer } = await import("./SettingsDrawer"));
  ({ AppStateProvider } = await import("./state"));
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

function setMockTransport() {
  setTransport(
    createRouterTransport(({ service }) => {
      service(ConfigService, {
        describeConfig: () => ({}),
        describePermissions: () => ({
          rules: [],
          readOnlyDefaultsOn: true,
          readOnlyCommands: ["ls", "Get-ChildItem"],
          readOnlyGuards: ["git … --output"],
        }),
        listSecrets: () => ({ secrets: [] }),
        listBrowserProfiles: () => ({ profiles: [] }),
      });
      service(WorkspaceService, {});
    }),
  );
}

describe("SettingsDrawer organization and Appearance grouping", () => {
  it("shows renamed nav entries, standalone Plugins/Browser/About, Evals in Resources, Secrets in Permissions, and 5 Appearance groups", async () => {
    setMockTransport();
    await savePrefs({ ...defaultPrefs, advanced: true, workspaces: [], active: "" });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <AppStateProvider>
            <SettingsDrawer initial="appearance" onClose={() => {}} />
          </AppStateProvider>
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.querySelectorAll('.settings-nav [role="tab"]').length).toBe(10));
    const navTabs = [...host.querySelectorAll<HTMLButtonElement>('.settings-nav [role="tab"]')].map((el) => el.textContent?.trim());
    expect(navTabs).toEqual([
      "AI Providers",
      "AI Personalization",
      "Appearance",
      "Resources",
      "Plugins",
      "Browser",
      "Jobs",
      "Permissions",
      "System",
      "About",
    ]);

    // Appearance is categorized into 5 titled card sections.
    const groups = [...host.querySelectorAll(".settings-group-title")].map((el) => el.textContent?.trim());
    expect(groups).toEqual([
      t("desktop.settings.appearance.group.theme"),
      t("desktop.settings.appearance.group.layout"),
      t("desktop.settings.appearance.group.chat"),
      t("desktop.settings.appearance.group.terminal"),
      t("desktop.settings.appearance.group.locale"),
    ]);

    // Resources shows Agents, Skills, Evals, Connectors as top-level tabs without nested .agents-switch.
    const resourcesTab = [...host.querySelectorAll<HTMLButtonElement>('.settings-nav [role="tab"]')].find((b) => b.textContent?.trim() === "Resources")!;
    act(() => resourcesTab.click());
    await vi.waitFor(() => expect(host!.querySelectorAll('.settings-pane > .tabs [role="tab"]').length).toBe(4));
    const resTabs = [...host.querySelectorAll<HTMLButtonElement>('.settings-pane > .tabs [role="tab"]')].map((b) => b.textContent?.trim());
    expect(resTabs).toEqual(["Agents", "Skills", "Evals", "Connectors"]);
    expect(host.querySelector(".agents-switch")).toBeNull();

    // Permissions holds Permissions and Secrets (and no Workspaces tab).
    const permTab = [...host.querySelectorAll<HTMLButtonElement>('.settings-nav [role="tab"]')].find((b) => b.textContent?.trim() === "Permissions")!;
    act(() => permTab.click());
    await vi.waitFor(() => expect(host!.querySelectorAll('.settings-pane > .tabs [role="tab"]').length).toBe(2));
    const permTabs = [...host.querySelectorAll<HTMLButtonElement>('.settings-pane > .tabs [role="tab"]')].map((b) => b.textContent?.trim());
    expect(permTabs).toEqual(["Permissions", "Secrets"]);
  });
});
