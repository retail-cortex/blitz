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
import { act, useState } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { toApiForm, type ApiForm } from "./apiForm";
import { t } from "./i18n";

vi.mock("./state", () => ({
  useAdvanced: () => false,
}));

vi.mock("./api", () => ({
  config: {
    describeConfig: async () => ({
      path: "/tmp/.env.toml",
      provider: "api",
      defaultModel: "",
      secretStore: "Keychain",
      providers: [],
      models: {},
      menuModels: [],
      activeProviders: [],
      api: undefined,
    }),
    getEnterprise: async () => ({ state: undefined }),
    getSignIn: async () => ({ statuses: [] }),
    listModels: async () => ({ providers: [], notSetUp: [] }),
  },
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let ApiProviderForm: typeof import("./ApiProviderForm").ApiProviderForm;
let ProviderSettings: typeof import("./ProviderSettings").ProviderSettings;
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
    "HTMLTextAreaElement",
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
  ({ ApiProviderForm } = await import("./ApiProviderForm"));
  ({ ProviderSettings } = await import("./ProviderSettings"));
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

function setInputValue(input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype, "value")?.set;
  setter?.call(input, value);
  input.dispatchEvent(new Event("input", { bubbles: true }));
}

describe("Custom API provider UI (DESK-13)", () => {
  it("labels the Custom API tab on ProviderSettings as Custom API", async () => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <ProviderSettings workspace="" />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 30));
    });
    const buttons = [...host.querySelectorAll("button")].map((b) => b.textContent?.trim());
    expect(buttons).toContain("Custom API");
    expect(buttons).not.toContain("Organization");
  });

  it("renders and updates the JSON path mapping fields when model listing is enabled", async () => {
    let latest: ApiForm = toApiForm();
    function Harness() {
      const [form, setForm] = useState<ApiForm>(() => toApiForm());
      latest = form;
      return <ApiProviderForm form={form} onChange={setForm} problems={[]} busy={false} onEnter={() => {}} advanced={false} />;
    }

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(<Harness />);
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    const valuesInput = host.querySelector<HTMLInputElement>(`input[placeholder="${t("desktop.keys.api.models_values_path_placeholder")}"]`);
    const idInput = host.querySelector<HTMLInputElement>(`input[placeholder="${t("desktop.keys.api.models_id_path_placeholder")}"]`);
    const displayInput = host.querySelector<HTMLInputElement>(`input[placeholder="${t("desktop.keys.api.models_display_name_path_placeholder")}"]`);
    expect(valuesInput).not.toBeNull();
    expect(idInput).not.toBeNull();
    expect(displayInput).not.toBeNull();

    await act(async () => {
      setInputValue(valuesInput!, "result.models");
      setInputValue(idInput!, "code");
      setInputValue(displayInput!, "label");
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    expect(latest.modelsValuesPath).toBe("result.models");
    expect(latest.modelsIdPath).toBe("code");
    expect(latest.modelsDisplayNamePath).toBe("label");

    // Turning off model listing hides the JSON path mapping fields.
    const listsSwitch = host.querySelector<HTMLElement>(`[role="switch"][aria-label="${t("desktop.keys.api.lists_models")}"]`);
    expect(listsSwitch).not.toBeNull();
    await act(async () => {
      listsSwitch!.click();
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(host.querySelector(`input[placeholder="${t("desktop.keys.api.models_values_path_placeholder")}"]`)).toBeNull();
  });
});
