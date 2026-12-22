/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { canCommit, statusKey, subject } from "./commit";

describe("statusKey", () => {
  it.each([
    ["A", "desktop.commit.status.added"],
    ["M", "desktop.commit.status.modified"],
    ["D", "desktop.commit.status.deleted"],
    ["R", "desktop.commit.status.renamed"],
    ["T", "desktop.commit.status.type"],
    ["U", "desktop.commit.status.modified"],
  ])("%s", (letter, key) => {
    expect(statusKey(letter)).toBe(key);
  });
});

describe("subject", () => {
  it.each([
    ["Fix it\n\nBecause.", "Fix it"],
    ["  \nFix it  ", "Fix it"],
    ["", ""],
  ])("%j", (message, want) => {
    expect(subject(message)).toBe(want);
  });
});

describe("canCommit", () => {
  it.each([
    [{ files: 1, message: "Fix it", busy: false }, true],
    [{ files: 0, message: "Fix it", busy: false }, false],
    [{ files: 1, message: "  ", busy: false }, false],
    [{ files: 1, message: "Fix it", busy: true }, false],
  ])("%j", (s, want) => {
    expect(canCommit(s)).toBe(want);
  });
});
