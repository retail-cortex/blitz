/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { join } from "node:path";
import { inWorkspace, selectionText } from "./compose";

describe("inWorkspace", () => {
  const dir = join("/w", "a");
  it.each([
    ["a file in it", join(dir, "src", "x.go"), join("src", "x.go")],
    ["a file of another folder", join("/w", "b", "src", "x.go"), undefined],
    ["a folder beside it with its name as a prefix", join("/w", "ab", "x.go"), undefined],
    ["the folder itself", dir, undefined],
    ["a name starting with two dots", join(dir, "..x"), "..x"],
  ])("%s", (_name, file, want) => expect(inWorkspace(dir, file)).toBe(want));
});

describe("selectionText", () => {
  it("says where the code is from, fenced with its language", () => {
    expect(selectionText("pkg/a.go", 3, 5, "go", "func A() {\n}\n")).toBe("`pkg/a.go` lines 3–5:\n```go\nfunc A() {\n}\n```");
  });
  it("names a single line", () => {
    expect(selectionText("a.ts", 7, 7, "typescript", "x()")).toBe("`a.ts` line 7:\n```typescript\nx()\n```");
  });
  it("fences code that holds a fence with a longer one", () => {
    expect(selectionText("README.md", 1, 3, "markdown", "```sh\nls\n```")).toContain("````markdown\n```sh");
  });
});
