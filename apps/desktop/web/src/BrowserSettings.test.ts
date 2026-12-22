/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { domainsText, parseDomains, validProfileName } from "./BrowserSettings";

describe("browser profile names", () => {
  it.each([
    ["work", true],
    ["client-a_2", true],
    ["Work", false],
    ["-x", false],
    ["a b", false],
    ["x".repeat(33), false],
  ])("%s", (name, want) => expect(validProfileName(name)).toBe(want));
});

describe("a profile's sites", () => {
  it("reads one a line or commas, tidied, each once", () => {
    expect(parseDomains(" Mail.Example.com\n*.example.com, docs.example.com\n\nmail.example.com ")).toEqual(["mail.example.com", "*.example.com", "docs.example.com"]);
    expect(parseDomains("")).toEqual([]);
  });
  it("shows them one a line", () => expect(domainsText(["a.example", "b.example"])).toBe("a.example\nb.example"));
});
