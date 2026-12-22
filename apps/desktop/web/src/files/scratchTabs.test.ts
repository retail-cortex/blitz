// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Unit tests for scratch tab paths, language catalog, and scratch context blocks
// (Implements: SCR-01, SCR-02, SCR-04, SCR-06, SCR-12, SCR-13).
import { describe, expect, it } from "vitest";
import { scratchBlock } from "../attachments";
import { ScratchScope } from "../gen/blitz/v1/scratch_pb";
import {
  extensionFromPath,
  filterScratchLanguages,
  isScratchPath,
  languageIdForExtension,
  parseScratchPath,
  replaceScratchExtension,
  scratchName,
  scratchPath,
  scratchRefFromPath,
} from "./scratchTabs";

describe("scratchTabs", () => {
  it.each([
    { scope: ScratchScope.WORKSPACE, name: "scratch.go", wantPath: "scratch:workspace:scratch.go", wantKind: "workspace" as const },
    { scope: ScratchScope.GLOBAL, name: "notes.md", wantPath: "scratch:global:notes.md", wantKind: "global" as const },
    { scope: "workspace" as const, name: "buffer_1.txt", wantPath: "scratch:workspace:buffer_1.txt", wantKind: "workspace" as const },
    { scope: "global" as const, name: "query.sql", wantPath: "scratch:global:query.sql", wantKind: "global" as const },
  ])("builds and parses synthetic scratch path for $wantPath (SCR-01, SCR-02)", ({ scope, name, wantPath, wantKind }) => {
    const p = scratchPath(scope, name);
    expect(p).toBe(wantPath);
    expect(isScratchPath(p)).toBe(true);
    expect(scratchName(p)).toBe(name);
    const parsed = parseScratchPath(p);
    expect(parsed).toEqual({
      scope: wantKind === "global" ? ScratchScope.GLOBAL : ScratchScope.WORKSPACE,
      kind: wantKind,
      name,
    });
  });

  it.each(["src/main.go", "web:w1", "scratch:workspace:", "scratch:global:", "scratch:other:a.txt", ""])(
    "rejects non-scratch path %s",
    (path) => {
      expect(parseScratchPath(path)).toBeNull();
    },
  );

  it("converts synthetic scratch paths to ScratchRef payloads", () => {
    expect(scratchRefFromPath("scratch:workspace:scratch.json", "/ws/shop")).toEqual({
      scope: ScratchScope.WORKSPACE,
      workspaceId: "/ws/shop",
      name: "scratch.json",
    });
    expect(scratchRefFromPath("scratch:global:notes.md", "/ws/shop")).toEqual({
      scope: ScratchScope.GLOBAL,
      workspaceId: "",
      name: "notes.md",
    });
    expect(scratchRefFromPath("src/app.ts", "/ws/shop")).toBeNull();
  });

  it.each([
    { path: "src/app.ts", want: "ts" },
    { path: "scratch:workspace:query.SQL", want: "sql" },
    { path: "scratch:global:README.md", want: "md" },
    { path: "Makefile", want: "" },
    { path: ".env", want: "" },
  ])("extracts extension from $path (SCR-04)", ({ path, want }) => {
    expect(extensionFromPath(path)).toBe(want);
  });

  it.each([
    { name: "scratch.json", ext: "yaml", want: "scratch.yaml" },
    { name: "scratch_1.go", ext: ".rs", want: "scratch_1.rs" },
    { name: "notes", ext: "md", want: "notes.md" },
    { name: "scratch.txt", ext: "", want: "scratch.txt" },
  ])("replaces extension on $name -> $want (SCR-06)", ({ name, ext, want }) => {
    expect(replaceScratchExtension(name, ext)).toBe(want);
  });

  it.each([
    { ext: "go", want: "go" },
    { ext: ".yml", want: "yaml" },
    { ext: "bash", want: "shell" },
    { ext: "unknownext", want: "plaintext" },
  ])("resolves language ID for $ext -> $want", ({ ext, want }) => {
    expect(languageIdForExtension(ext)).toBe(want);
  });

  it("filters language catalog and promotes defaultExt to top (SCR-01, SCR-04, SCR-06)", () => {
    const withDefault = filterScratchLanguages("", "sql");
    expect(withDefault[0].ext).toBe("sql");

    const byAlias = filterScratchLanguages("golang");
    expect(byAlias[0].ext).toBe("go");

    const byExt = filterScratchLanguages(".json");
    expect(byExt[0].ext).toBe("json");
  });

  it("builds scratchBlock with optional sandbox_read_only only for workspace scratches (SCR-12, SCR-13)", () => {
    expect(scratchBlock({ scope: "workspace", name: "query.sql", text: "SELECT 1;", sandboxReadOnly: false })).toEqual({
      kind: "scratch",
      url: "scratch:workspace:query.sql",
      title: "query.sql",
      html: "",
      text: "SELECT 1;",
    });
    expect(scratchBlock({ scope: "workspace", name: "query.sql", text: "SELECT 1;", sandboxReadOnly: true })).toEqual({
      kind: "scratch",
      url: "scratch:workspace:query.sql?sandbox_read_only=true",
      title: "query.sql",
      html: "",
      text: "SELECT 1;",
    });
    // SCR-13: Global scratches never request OS sandbox access even if flag is passed.
    expect(scratchBlock({ scope: "global", name: "notes.md", text: "hi", sandboxReadOnly: true })).toEqual({
      kind: "global_scratch",
      url: "scratch:global:notes.md",
      title: "notes.md",
      html: "",
      text: "hi",
    });
  });
});
