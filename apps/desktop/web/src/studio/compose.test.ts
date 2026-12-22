/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { ComposeSessionSchema, WorkflowFileSchema } from "../gen/blitz/v1/workspace_pb";
import { draftSteps, question } from "./compose";

describe("the composer", () => {
  it("knows the question it waits on, with its suggested answers", () => {
    const s = create(ComposeSessionSchema, { asking: true, turns: [{ role: "user", text: "a brief" }, { role: "composer", text: "Where are the notes?", options: ["notes.md"] }] });
    expect(question(s)).toEqual({ text: "Where are the notes?", options: ["notes.md"] });
    expect(question(create(ComposeSessionSchema, { asking: false, turns: s.turns }))).toBeUndefined();
    expect(question(undefined)).toBeUndefined();
  });

  it("lists a drafted workflow's steps in the order they run", () => {
    const wf = create(WorkflowFileSchema, {
      nodes: [
        { id: "save", type: "save_file", title: "Save it" },
        { id: "draft", type: "agent", title: "" },
        { id: "notes", type: "read_file", title: "Read the notes" },
        { id: "loose", type: "accumulate" },
      ],
      edges: [
        { from: "notes", to: "draft" },
        { from: "draft", to: "save" },
      ],
    });
    expect(draftSteps(wf).map((s) => s.title)).toEqual(["Read the notes", "loose", "draft", "Save it"]);
    expect(draftSteps(undefined)).toEqual([]);
  });
});
