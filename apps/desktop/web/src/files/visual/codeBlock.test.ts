/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { fenceFile, OnePicker, servedExtension } from "./codeBlock";

describe("a code block's language", () => {
  it.each([
    ["go", "x.go", ".go"],
    ["TypeScript", "x.ts", ".ts"],
    ["tsx", "x.tsx", ".tsx"],
    ["javascript", "x.js", ".js"],
    ["jsx {title=a}", "x.jsx", ".jsx"],
    ["py", "x.py", ".py"],
    ["python", "x.py", ".py"],
    ["starlark", "x.bzl", ""],
    ["bazel", "x.bazel", ""],
    ["bzl", "x.bzl", ""],
    ["rust", "x.rs", ""], // rust-analyzer needs a crate
    ["r", "x.r", ".r"],
    ["{r}", "x.r", ".r"],
    ["{r, echo=FALSE}", "x.r", ".r"],
    ["{R setup, include=FALSE}", "x.r", ".r"],
    ["mermaid", "x.mermaid", ""],
    ["", "x.txt", ""],
    [null, "x.txt", ""],
  ])("%s is %s, served as %j", (lang, file, ext) => {
    expect(fenceFile(lang)).toBe(file);
    expect(servedExtension(lang)).toBe(ext);
  });
});

describe("the language picker", () => {
  it.each([
    { name: "its own view's end closes it", ender: "a", closed: ["a"] },
    { name: "another view's end leaves it open", ender: "b", closed: [] },
  ])("$name", ({ ender, closed }) => {
    const p = new OnePicker();
    const got: string[] = [];
    p.show("a", () => got.push("a"));
    p.closeFor(ender);
    expect(got).toEqual(closed);
  });
  it("opens one at a time, and forgets one that closed itself", () => {
    const p = new OnePicker();
    const got: string[] = [];
    const a = () => got.push("a");
    p.show("a", a);
    p.show("b", () => got.push("b"));
    expect(got).toEqual(["a"]);
    p.closed(a); // not the open one: b stays
    p.closeAny();
    expect(got).toEqual(["a", "b"]);
  });
});
