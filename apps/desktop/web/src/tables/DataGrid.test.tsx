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

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let DataGrid: typeof import("./DataGrid").DataGrid;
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
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "Event",
    "MouseEvent",
    "KeyboardEvent",
    "CustomEvent",
  ]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ DataGrid } = await import("./DataGrid"));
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

describe("DataGrid", () => {
  it("renders columns, supports sorting, and emits inline cell edits", async () => {
    const onSortChange = vi.fn();
    const onEdit = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <DataGrid
            columns={[
              { name: "Region", kind: "text", distinct: 2 },
              { name: "Amount", kind: "number", min: 10, max: 30, mean: 20 },
            ]}
            rows={[
              { number: 1, cells: ["North", "10"] },
              { number: 2, cells: ["South", "30"] },
            ]}
            sort={null}
            onSortChange={onSortChange}
            editable
            onEdit={onEdit}
          />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    const headerBtn = [...host.querySelectorAll("button.table-head")].find((b) => b.textContent?.includes("Region"))!;
    await act(async () => {
      headerBtn.dispatchEvent(new MouseEvent("click", { bubbles: true }));
    });
    expect(onSortChange).toHaveBeenCalledWith({ column: 0, desc: false });

    const cell = [...host.querySelectorAll("td")].find((td) => td.textContent === "North")!;
    await act(async () => {
      cell.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    });
    const input = host.querySelector<HTMLInputElement>("input.cell-editor")!;
    expect(input.value).toBe("North");

    await act(async () => {
      setInputValue(input, "East");
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(input.value).toBe("East");
    await act(async () => {
      input.dispatchEvent(new win.KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }) as unknown as KeyboardEvent);
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(onEdit).toHaveBeenCalledWith([{ op: "update_cell", row: 1, col: 0, value: "East" }]);
  });

  it("renders column letters, Excel row offsets, Add row, and edits formulas via cell or formula bar", async () => {
    const onEdit = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <DataGrid
            columns={[
              { name: "Department", kind: "text" },
              { name: "Budget", kind: "number" },
              { name: "Double", kind: "number" },
            ]}
            rows={[
              { number: 1, cells: ["Eng", "100", "200"], formulas: ["", "", "=B2*2"] },
              { number: 2, cells: ["Sales", "50", "100"], formulas: ["", "", "=B3*2"] },
            ]}
            sort={null}
            showColumnLetters
            rowNumberOffset={1}
            editable
            onEdit={onEdit}
          />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    const letters = [...host.querySelectorAll(".table-col-letter")].map((el) => el.textContent);
    expect(letters).toEqual(["A", "B", "C"]);
    expect(host.querySelector("th.table-rownum")?.textContent).toBe("1");
    expect([...host.querySelectorAll("td.table-rownum")].map((td) => td.textContent)).toEqual(["2", "3"]);

    // Clicking Add row emits insert_row with blank cells.
    const addRowBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Add row"]')!;
    await act(async () => {
      addRowBtn.click();
    });
    expect(onEdit).toHaveBeenCalledWith([{ op: "insert_row", row: 0, values: ["", "", ""] }]);

    // Clicking a formula cell populates the formula bar with its coordinate & raw formula.
    const formulaCell = [...host.querySelectorAll("td")].find((td) => td.textContent === "200")!;
    await act(async () => {
      formulaCell.click();
    });
    expect(host.querySelector(".cell-ref-badge")?.textContent).toBe("C2");
    const formulaInput = host.querySelector<HTMLInputElement>("input.formula-input")!;
    expect(formulaInput.value).toBe("=B2*2");

    // Editing via the formula bar submits the new equation.
    await act(async () => {
      setInputValue(formulaInput, "=B2*3");
    });
    await act(async () => {
      formulaInput.dispatchEvent(new win.KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }) as unknown as KeyboardEvent);
      await new Promise<void>((r) => setTimeout(r, 10));
    });
    expect(onEdit).toHaveBeenCalledWith([{ op: "update_cell", row: 1, col: 2, value: "=B2*3" }]);

    // Double-clicking opens the inline cell editor with the formula, not the evaluated value.
    await act(async () => {
      formulaCell.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    });
    const inlineEditor = host.querySelector<HTMLInputElement>("input.cell-editor")!;
    expect(inlineEditor.value).toBe("=B2*2");
  });

  it("supports series fill-down handle, formula autocomplete, and cell formatting", async () => {
    const onEdit = vi.fn();
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);

    await act(async () => {
      root!.render(
        <SnackbarProvider>
          <DataGrid
            columns={[
              { name: "Dept", kind: "text" },
              { name: "Amount", kind: "number" },
              { name: "Total", kind: "number" },
            ]}
            rows={[
              { number: 1, cells: ["Eng", "100", "200"], formulas: ["", "", "=B2*2"], formats: ["", '{"num_fmt":"currency","bold":true}', ""] },
              { number: 2, cells: ["Sales", "50", ""], formulas: ["", "", ""] },
              { number: 3, cells: ["Ops", "25", ""], formulas: ["", "", ""] },
            ]}
            sort={null}
            showColumnLetters
            rowNumberOffset={1}
            supportsFormatting
            editable
            onEdit={onEdit}
          />
        </SnackbarProvider>,
      );
      await new Promise<void>((r) => setTimeout(r, 10));
    });

    // Formatted currency cell renders with "$" and bold style.
    const formattedCell = [...host.querySelectorAll("td")].find((td) => td.textContent?.includes("$100.00"))!;
    expect(formattedCell).toBeTruthy();
    expect(formattedCell.style.fontWeight).toBe("700");

    // Select C2 (=B2*2) and double-click the fill handle to fill down to C3 and C4 with incremented refs.
    const c2 = [...host.querySelectorAll("td")].find((td) => td.textContent === "200")!;
    await act(async () => {
      c2.click();
    });
    const handle = host.querySelector<HTMLElement>(".cell-fill-handle")!;
    expect(handle).toBeTruthy();
    await act(async () => {
      handle.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    });
    expect(onEdit).toHaveBeenCalledWith([
      { op: "update_cell", row: 2, col: 2, value: "=B3*2" },
      { op: "update_cell", row: 3, col: 2, value: "=B4*2" },
    ]);

    // Click Bold on the filled range [1, 2, 3].
    const boldBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Bold"]')!;
    await act(async () => {
      boldBtn.click();
    });
    expect(onEdit).toHaveBeenCalledWith([{ op: "format_cells", rows: [1, 2, 3], cols: [2], value: '{"bold":true}' }]);

    // Formula bar autocomplete on "=su" inserts "SUM(".
    const formulaInput = host.querySelector<HTMLInputElement>("input.formula-input")!;
    await act(async () => {
      formulaInput.focus();
      setInputValue(formulaInput, "=su");
    });
    expect(host.querySelector(".formula-suggest")).not.toBeNull();
    await act(async () => {
      formulaInput.dispatchEvent(new win.KeyboardEvent("keydown", { key: "Tab", bubbles: true, cancelable: true }) as unknown as KeyboardEvent);
    });
    expect(formulaInput.value).toBe("=SUM(");
  });
});
