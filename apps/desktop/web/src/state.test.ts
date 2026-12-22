/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { nextActivity } from "./state";

describe("workspaces' activity", () => {
  const all = { "/w/shop": { running: true, waiting: false } };
  it.each([
    { name: "a new workspace's is added", dir: "/w/notes", a: { running: false, waiting: true }, want: { ...all, "/w/notes": { running: false, waiting: true } }, same: false },
    { name: "the same again changes nothing", dir: "/w/shop", a: { running: true, waiting: false }, want: all, same: true },
    { name: "a change replaces it", dir: "/w/shop", a: { running: false, waiting: false }, want: { "/w/shop": { running: false, waiting: false } }, same: false },
    { name: "a closed workspace's goes", dir: "/w/shop", a: null, want: {}, same: false },
    { name: "forgetting one not there changes nothing", dir: "/w/notes", a: null, want: all, same: true },
  ])("$name", ({ dir, a, want, same }) => {
    const next = nextActivity(all, dir, a);
    expect(next).toEqual(want);
    expect(next === all).toBe(same);
  });
});
