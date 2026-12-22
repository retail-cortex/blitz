/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { mdiDocker, mdiFileCogOutline, mdiFileOutline, mdiLanguageGo, mdiLanguageR } from "@mdi/js";
import { describe, expect, it } from "vitest";
import { fileIcon } from "./icons";

describe("fileIcon", () => {
  it.each([
    ["analysis.R", mdiLanguageR],
    ["script.r", mdiLanguageR],
    ["report.Rmd", mdiLanguageR],
    ["report.rmd", mdiLanguageR],
    ["slides.qmd", mdiLanguageR],
    ["paper.Rnw", mdiLanguageR],
    ["project.Rproj", mdiLanguageR],
    [".Rprofile", mdiLanguageR],
    [".rprofile", mdiLanguageR],
    [".Renviron", mdiLanguageR],
    [".renviron", mdiLanguageR],
    ["manual.Rd", mdiLanguageR],
    ["main.go", mdiLanguageGo],
    ["Dockerfile", mdiDocker],
    ["Makefile", mdiFileCogOutline],
    ["BUILD.bazel", mdiFileCogOutline],
    ["unknown.xyz", mdiFileOutline],
    ["README", mdiFileOutline],
  ])("%s maps to expected icon", (name, expected) => {
    expect(fileIcon(name)).toBe(expected);
  });
});
