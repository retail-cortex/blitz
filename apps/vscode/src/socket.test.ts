/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { expandHome, serviceSocket } from "./socket";

describe("serviceSocket", () => {
  it.each([
    ["the setting", "/run/b.sock", { BLITZ_SOCKET: "/env.sock" }, "/run/b.sock"],
    ["the environment", "", { BLITZ_SOCKET: "/env.sock" }, "/env.sock"],
    ["the default", " ", {}, "/home/me/.blitz/run/blitz.sock"],
    ["a setting under home", "~/s.sock", {}, "/home/me/s.sock"],
  ])("%s", (_, setting, env, want) => expect(serviceSocket(setting, env, "/home/me")).toBe(want));
  it("expands only a leading ~", () => {
    expect(expandHome("~", "/h")).toBe("/h");
    expect(expandHome("/a/~/b", "/h")).toBe("/a/~/b");
  });
});
