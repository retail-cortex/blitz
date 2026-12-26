/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { SnackbarProvider } from "@blitz/webui";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { setTransport } from "./api";
import { ConfigService, DescribeConfigResponseSchema, KeySource } from "./gen/blitz/v1/config_pb";
import { catalogFrom } from "./models";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let TierSettingsView: typeof import("./TierSettingsView").TierSettingsView;
let configuredTierModels: typeof import("./TierSettingsView").configuredTierModels;
let refreshModelCatalog: typeof import("./ModelInput").refreshModelCatalog;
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
  ({ TierSettingsView, configuredTierModels } = await import("./TierSettingsView"));
  ({ refreshModelCatalog } = await import("./ModelInput"));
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
  refreshModelCatalog("");
});

describe("configuredTierModels", () => {
  it("constrains choices to active providers and pinned menuModels", () => {
    const desc = create(DescribeConfigResponseSchema, {
      provider: "gemini",
      activeProviders: ["gemini", "anthropic"],
      providers: [
        { name: "gemini", keySource: KeySource.KEYCHAIN },
        { name: "anthropic", keySource: KeySource.KEYCHAIN },
        { name: "openai", keySource: KeySource.KEYCHAIN },
      ],
      menuModels: [
        { provider: "gemini", models: ["gemini-3.8-flash", "gemini-4-carbon"] },
      ],
      models: { anthropic: "claude-sonnet-4-5" },
    });
    const catalog = catalogFrom({
      defaultProvider: "gemini",
      providers: [
        { provider: "gemini", ids: ["gemini-3.8-flash", "gemini-4-carbon", "gemini-other"] },
        { provider: "anthropic", ids: ["claude-sonnet-4-5", "claude-opus-4-6"] },
        { provider: "openai", ids: ["gpt-5", "gpt-5-mini"] },
      ],
    } as never);

    const groups = configuredTierModels(desc, catalog);
    expect(groups).toEqual([
      { provider: "gemini", models: ["gemini/gemini-3.8-flash", "gemini/gemini-4-carbon"] },
      { provider: "anthropic", models: ["anthropic/claude-sonnet-4-5", "anthropic/claude-opus-4-6"] },
    ]);
  });

  it("uses keyed providers and catalog when activeProviders is empty", () => {
    const desc = create(DescribeConfigResponseSchema, {
      provider: "gemini",
      providers: [
        { name: "gemini", keySource: KeySource.KEYCHAIN },
        { name: "openai", keySource: KeySource.NONE },
      ],
    });
    const catalog = catalogFrom({
      defaultProvider: "gemini",
      providers: [{ provider: "gemini", ids: ["gemini-3.8-flash"] }],
    } as never);

    expect(configuredTierModels(desc, catalog)).toEqual([
      { provider: "gemini", models: ["gemini/gemini-3.8-flash"] },
    ]);
  });
});

