/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { ConfigService, InstalledPluginSchema, PluginConfigParamSchema } from "./gen/blitz/v1/config_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let PluginConfigForm: typeof import("./PluginConfigForm").PluginConfigForm;
let PluginsPane: typeof import("./studio/PluginsPane").PluginsPane;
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
  ({ PluginConfigForm } = await import("./PluginConfigForm"));
  ({ PluginsPane } = await import("./studio/PluginsPane"));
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
});

const txt = (s: string) => s;

function sampleParams() {
  return [
    create(PluginConfigParamSchema, {
      key: "strict",
      displayName: "Strict Mode",
      description: txt("Enable strict checks"),
      type: "boolean",
      defaultValueJson: "false",
      valueJson: "false",
      inheritedValueJson: "false",
      isOverridden: false,
    }),
    create(PluginConfigParamSchema, {
      key: "retries",
      displayName: "Retry Count",
      description: txt("Number of retries"),
      type: "number",
      defaultValueJson: "2",
      valueJson: "2",
      inheritedValueJson: "2",
      isOverridden: false,
    }),
    create(PluginConfigParamSchema, {
      key: "endpoint",
      displayName: "Endpoint",
      description: txt("Custom URL"),
      type: "string",
      defaultValueJson: "\"https://example.com\"",
      valueJson: "\"https://example.com\"",
      inheritedValueJson: "\"https://example.com\"",
      isOverridden: false,
    }),
    create(PluginConfigParamSchema, {
      key: "mode",
      displayName: "Mode",
      description: txt("Execution mode"),
      type: "select",
      defaultValueJson: "\"fast\"",
      valueJson: "\"fast\"",
      inheritedValueJson: "\"fast\"",
      listValues: ["fast", "thorough"],
      isOverridden: false,
    }),
    create(PluginConfigParamSchema, {
      key: "tags",
      displayName: "Tags",
      description: txt("Tag list"),
      type: "string_array",
      defaultValueJson: "[\"a\"]",
      valueJson: "[\"a\"]",
      inheritedValueJson: "[\"a\"]",
      isOverridden: true,
    }),
  ];
}

describe("PluginConfigForm & Studio PluginsPane", () => {
  it("renders all 5 parameter types, saves changes, resets overridden fields, and supports workspace overrides", async () => {
    const setMock = vi.fn(({ workspace, valuesJson, resetKeys, workspaceEnabled }) => ({
      name: "harness-kit",
      params: sampleParams().map((p) => (p.key === "tags" && resetKeys.includes("tags") ? { ...p, isOverridden: false, valueJson: "[\"a\"]" } : p)),
      workspaceEnabled: workspaceEnabled || "inherit",
      globalEnabled: true,
      _saved: { workspace, valuesJson, resetKeys, workspaceEnabled },
    }));

    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          listInstalledPlugins: () => ({
            plugins: [
              create(InstalledPluginSchema, {
                name: "harness-kit",
                version: "1.0.0",
                description: txt("Test plugin"),
                enabled: true,
                configParams: sampleParams(),
              }),
            ],
            orgPluginsOff: false,
            marketplaces: [],
          }),
          getPluginConfig: () => ({
            name: "harness-kit",
            params: sampleParams(),
            workspaceEnabled: "inherit",
            globalEnabled: true,
          }),
          setPluginConfig: setMock,
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <PluginsPane workspace="/ws" />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.querySelector(".plugin-config-form")).not.toBeNull());
    expect(host.textContent).toContain("plugins.harness-kit.strict");
    expect(host.textContent).toContain("plugins.harness-kit.retries");
    expect(host.textContent).toContain("plugins.harness-kit.endpoint");
    expect(host.textContent).toContain("plugins.harness-kit.mode");
    expect(host.textContent).toContain("plugins.harness-kit.tags");

    // Toggle boolean switch, change workspace override to "enable", and reset overridden tag list.
    const strictSwitch = host.querySelector<HTMLInputElement>('input[aria-label="Strict Mode"]')!;
    await act(async () => {
      strictSwitch.click();
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    const wsSelect = host.querySelector<HTMLSelectElement>('select[aria-label="Workspace status"]')!;
    act(() => {
      wsSelect.value = "enable";
      wsSelect.dispatchEvent(new Event("change", { bubbles: true }));
    });

    const tagsCard = [...host.querySelectorAll<HTMLElement>(".plugin-param-card")].find((el) => el.textContent?.includes("plugins.harness-kit.tags"))!;
    const resetBtn = [...tagsCard.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Reset"))!;
    await act(async () => {
      resetBtn.click();
    });

    const saveBtn = [...host.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes("Save settings"))!;
    await act(async () => {
      saveBtn.click();
    });

    expect(setMock).toHaveBeenCalledTimes(1);
    const arg = setMock.mock.calls[0][0];
    expect(arg.workspace).toBe("/ws");
    expect(arg.workspaceEnabled).toBe("enable");
    expect(arg.valuesJson).toEqual({ strict: "true" });
    expect(arg.resetKeys).toEqual(["tags"]);
  });

  it("supports standalone PluginConfigForm in global scope", async () => {
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          getPluginConfig: () => ({
            name: "harness-kit",
            params: sampleParams(),
            workspaceEnabled: "inherit",
            globalEnabled: true,
          }),
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <PluginConfigForm pluginName="harness-kit" />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => expect(host!.querySelector(".plugin-config-form")).not.toBeNull());
    expect(host.querySelector('select[aria-label="Workspace status"]')).toBeNull();
  });
});
