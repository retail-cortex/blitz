// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Unit tests for @scratch: and @global-scratch: composer autocomplete
// (Implements: SCR-12).
import { describe, expect, it } from "vitest";
import { scratchOptions, wantsScratch, type ScratchMentionItem } from "./scratchMentions";

const wsScratches: ScratchMentionItem[] = [
  { name: "query.sql", scope: "workspace", sizeBytes: 120, languageId: "sql" },
  { name: "scratch.go", scope: "workspace", sizeBytes: 2048, languageId: "go" },
  { name: "buffer_1.txt", scope: "workspace", sizeBytes: 0, languageId: "plaintext" },
];

const globalScratches: ScratchMentionItem[] = [
  { name: "notes.md", scope: "global", sizeBytes: 512, languageId: "markdown" },
  { name: "scratch.json", scope: "global", sizeBytes: 6 * 1024 * 1024, languageId: "json" },
];

describe("scratchMentions (SCR-12)", () => {
  it.each([
    { query: "s", want: true },
    { query: "sc", want: true },
    { query: "scratch:", want: true },
    { query: "scratch:query", want: true },
    { query: "g", want: true },
    { query: "global-scratch:", want: true },
    { query: "global-scratch:notes", want: true },
    { query: "", want: false },
    { query: "db:shop", want: false },
    { query: "src/app.ts", want: false },
  ])("wantsScratch($query) === $want", ({ query, want }) => {
    expect(wantsScratch(query)).toBe(want);
  });

  it("offers workspace scratches for @scratch: prefix and filters by filename", () => {
    const all = scratchOptions("scratch:", wsScratches, globalScratches);
    expect(all.map((o) => o.mention)).toEqual(["scratch:query.sql", "scratch:scratch.go", "scratch:buffer_1.txt"]);
    expect(all[0]).toMatchObject({
      name: "query.sql",
      scope: "workspace",
      sizeBytes: 120,
    });
    expect(all[0].detail).toContain("sql");

    const filtered = scratchOptions("scratch:qu", wsScratches, globalScratches);
    expect(filtered.map((o) => o.mention)).toEqual(["scratch:query.sql"]);
  });

  it("offers global scratches for @global-scratch: prefix and preserves sizeBytes for >5 MB check", () => {
    const all = scratchOptions("global-scratch:", wsScratches, globalScratches);
    expect(all.map((o) => o.mention)).toEqual(["global-scratch:notes.md", "global-scratch:scratch.json"]);
    expect(all[1]).toMatchObject({
      name: "scratch.json",
      scope: "global",
      sizeBytes: 6 * 1024 * 1024,
    });

    const filtered = scratchOptions("global-scratch:no", wsScratches, globalScratches);
    expect(filtered.map((o) => o.mention)).toEqual(["global-scratch:notes.md"]);
  });

  it("returns empty list for unrelated queries", () => {
    expect(scratchOptions("db:shop", wsScratches, globalScratches)).toEqual([]);
  });
});
