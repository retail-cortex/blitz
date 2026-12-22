/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { EditorState } from "@codemirror/state";
import { describe, expect, it } from "vitest";
import { languageOf, languageSupport, markdownCodeLanguage, normalizeFenceLang } from "./codemirror";

describe("languageOf", () => {
  it.each([
    ["analysis.R", "R"],
    ["script.r", "R"],
    [".Rprofile", "R"],
    ["project/.rprofile", "R"],
    ["report.Rmd", "Markdown"],
    ["report.rmd", "Markdown"],
    ["slides.qmd", "Markdown"],
    ["dir/slides.QMD", "Markdown"],
    ["project.Rproj", "YAML"],
    ["project.rproj", "YAML"],
    [".Renviron", "Shell"],
    ["project/.renviron", "Shell"],
    ["README.md", "Markdown"],
    ["main.go", "Go"],
    ["unknown.noextmatch", null],
  ])("%s resolves to %s", (path, expected) => {
    expect(languageOf(path)?.name ?? null).toBe(expected);
  });
});

describe("normalizeFenceLang and markdownCodeLanguage", () => {
  it.each([
    ["r", "r", "R"],
    ["{r}", "r", "R"],
    ["{R}", "R", "R"],
    ["{r, echo=FALSE}", "r", "R"],
    ["{r,echo=FALSE}", "r", "R"],
    ["{r,", "r", "R"],
    ["{r", "r", "R"],
    ["{r setup, include=FALSE}", "r", "R"],
    ["{python}", "python", "Python"],
    ["ts", "ts", "TypeScript"],
    ["go", "go", "Go"],
    ["", "", null],
    ["   ", "", null],
  ])("normalizes %j -> %j (%s)", (info, wantNorm, wantLang) => {
    expect(normalizeFenceLang(info)).toBe(wantNorm);
    expect(markdownCodeLanguage(info)?.name ?? null).toBe(wantLang);
  });
});

describe("languageSupport", () => {
  it("loads Markdown support with R chunk highlighting for .Rmd and .qmd files", async () => {
    for (const file of ["report.Rmd", "slides.qmd"]) {
      const ext = await languageSupport(file);
      expect(ext).not.toEqual([]);
      const state = EditorState.create({
        doc: "# Title\n\n```{r, echo=FALSE}\nx <- 1 + 2\n```\n",
        extensions: [ext],
      });
      expect(state.doc.lines).toBe(6);
    }
  });

  it("loads R, YAML, and Shell support for R project dotfiles and manifests", async () => {
    for (const file of [".Rprofile", "project.Rproj", ".Renviron"]) {
      const ext = await languageSupport(file);
      expect(ext).not.toEqual([]);
    }
    expect(await languageSupport("unknown.noextmatch")).toEqual([]);
  });
});
