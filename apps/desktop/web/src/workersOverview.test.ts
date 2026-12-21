/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { WorkerPolicySettingsSchema } from "./gen/blitz/v1/worker_pb";
import { limitFields, refreshLimitFields, toggleKind, workspaceFlag } from "./workersOverview";

describe("workspaceFlag", () => {
  const listed = [{ dir: "/w/shop" }, { dir: "/w/blog" }];
  it.each([
    ["one of the app's", { workspace: "/w/shop", missing: false }, "listed"],
    ["not one of the app's", { workspace: "/w/notes", missing: false }, "unlisted"],
    ["a gone folder, listed or not", { workspace: "/w/blog", missing: true }, "missing"],
  ] as const)("%s", (_, g, want) => {
    expect(workspaceFlag(g, listed)).toBe(want);
  });
});

describe("toggleKind", () => {
  it.each([
    ["turns one off", ["shell", "write", "web"], "write", "shell, web"],
    ["turns one on, in order", ["web", "shell"], "write", "shell, write, web"],
    ["the last one off: none", ["mcp"], "mcp", "none"],
    ["from none", [], "delete", "delete"],
    ["keeps a kind it doesn't list", ["shell", "browser"], "write", "shell, write, browser"],
  ])("%s", (_, allow, kind, want) => {
    expect(toggleKind(allow, kind)).toBe(want);
  });
});

describe("limitFields", () => {
  it("shows the numbers set, and nothing for those that aren't", () => {
    const p = create(WorkerPolicySettingsSchema, { maxConcurrent: 2, defaultMaxTurns: 50, maxCostUsd: 12.5, defaultTimeout: "30m" });
    expect(limitFields(p)).toEqual({ max_concurrent: "2", default_max_turns: "50", max_turns: "", default_max_cost_usd: "", max_cost_usd: "12.5", default_timeout: "30m", max_timeout: "" });
  });
});

describe("refreshLimitFields", () => {
  const saved = { max_concurrent: "2", default_max_turns: "", max_turns: "", default_max_cost_usd: "", max_cost_usd: "", default_timeout: "", max_timeout: "" };
  it.each([
    ["an equal policy keeps a value being typed", { ...saved, max_turns: "200" }, saved, { ...saved, max_turns: "200" }],
    ["a changed setting shows its new value", { ...saved, max_turns: "200" }, { ...saved, max_concurrent: "4" }, { ...saved, max_concurrent: "4", max_turns: "200" }],
    ["a changed setting being typed takes the saved one", { ...saved, max_concurrent: "9" }, { ...saved, max_concurrent: "4" }, { ...saved, max_concurrent: "4" }],
  ])("%s", (_, shown, after, want) => {
    expect(refreshLimitFields(shown, saved, after)).toEqual(want);
  });
});
