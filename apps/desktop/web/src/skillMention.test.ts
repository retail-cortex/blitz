/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { insertSkill, skillAt, skillOptions } from "./skillMention";

describe("\\skill completion", () => {
  it.each([
    ["\\rel", 4, { start: 0, end: 4, query: "rel" }],
    ["use \\", 5, { start: 4, end: 5, query: "" }],
    ["(\\notes", 7, { start: 1, end: 7, query: "notes" }],
    ["C:\\notes", 8, null],
    ["\\notes and more", 15, null],
    ["\\Notes", 6, null],
  ])("the token in %j at %i", (text, caret, want) => {
    expect(skillAt(text, caret)).toEqual(want);
  });

  it("offers names starting with it first, then those containing it", () => {
    const skills = [
      { name: "release-notes", description: "Write release notes" },
      { name: "notes", description: "Take notes" },
      { name: "pdf", description: "Read PDFs" },
    ];
    expect(skillOptions("no", skills).map((s) => s.name)).toEqual(["notes", "release-notes"]);
    expect(skillOptions("pdfs", skills).map((s) => s.name)).toEqual(["pdf"]);
    expect(skillOptions("", skills)).toHaveLength(3);
  });

  it("puts the name in, with a space unless one follows", () => {
    expect(insertSkill("use \\rel now", { start: 4, end: 8, query: "rel" }, "release-notes")).toEqual({ text: "use \\release-notes now", caret: 18 });
    expect(insertSkill("\\re", { start: 0, end: 3, query: "re" }, "release-notes")).toEqual({ text: "\\release-notes ", caret: 15 });
  });
});
