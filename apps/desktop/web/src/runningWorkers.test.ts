/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";
import { RunStatus, WorkerRunSchema } from "./gen/blitz/v1/worker_pb";
import { runDetail } from "./runningWorkers";

const run = (id: string, workspace: string, worker: string, started = true) =>
  create(WorkerRunSchema, { id, workspace, worker, status: RunStatus.RUNNING, started: started ? timestampFromDate(new Date(2026, 9, 16, 14, 5)) : undefined });

describe("runDetail", () => {
  const name = (d: string) => d.split("/").pop()!;
  it.each([
    ["this workspace's: since when", run("1", "/w/here", "nightly"), "/w/here", /^since /],
    ["another workspace's: its name first", run("2", "/w/notes", "news"), "/w/here", /^notes · since /],
    ["every workspace's (no dir): its name", run("3", "/w/here", "nightly"), "", /^here · since /],
    ["not started yet: the workspace only", run("4", "/w/notes", "news", false), "/w/here", /^notes$/],
  ])("%s", (_, r, dir, want) => {
    expect(runDetail(r, dir, name)).toMatch(want);
  });
});