describe("TierSettingsView", () => {
  it("loads tiers, constrains model selectors, warns on unconfigured saved model, and saves updates", async () => {
    const calls: { key: string; value: string }[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          describeConfig: () => ({
            provider: "gemini",
            activeProviders: ["gemini"],
            providers: [{ name: "gemini", keySource: KeySource.KEYCHAIN }],
            menuModels: [{ provider: "gemini", models: ["gemini-3.8-flash", "gemini-4-carbon"] }],
            tiers: {
              enabled: false,
              lightweight: "gemini/gemini-3.8-flash",
              mid: "",
              frontier: "openai/gpt-5",
              escalate: true,
              escalateAfterFailures: 2,
              escalateBudgetPct: 60,
              edgeCompress: false,
              edgeCompressBytes: 16384,
              verifyDiff: false,
              dynamicEffort: true,
            },
          }),
          listModels: () => ({
            defaultProvider: "gemini",
            providers: [
              { provider: "gemini", ids: ["gemini-3.8-flash", "gemini-4-carbon", "gemini-unpinned"] },
              { provider: "openai", ids: ["gpt-5"] },
            ],
          }),
          setConfigValue: ({ key, value }) => {
            calls.push({ key, value });
            return { change: { path: "~/.blitz/.env.toml" } };
          },
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <TierSettingsView workspace="" />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() => {
      const light = host!.querySelector<HTMLSelectElement>('select[aria-label="Lightweight"]');
      expect(light?.querySelectorAll("option").length).toBeGreaterThan(2);
    });

    // Lightweight selector only contains Auto + pinned gemini models (no unpinned, no openai).
    const lightSel = host.querySelector<HTMLSelectElement>('select[aria-label="Lightweight"]')!;
    const lightOpts = [...lightSel.querySelectorAll("option")].map((o) => o.value);
    expect(lightOpts).toEqual(["", "gemini/gemini-3.8-flash", "gemini/gemini-4-carbon"]);

    // Frontier saved model (openai/gpt-5) is warned as unconfigured.
    expect(host.textContent).toContain("This model is not listed by your currently configured providers.");

    // Toggle master switch.
    const enableSwitch = host.querySelector<HTMLInputElement>('input[role="switch"][aria-label="Enable model tiering"]')!;
    act(() => enableSwitch.click());
    await vi.waitFor(() => expect(calls).toContainEqual({ key: "tiers.enabled", value: "true" }));

    // Select a configured model for Mid.
    const midSel = host.querySelector<HTMLSelectElement>('select[aria-label="Mid"]')!;
    act(() => {
      midSel.value = "gemini/gemini-4-carbon";
      midSel.dispatchEvent(new Event("change", { bubbles: true }));
    });
    await vi.waitFor(() => expect(calls).toContainEqual({ key: "tiers.mid", value: "gemini/gemini-4-carbon" }));

    // Invalid budget pct shows error and does not call setConfigValue.
    const budgetInput = host.querySelector<HTMLInputElement>('input[aria-label="Escalation budget threshold (%)"]')!;
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(budgetInput, "150");
      budgetInput.dispatchEvent(new Event("input", { bubbles: true }));
      budgetInput.dispatchEvent(new Event("change", { bubbles: true }));
    });
    act(() => {
      budgetInput.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
      budgetInput.dispatchEvent(new FocusEvent("blur"));
    });
    await vi.waitFor(() => expect(host!.textContent).toContain("Enter a percentage between 0 and 100."));
    expect(calls.some((c) => c.key === "tiers.escalate_budget_pct")).toBe(false);

    // Valid failures value saves on blur.
    const failInput = host.querySelector<HTMLInputElement>('input[aria-label="Escalate after failures"]')!;
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
      setter.call(failInput, "3");
      failInput.dispatchEvent(new Event("input", { bubbles: true }));
      failInput.dispatchEvent(new Event("change", { bubbles: true }));
    });
    act(() => {
      failInput.dispatchEvent(new FocusEvent("focusout", { bubbles: true }));
      failInput.dispatchEvent(new FocusEvent("blur"));
    });
    await vi.waitFor(() => expect(calls).toContainEqual({ key: "tiers.escalate_after_failures", value: "3" }));
  });

  it("shows a notice when no providers are configured", async () => {
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          describeConfig: () => ({
            providers: [{ name: "gemini", keySource: KeySource.NONE }],
            tiers: { enabled: false },
          }),
          listModels: () => ({ defaultProvider: "", providers: [] }),
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => {
      root!.render(
        <SnackbarProvider>
          <TierSettingsView workspace="" />
        </SnackbarProvider>,
      );
    });

    await vi.waitFor(() =>
      expect(host!.textContent).toContain("Configure at least one provider in Providers & keys to pick models for each tier."),
    );
    const lightSel = host.querySelector<HTMLSelectElement>('select[aria-label="Lightweight"]')!;
    expect(lightSel.disabled).toBe(true);
  });
});
