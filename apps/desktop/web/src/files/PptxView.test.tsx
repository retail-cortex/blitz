/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { Window } from "happy-dom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { PptxView } from "./PptxView";

const sampleDeck = JSON.stringify({
  Title: "Blitz Deck",
  Author: "Blitz Team",
  AspectRatio: "16:9",
  Theme: {
    name: "Blitz Dark",
    primary_color: "#A8C7FA",
    secondary_color: "#6DD58C",
    accent_color: "#7FCFFF",
    background_color: "#0B0E15",
    surface_color: "#161A23",
    text_color: "#E3E3E3",
    text_muted_color: "#A8B0BA",
    dark_mode: true,
  },
  Slides: [
    { Index: 1, Layout: "title", Title: "Blitz Deck", Subhead: "Slide **one** with `pptx`", SpeakerNotes: "Opening note" },
    {
      Index: 2,
      Layout: "split",
      Title: "Comparison",
      Columns: [
        { Header: "Left", Items: ["**Fast**: uses `conductor`"] },
        { Header: "Right", Items: ["**Deep**: uses `architect`"], ImageAlt: "Arch diagram", ImageData: "iVBORw0KGgo=", ImageExt: "png" },
      ],
    },
    { Index: 3, Layout: "metrics", Title: "KPIs", Metrics: [{ Value: "80%", Label: "Savings", Delta: "+80%", Positive: true }] },
  ],
});

const win = new Window({ url: "http://localhost/" });
let host: HTMLDivElement;
let root: Root;

beforeAll(() => {
  vi.stubGlobal("window", win);
  vi.stubGlobal("document", win.document);
  vi.stubGlobal("HTMLElement", win.HTMLElement);
  vi.stubGlobal("Node", win.Node);
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
});

afterAll(() => {
  vi.unstubAllGlobals();
});

beforeEach(() => {
  const el = win.document.createElement("div");
  win.document.body.appendChild(el);
  host = el as unknown as HTMLDivElement;
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

function clickButton(pattern: RegExp) {
  const btn = [...host.querySelectorAll("button")].find((b) => pattern.test(b.getAttribute("aria-label") || b.textContent || ""));
  expect(btn, `button matching ${pattern}`).toBeTruthy();
  act(() => btn!.click());
}

describe("PptxView", () => {
  it("renders title slide, inline code/bold, navigation, overview grid, and speaker notes", () => {
    const onOpenExternal = vi.fn();
    act(() => root.render(<PptxView json={sampleDeck} name="deck.pptx" onOpenExternal={onOpenExternal} />));

    expect(host.querySelector("h2")?.textContent).toBe("Blitz Deck");
    expect(host.querySelector("code.pptx-code")?.textContent).toBe("pptx");
    expect(host.querySelector("strong")?.textContent).toBe("one");
    expect(host.querySelector(".pptx-counter")?.textContent).toBe("1 / 3");

    clickButton(/Notes/i);
    expect(host.querySelector(".pptx-notes")?.textContent).toContain("Opening note");

    clickButton(/Next slide/i);
    expect(host.querySelector("h2")?.textContent).toBe("Comparison");
    expect(host.querySelector("code.pptx-code")?.textContent).toBe("conductor");
    expect(host.querySelector("img.pptx-img")?.getAttribute("src")).toBe("data:image/png;base64,iVBORw0KGgo=");
    expect(host.querySelector(".pptx-counter")?.textContent).toBe("2 / 3");

    clickButton(/Overview/i);
    clickButton(/KPIs/i);
    expect(host.querySelector(".pptx-metric-val")?.textContent).toBe("80%");
    expect(host.querySelector(".pptx-delta")?.textContent).toBe("+80%");

    clickButton(/Open in/i);
    expect(onOpenExternal).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["malformed JSON", "{not valid json"],
    ["empty slides", JSON.stringify({ Title: "Empty", Slides: [] })],
  ])("shows an error for %s", (_label, json) => {
    act(() => root.render(<PptxView json={json} name="bad.pptx" />));
    expect(host.querySelector(".error-text")?.textContent).toBeTruthy();
  });
});
