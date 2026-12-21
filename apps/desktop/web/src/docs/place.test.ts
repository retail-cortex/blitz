/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { firstPage, keepScroll, lastPlace, savePlace } from "./place";

// A stand-in for the window's storage.
function memory(): Storage {
  const m = new Map<string, string>();
  return { getItem: (k) => m.get(k) ?? null, setItem: (k, v) => void m.set(k, v), removeItem: (k) => void m.delete(k), clear: () => m.clear(), key: () => null, length: 0 } as Storage;
}

describe("where the guide was left", () => {
  it("is Tutorials the first time", () => {
    expect(lastPlace(memory())).toEqual({ page: firstPage });
    expect(firstPage).toBe("tutorials");
  });
  it("is the page and scroll last saved", () => {
    const s = memory();
    savePlace({ page: "guide/models", scroll: 412.6 }, s);
    expect(lastPlace(s)).toEqual({ page: "guide/models", scroll: 413 });
    savePlace({ page: "" }, s);
    expect(lastPlace(s)).toEqual({ page: "", scroll: undefined });
  });
  it("starts over on what it can't read, and without storage", () => {
    const s = memory();
    s.setItem("blitz.desktop.docs", "{not json");
    expect(lastPlace(s)).toEqual({ page: firstPage });
    s.setItem("blitz.desktop.docs", JSON.stringify({ page: 7 }));
    expect(lastPlace(s)).toEqual({ page: firstPage });
    expect(lastPlace(undefined)).toEqual({ page: firstPage });
    const refusing = { setItem: () => { throw new Error("quota"); } };
    expect(() => savePlace({ page: "guide" }, refusing)).not.toThrow();
    expect(lastPlace({ getItem: () => { throw new Error("denied"); } })).toEqual({ page: firstPage });
  });
});

describe("keepScroll", () => {
  it("keeps how far down the place left was, and nothing else", () => {
    const h = [{ page: "guide" }, { page: "guide/workers", anchor: "your-first-job" }];
    expect(keepScroll(h, 1, 420)).toEqual([{ page: "guide" }, { page: "guide/workers", anchor: "your-first-job", scroll: 420 }]);
    expect(h[1]).not.toHaveProperty("scroll");
  });
});
