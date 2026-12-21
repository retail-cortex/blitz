/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { EvalResultSchema, EvalRunSchema } from "../gen/blitz/v1/workspace_pb";
import { isEnded, liveAfter, type LiveRun } from "./evalFollow";

describe("following an eval run", () => {
  it("adds what each event says", () => {
    const first = create(EvalResultSchema, { case: "a", status: "pass" });
    const second = create(EvalResultSchema, { case: "b", status: "fail" });
    let l: LiveRun = { run: null, results: [], total: 2 };
    l = liveAfter(l, { case: "started", value: create(EvalRunSchema, { id: "r", status: "running", results: [first] }) });
    expect(l.run?.id).toBe("r");
    expect(l.results).toEqual([first]);
    l = liveAfter(l, { case: "result", value: second });
    expect(l.results).toEqual([first, second]);
    expect(isEnded(l.run?.status)).toBe(false);
    l = liveAfter(l, { case: "finished", value: create(EvalRunSchema, { id: "r", status: "failed", results: [first, second] }) });
    expect(isEnded(l.run?.status)).toBe(true);
    expect(l.total).toBe(2);
  });

  it.each([
    ["running", false],
    ["passed", true],
    ["failed", true],
    ["stopped", true],
    [undefined, false],
  ])("%s is an end: %s", (status, want) => {
    expect(isEnded(status)).toBe(want);
  });
});
