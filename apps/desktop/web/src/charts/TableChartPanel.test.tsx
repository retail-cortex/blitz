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

vi.mock("../state", () => ({
  useApp: () => ({ theme: "light" }),
}));

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let TableChartPanel: typeof import("./TableChartPanel").TableChartPanel;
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
    "HTMLSelectElement",
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "Event",
    "MouseEvent",
    "CustomEvent",
    "sessionStorage",
  ]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ TableChartPanel } = await import("./TableChartPanel"));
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

function changeSelect(sel: HTMLSelectElement, value: string) {
  sel.value = value;
  sel.dispatchEvent(new Event("change", { bubbles: true }));
}

describe("TableChartPanel", () => {
  it("persists chart type and series/color selection across unmount and remount in session", async () => {
    const cols = [
      { name: "Department", kind: "text" },
      { name: "Budget", kind: "number" },
      { name: "On Track", kind: "text" },
    ];
    const rows = [
      { number: 1, cells: ["Eng", "420", "true"] },
      { number: 2, cells: ["Sales", "310", "false"] },
    ];

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <TableChartPanel columns={cols} rows={rows} totalRows={2} dir="/repo" path="budget.xlsx" sheet="Summary" />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const selects = [...host.querySelectorAll<HTMLSelectElement>("select.select")];
    // selects: [0]=type, [1]=x_axis, [2]=y_axis, [3]=aggregate, [4]=series/color
    await act(async () => {
      changeSelect(selects[0], "line");
      changeSelect(selects[4], "2");
      await new Promise<void>((r) => setTimeout(r, 20));
    });
    expect(selects[0].value).toBe("line");
    expect(selects[4].value).toBe("2");

    // Simulate switching away to Table tab (unmount) and back to Chart tab (remount).
    await act(async () => {
      root!.render(<div />);
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <TableChartPanel columns={cols} rows={rows} totalRows={2} dir="/repo" path="budget.xlsx" sheet="Summary" />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 20));
    });

    const restored = [...host.querySelectorAll<HTMLSelectElement>("select.select")];
    expect(restored[0].value).toBe("line");
    expect(restored[4].value).toBe("2");
  });
});
