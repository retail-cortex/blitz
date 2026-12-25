/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { ensureSyntaxTree, syntaxTree } from "@codemirror/language";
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
    ["defs.bzl", "Starlark"],
    ["build/rules.bzl", "Starlark"],
    ["DEFS.BZL", "Starlark"],
    ["script.star", "Starlark"],
    ["dir/script.STAR", "Starlark"],
    ["rules.bazel", "Starlark"],
    ["RULES.BAZEL", "Starlark"],
    ["BUILD", "Starlark"],
    ["pkg/engine/BUILD", "Starlark"],
    ["BUILD.bazel", "Starlark"],
    ["apps/desktop/web/BUILD.bazel", "Starlark"],
    ["WORKSPACE", "Starlark"],
    ["repo/WORKSPACE", "Starlark"],
    ["WORKSPACE.bazel", "Starlark"],
    ["MODULE.bazel", "Starlark"],
    ["REPO.bazel", "Starlark"],
    ["main.py", "Python"],
    ["README.md", "Markdown"],
    ["main.go", "Go"],
    ["MODULE.bazel.lock", null],
    ["build", null],
    ["workspace", null],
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
    ["starlark", "starlark", "Starlark"],
    ["bazel", "bazel", "Starlark"],
    ["bzl", "bzl", "Starlark"],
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

  it.each([
    "defs.bzl",
    "script.star",
    "rules.bazel",
    "BUILD",
    "BUILD.bazel",
    "WORKSPACE",
    "WORKSPACE.bazel",
    "MODULE.bazel",
    "REPO.bazel",
  ])("loads syntax highlighting support for Starlark file %s", async (file) => {
    const ext = await languageSupport(file);
    expect(ext).not.toEqual([]);
    const state = EditorState.create({
      doc: '# bazel rule\nload("@rules_go//go:def.bzl", "go_library")\n\ndef macro(name):\n    return name\n',
      extensions: [ext],
    });
    const nodes: string[] = [];
    const tree = ensureSyntaxTree(state, state.doc.length, 5000) ?? syntaxTree(state);
    tree.iterate({
      enter: (n) => {
        nodes.push(n.name);
      },
    });
    expect(nodes).toContain("Comment");
    expect(nodes).toContain("String");
    expect(nodes).toContain("FunctionDefinition");
  });
});
