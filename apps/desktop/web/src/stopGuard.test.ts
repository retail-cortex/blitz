/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it, vi } from "vitest";

const listRunningWorkerRuns = vi.fn();
vi.mock("./api", () => ({ workers: { listRunningWorkerRuns: () => listRunningWorkerRuns() } }));

const { runningJobs } = await import("./stopGuard");

// Stopping the service stops the jobs' runs too, so the guard asks about
// them as it does about workflows' (N26 desktop-4#35).
describe("the jobs a stop would stop", () => {
  it.each([
    { name: "each job once", runs: [{ worker: "nightly" }, { worker: "deps" }, { worker: "nightly" }], want: ["nightly", "deps"] },
    { name: "none going", runs: [], want: [] },
  ])("$name", async ({ runs, want }) => {
    listRunningWorkerRuns.mockResolvedValueOnce({ runs });
    expect(await runningJobs()).toEqual(want);
  });
  it("none when the service can't say", async () => {
    listRunningWorkerRuns.mockRejectedValueOnce(new Error("unreachable"));
    expect(await runningJobs()).toEqual([]);
  });
});
