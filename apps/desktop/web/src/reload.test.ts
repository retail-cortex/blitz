/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { reloadSummary } from "./reload";

describe("reloadSummary", () => {
  it.each([
    [2, 1, 4, "Reloaded 2 agents, 1 skill and 4 instruction files and rules."],
    [1, 0, 1, "Reloaded 1 agent, 0 skills and 1 instruction file or rule."],
  ])("%d agents, %d skills, %d files", (agents, skills, files, want) => {
    expect(reloadSummary({ agents, skills, files: Array(files).fill("AGENTS.md") })).toBe(want);
  });
});
