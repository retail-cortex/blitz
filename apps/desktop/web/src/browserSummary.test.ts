/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { anonymousProfile, browserSummary } from "./WorkspaceSettingsForm";

describe("what a workspace browses with (BP-03e)", () => {
  it.each([
    { name: "a profile chosen", b: { names: ["work", "home"], current: "home" }, want: "home" },
    { name: "Anonymous", b: { names: ["work"], current: anonymousProfile }, want: "Anonymous (signed out)" },
    { name: "none chosen, one profile: the default", b: { names: ["work"], current: "" }, want: "Default: work, your only profile" },
    { name: "none chosen, two profiles", b: { names: ["work", "home"], current: "" }, want: "None chosen: the agents ask to use the profile for a site" },
  ])("$name", ({ b, want }) => expect(browserSummary(b)).toBe(want));
});
