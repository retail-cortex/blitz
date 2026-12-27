/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: PIDX-14
import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { SearchSettingsSchema, SearchStatusSchema, WorkspaceService } from "./gen/blitz/v1/workspace_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let setTransport: typeof import("./api").setTransport;
let AppStateProvider: typeof import("./state").AppStateProvider;
let SearchSettings: typeof import("./SearchSettings").SearchSettings;
let SearchDialog: typeof import("./SearchDialog").SearchDialog;
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;

beforeAll(async () => {
  (globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const w = win as unknown as Record<string, unknown>;
  for (const name of [
    "window",
    "document",
    "navigator",
    "localStorage",
    "Node",
    "Element",
    "HTMLElement",
    "HTMLButtonElement",
    "HTMLInputElement",
    "HTMLProgressElement",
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
    vi.stubGlobal(name, w[name]);
  }
  ({ setTransport } = await import("./api"));
  ({ AppStateProvider } = await import("./state"));
  ({ SearchSettings } = await import("./SearchSettings"));
  ({ SearchDialog } = await import("./SearchDialog"));
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
});

afterAll(() => vi.unstubAllGlobals());

let host: HTMLDivElement | null = null;
let root: Root | null = null;

afterEach(async () => {
  if (root) {
    await act(async () => root!.unmount());
    root = null;
  }
  host?.remove();
  host = null;
  document.body.innerHTML = "";
});

describe("SearchSettings & SearchDialog indexing phase progress (PIDX-14)", () => {
  it("renders non-blocking indexing phase and progress bar in SearchSettings", async () => {
    const status = create(SearchStatusSchema, {
      enabled: true,
      scanning: true,
      phase: "embedding",
      progressDone: 18,
      progressTotal: 50,
      settings: create(SearchSettingsSchema, { enabled: true, sources: ["files", "documents"] }),
    });
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <SearchSettings workspace="/ws" status={status} onChanged={vi.fn()} />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(host.textContent).toContain("Indexing (embedding: 18/50)…");
    const bar = host.querySelector<HTMLProgressElement>("progress");
    expect(bar).not.toBeNull();
    expect(bar?.value).toBe(18);
    expect(bar?.max).toBe(50);
  });

  it("renders non-blocking indexing phase and progress bar in SearchDialog footer", async () => {
    const status = create(SearchStatusSchema, {
      enabled: true,
      scanning: true,
      phase: "scanning",
      progressDone: 7,
      progressTotal: 20,
      settings: create(SearchSettingsSchema, { enabled: true, sources: ["files", "documents"] }),
    });
    setTransport(
      createRouterTransport(({ service }) => {
        service(WorkspaceService, {
          getSearchStatus: () => ({ status }),
          searchWorkspace: () => ({ hits: [], sources: ["files"] }),
        });
      }),
    );

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <AppStateProvider>
          <SnackbarProvider>
            <SearchDialog dir="/ws" onClose={vi.fn()} />
          </SnackbarProvider>
        </AppStateProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 30));
    });

    expect(host.textContent).toContain("Indexing (scanning: 7/20)…");
    const bar = host.querySelector<HTMLProgressElement>("progress");
    expect(bar).not.toBeNull();
    expect(bar?.value).toBe(7);
    expect(bar?.max).toBe(20);
    // Input remains non-blocking while indexing is active.
    const input = host.querySelector<HTMLInputElement>("input");
    expect(input?.disabled).toBe(false);
  });
});
