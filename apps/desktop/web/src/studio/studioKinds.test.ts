/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { isStudioKind, studioEntriesShown, studioEntryOf, studioGroups, studioKindShown, type StudioKind } from "./StudioDrawer";

// Proves SIFTU-10: Studio left rail and menu include "sift" (Self-Improve) in advanced mode
// while remaining directly reachable from Overview, Status Bar pill, and completion alerts.
describe("Studio's entries", () => {
  it("groups the workspace, its resources and what runs (including Self-Improve), and what it follows and protects (SIFTU-10)", () => {
    expect(studioGroups).toEqual([["overview", "settings", "specs"], ["resources", "plugins", "workers", "workflows", "sift"], ["rules", "guardrails", "secrets"]]);
    expect(studioEntriesShown(true)).toEqual(studioGroups.flat());
    expect(studioEntriesShown(true)).toContain("sift");
    expect(studioEntriesShown(true)).toContain("plugins");
    expect(studioEntriesShown(false)).toEqual(["settings", "resources"]);
    expect(studioEntriesShown(false)).not.toContain("sift");
  });

  it.each([
    { asked: "resources" as StudioKind, advanced: true, want: "agents" },
    { asked: "resources" as StudioKind, advanced: false, want: "connectors" },
    { asked: "evals" as StudioKind, advanced: true, want: "evals" },
    { asked: "evals" as StudioKind, advanced: false, want: "settings" },
    { asked: "workers" as StudioKind, advanced: true, want: "workers" },
    { asked: "workers" as StudioKind, advanced: false, want: "settings" },
    { asked: "connectors" as StudioKind, advanced: false, want: "connectors" },
    { asked: "workflows" as StudioKind, advanced: false, want: "settings" },
    { asked: "secrets" as StudioKind, advanced: true, want: "secrets" },
    { asked: "secrets" as StudioKind, advanced: false, want: "settings" },
    { asked: "sift" as StudioKind, advanced: true, want: "sift" },
    { asked: "sift" as StudioKind, advanced: false, want: "sift" },
    { asked: "settings" as StudioKind, advanced: false, want: "settings" },
    { asked: "overview" as StudioKind, advanced: true, want: "overview" },
  ])("opens $asked as $want (advanced: $advanced)", ({ asked, advanced, want }) => {
    expect(studioKindShown(asked, advanced)).toBe(want);
  });

  it("shows Resources' tabs under Resources, and knows every kind including sift and secrets (SIFTU-10)", () => {
    for (const k of ["agents", "skills", "evals", "connectors"] as const) expect(studioEntryOf(k)).toBe("resources");
    expect(studioEntryOf("secrets")).toBe("secrets");
    expect(studioEntryOf("plugins")).toBe("plugins");
    expect(studioEntryOf("workers")).toBe("workers");
    expect(studioEntryOf("workflows")).toBe("workflows");
    expect(studioEntryOf("sift")).toBe("sift");
    expect(isStudioKind("settings")).toBe(true);
    expect(isStudioKind("sift")).toBe(true);
    expect(isStudioKind("browser")).toBe(false); // browser profiles are Settings' alone
    expect(isStudioKind("library")).toBe(false);
  });
});
