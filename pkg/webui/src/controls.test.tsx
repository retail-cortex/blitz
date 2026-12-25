/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { Window } from "happy-dom";
import { act, type ReactNode } from "react";
import type { Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import {
  Button,
  Chip,
  Dialog,
  Field,
  Icon,
  IconButton,
  Menu,
  MultiSelect,
  Segmented,
  SnackbarProvider,
  Switch,
  Tabs,
  ToolbarSearch,
  useSnackbar,
  type MenuEntry,
} from "./controls";
import { setTranslator } from "./i18n";
import * as webui from "./index";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

const domGlobals = [
  "window", "document", "navigator", "Node", "Element", "HTMLElement",
  "HTMLButtonElement", "HTMLInputElement", "Text", "DocumentFragment",
  "MutationObserver", "Event", "MouseEvent", "KeyboardEvent",
] as const;

let createRoot: typeof import("react-dom/client").createRoot;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  domGlobals.forEach((name) => vi.stubGlobal(name, w[name]));
  vi.stubGlobal("getComputedStyle", win.getComputedStyle.bind(win));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  setTranslator(
    (key) =>
      ({
        "desktop.close": "Close",
        "desktop.dismiss": "Dismiss",
        "desktop.filter": "Filter",
        "desktop.none_found": "None found",
        "desktop.search_hint": "Search",
        "desktop.keys.ctrl": "Ctrl",
      })[key] ?? key,
  );
  ({ createRoot } = await import("react-dom/client"));
});

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(async () => {
  await act(async () => {
    root?.unmount();
  });
  host?.remove();
  root = host = undefined;
});

async function mount(node: ReactNode): Promise<HTMLDivElement> {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => {
    root!.render(node);
  });
  return host;
}

describe("package exports", () => {
  it.each([
    "Icon", "Button", "IconButton", "Chip", "Segmented", "Tabs", "ToolbarSearch", "Field", "Switch",
    "Menu", "MultiSelect", "ContextMenu", "FloatingLayer", "Dialog", "SnackbarProvider", "useSnackbar",
    "useModal", "useDismiss", "useAnchoredMenu", "useKeptInWindow", "filterMenu", "menuPosition", "nudge", "snackTop",
  ] as const)("re-exports %s from @blitz/webui index", (name) => {
    expect(webui[name]).toBeDefined();
  });
});

describe("basic controls markup", () => {
  it("renders Button, IconButton, Chip, Segmented, Field, Switch and ToolbarSearch", () => {
    const html = renderToStaticMarkup(
      <div>
        <Icon path="M0 0" size="sm" spin />
        <Button variant="filled" icon="M1 1" danger small>
          Save
        </Button>
        <IconButton icon="M2 2" label="Edit" variant="tonal" selected />
        <Chip selected tone="warn">
          Beta
        </Chip>
        <Segmented value="a" options={[{ value: "a", label: "Alpha" }, { value: "b", label: "Beta" }]} onChange={() => {}} label="Mode" equal />
        <ToolbarSearch onClick={() => {}} />
        <Field label="Name" error="Required">
          {(id) => <input id={id} />}
        </Field>
        <Switch checked onChange={() => {}} label="Enabled" />
      </div>,
    );
    expect(html).toContain('class="btn filled has-icon danger small "');
    expect(html).toContain('aria-label="Edit"');
    expect(html).toContain('class="chip selected warn "');
    expect(html).toContain('role="radiogroup"');
    expect(html).toContain('aria-label="Search"');
    expect(html).toContain("Required");
    expect(html).toContain('role="switch"');
  });
});

describe("Tabs", () => {
  const tabs = [
    { value: "one", label: "One", count: 2 },
    { value: "two", label: "Two" },
    { value: "three", label: "Three" },
  ];

  it.each([
    { key: "ArrowRight", current: "one", want: "two" },
    { key: "ArrowLeft", current: "one", want: "three" },
    { key: "Home", current: "three", want: "one" },
    { key: "End", current: "one", want: "three" },
  ])("moves selection on $key", async ({ key, current, want }) => {
    const onChange = vi.fn();
    const el = await mount(<Tabs value={current} tabs={tabs} onChange={onChange} label="Sections" />);
    await act(async () => {
      el.querySelector('[role="tablist"]')!.dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true }));
    });
    expect(onChange).toHaveBeenCalledWith(want);
  });
});

describe("MultiSelect and Menu", () => {
  it("opens MultiSelect, toggles options, and keeps stale chosen entries selectable", async () => {
    const onChange = vi.fn();
    const el = await mount(
      <MultiSelect label="Tags" options={[{ value: "go", detail: "backend" }, { value: "ts", detail: "frontend" }]} chosen={["go", "legacy"]} onChange={onChange} none="None" />,
    );
    const trigger = el.querySelector<HTMLButtonElement>("button.multi-select-button")!;
    expect(trigger.textContent).toContain("go, legacy");
    await act(async () => {
      trigger.click();
    });
    const boxes = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitemcheckbox"]')];
    expect(boxes.map((b) => b.textContent)).toEqual(["gobackend", "tsfrontend", "legacy"]);
    await act(async () => {
      boxes[1].click();
    });
    expect(onChange).toHaveBeenCalledWith(["go", "legacy", "ts"]);
  });

  it("opens Menu with filter box and calls onSelect, and applies warn/danger tone classes", async () => {
    const onPick = vi.fn();
    const items: MenuEntry[] = [
      { heading: "Actions" },
      { label: "Alpha", tone: "warn", onSelect: onPick },
      "divider",
      { label: "Beta", tone: "danger", onSelect: vi.fn() },
    ];
    const el = await mount(<Menu items={items} searchAt={2} trigger={(props) => <button {...props}>Open</button>} />);
    await act(async () => {
      el.querySelector("button")!.click();
    });
    expect(document.body.querySelector("input.menu-filter")).not.toBeNull();
    const rendered = [...document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')];
    expect(rendered[0].className).toContain("is-warn");
    expect(rendered[1].className).toContain("is-danger");
    await act(async () => {
      rendered[0].click();
    });
    expect(onPick).toHaveBeenCalledTimes(1);
  });
});

describe("Dialog and SnackbarProvider", () => {
  it("closes Dialog on Escape and close button", async () => {
    const onClose = vi.fn();
    const el = await mount(
      <Dialog title="Confirm" onClose={onClose} closeButton footer={<Button onClick={onClose}>Done</Button>}>
        <p>Body</p>
      </Dialog>,
    );
    await act(async () => {
      document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    });
    expect(onClose).toHaveBeenCalledTimes(1);
    await act(async () => {
      el.querySelector<HTMLButtonElement>('button[aria-label="Close"]')!.click();
    });
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it("shows a snackbar and invokes its action", async () => {
    const run = vi.fn();
    function Trigger() {
      const snack = useSnackbar();
      return <Button onClick={() => snack("Saved", { action: { label: "Undo", run } })}>Notify</Button>;
    }
    const el = await mount(
      <SnackbarProvider>
        <Trigger />
      </SnackbarProvider>,
    );
    await act(async () => {
      el.querySelector("button")!.click();
    });
    expect(el.querySelector('[role="status"]')?.textContent).toContain("Saved");
    const undo = [...el.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent === "Undo")!;
    await act(async () => {
      undo.click();
    });
    expect(run).toHaveBeenCalledTimes(1);
    expect(el.querySelector('[role="status"]')).toBeNull();
  });
});
