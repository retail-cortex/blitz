/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Proves SIFTU-04 and SIFTU-06: workspace-scoped useSiftRuns store tracks active/recent SIFT runs
// via ListSelfImproveRuns + WatchSelfImproveRun, supports stop/refresh, and fires completion and
// budget-cap alerts with one-click Review & Apply action.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SelfImproveCostSchema, SelfImproveEventSchema, SelfImproveNodeSchema, SelfImproveRunSchema } from "./gen/blitz/v1/workspace_pb";

const listRunsMock = vi.fn();
const watchRunMock = vi.fn();
const stopRunMock = vi.fn();
const startRunMock = vi.fn();

vi.mock("./api", () => ({
  workspaces: {
    listSelfImproveRuns: (...args: unknown[]) => listRunsMock(...args),
    watchSelfImproveRun: (...args: unknown[]) => watchRunMock(...args),
    stopSelfImprove: (...args: unknown[]) => stopRunMock(...args),
    startSelfImprove: (...args: unknown[]) => startRunMock(...args),
  },
}));

const { isSiftRunActive, onSiftRunEnded, refreshSiftRuns, resetSiftRunsForTest, siftEndedMessage, startSiftRun, stopSiftRun } = await import("./siftRuns");

afterEach(() => {
  resetSiftRunsForTest();
  vi.clearAllMocks();
});

function makeRun(overrides: Omit<MessageInitShape<typeof SelfImproveRunSchema>, "$typeName"> = {}) {
  return create(SelfImproveRunSchema, {
    runId: "si-100",
    workspace: "/ws",
    target: "skill:sql",
    mode: "harness",
    status: "running",
    active: true,
    background: true,
    nodes: [create(SelfImproveNodeSchema, { id: 0, parentId: -1, summary: "baseline" })],
    cost: create(SelfImproveCostSchema, { totalUsd: 1.25, maxCostUsd: 5.0 }),
    ...overrides,
  });
}

describe("useSiftRuns store & alerts (SIFTU-04, SIFTU-06)", () => {
  it("lists active runs, attaches WatchSelfImproveRun, and emits ended notifications on completion", async () => {
    const activeRun = makeRun({ runId: "si-live", status: "running", active: true });
    const completedRun = makeRun({
      runId: "si-live",
      status: "completed",
      active: false,
      progress: create(SelfImproveEventSchema, { phase: "completed", elapsedSeconds: 18 }),
    });
    listRunsMock.mockResolvedValue({ runs: [activeRun] });
    watchRunMock.mockImplementation(async function* () {
      yield { run: completedRun, done: true, event: completedRun.progress };
    });

    const ended: Array<{ ws: string; runId: string; status: string }> = [];
    const off = onSiftRunEnded((ws, run) => ended.push({ ws, runId: run.runId, status: run.status }));
    try {
      const runs = await refreshSiftRuns("/ws");
      expect(runs).toHaveLength(1);
      expect(isSiftRunActive(activeRun)).toBe(true);
      await vi.waitFor(() => expect(ended).toEqual([{ ws: "/ws", runId: "si-live", status: "completed" }]));
      expect(watchRunMock).toHaveBeenCalledWith({ workspace: "/ws", runId: "si-live" }, expect.anything());
    } finally {
      off();
    }
  });

  it("starts runs with background: true and stops them cleanly", async () => {
    const started = makeRun({ runId: "si-start", status: "running", active: true });
    const stopped = makeRun({ runId: "si-start", status: "stopped", active: false, stopReason: "stopped" });
    startRunMock.mockImplementation(async function* () {
      yield { run: started, done: true };
    });
    stopRunMock.mockResolvedValue({ run: stopped });

    const r = await startSiftRun({ workspace: "/ws", target: "skill:sql" });
    expect(r?.runId).toBe("si-start");
    expect(startRunMock).toHaveBeenCalledWith(expect.objectContaining({ workspace: "/ws", target: "skill:sql", background: true }));

    const ended: string[] = [];
    const off = onSiftRunEnded((_ws, run) => ended.push(run.status));
    try {
      const s = await stopSiftRun("/ws", "si-start");
      expect(s?.status).toBe("stopped");
      expect(ended).toEqual(["stopped"]);
    } finally {
      off();
    }
  });

  it.each([
    { status: "completed", stopReason: "", wantText: "completed", wantErr: false },
    { status: "budget_reached", stopReason: "budget_reached", wantText: "budget cap", wantErr: false },
    { status: "stopped", stopReason: "stopped", wantText: "stopped", wantErr: false },
    { status: "failed", stopReason: "error", wantText: "failed", wantErr: true },
  ])("formats terminal notification message for $status (SIFTU-06)", ({ status, stopReason, wantText, wantErr }) => {
    const msg = siftEndedMessage(makeRun({ status, stopReason, active: false }));
    expect(msg.text.toLowerCase()).toContain(wantText);
    expect(msg.error).toBe(wantErr);
  });
});
