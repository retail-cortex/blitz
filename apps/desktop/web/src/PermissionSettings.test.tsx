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

let PermissionSettings: typeof import("./PermissionSettings").PermissionSettings;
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
  ]) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ PermissionSettings } = await import("./PermissionSettings"));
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

describe("PermissionSettings", () => {
  it("orders read-only toggle first, form second, and rules third, and puts static command text in an info tooltip", async () => {
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          describePermissions: () => ({
            rules: [{ effect: "allow", rule: "shell(npm test)" }],
            readOnlyDefaultsOn: true,
            readOnlyCommands: ["ls", "Get-ChildItem", "findstr"],
            readOnlyGuards: ["git … --output"],
          }),
        });
        service(WorkspaceService, {});
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <PermissionSettings workspace="" />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.querySelector(".permission-settings")).not.toBeNull());
    const panel = host.querySelector(".permission-settings")!;
    const children = [...panel.children];
    const builtinIdx = children.findIndex((el) => el.classList.contains("perm-builtin-row"));
    const formIdx = children.findIndex((el) => el.classList.contains("rule-add"));
    const listIdx = children.findIndex((el) => el.classList.contains("list"));
    expect(builtinIdx).toBeGreaterThan(-1);
    expect(formIdx).toBeGreaterThan(builtinIdx);
    expect(listIdx).toBeGreaterThan(formIdx);

    // Static command/guard description is not rendered inline before opening the tooltip.
    expect(panel.textContent).not.toContain("Get-ChildItem");
    expect(panel.querySelector('[role="tooltip"]')).toBeNull();

    const infoBtn = panel.querySelector<HTMLButtonElement>(`button[aria-label="${t("desktop.perm.builtin_info")}"]`)!;
    expect(infoBtn).not.toBeNull();
    expect(infoBtn.getAttribute("title")).toContain("Get-ChildItem");
    expect(infoBtn.getAttribute("title")).toContain("findstr");

    act(() => infoBtn.click());
    const tooltip = panel.querySelector('[role="tooltip"]')!;
    expect(tooltip).not.toBeNull();
    expect(tooltip.textContent).toContain("Get-ChildItem");
    expect(tooltip.textContent).toContain("findstr");
    expect(tooltip.textContent).toContain("git … --output");
  });
});
