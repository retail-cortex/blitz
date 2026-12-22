/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { isFocusComposerKey, shouldFocusComposerTarget } from "./composerDock";

const key = (k: string, mods: Partial<Record<"metaKey" | "ctrlKey" | "altKey" | "shiftKey", boolean>> = {}) => ({ key: k, metaKey: false, ctrlKey: false, altKey: false, shiftKey: false, ...mods });

describe("the composer's shortcut", () => {
  it.each([
    ["⌘L", key("l", { metaKey: true }), true],
    ["Ctrl+L", key("l", { ctrlKey: true }), true],
    ["⌘L with caps lock", key("L", { metaKey: true }), true],
    ["L alone", key("l"), false],
    ["⌘⇧L", key("L", { metaKey: true, shiftKey: true }), false],
    ["⌥⌘L", key("l", { metaKey: true, altKey: true }), false],
    ["⌘K", key("k", { metaKey: true }), false],
  ])("%s", (_, e, want) => {
    expect(isFocusComposerKey(e)).toBe(want);
  });
});

describe("clicking inside the composer focuses the prompt input", () => {
  const target = (matched: string | null) => ({
    closest: (selector: string) => (matched && selector.includes(matched) ? {} : null),
  });

  it("focuses when clicking container padding, mark, or empty space", () => {
    expect(shouldFocusComposerTarget(target(null))).toBe(true);
    expect(shouldFocusComposerTarget(null)).toBe(false);
  });

  it.each(["button", "textarea", "input", "a", '[role="option"]', ".attachment.clickable", ".key-hint", ".command-menu"])(
    "leaves interactive %s clicks alone",
    (sel) => {
      expect(shouldFocusComposerTarget(target(sel))).toBe(false);
    },
  );
});
