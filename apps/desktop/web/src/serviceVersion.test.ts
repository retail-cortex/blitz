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

import { describe, expect, it } from "vitest";
import { formatRemoteStatus, shownVersion, staleReason, waitForService, withTimeout } from "./serviceVersion";

describe("staleReason", () => {
  const info = { version: "1.4.0", executable: "/usr/lib/blitz-desktop/blitzd", pid: 42 };
  it("accepts the service the app expects", () => {
    expect(staleReason("1.4.0", info, true)).toBe("");
    expect(staleReason("dev", { ...info, version: "dev" }, true)).toBe("");
  });
  it("flags a service too old to describe itself", () => {
    expect(staleReason("1.4.0", undefined, true)).toBe("old");
  });
  it("flags a service whose program is gone, before its version", () => {
    expect(staleReason("1.4.0", info, false)).toBe("missing");
    expect(staleReason("1.5.0", info, false)).toBe("missing");
  });
  it("flags a service whose program was replaced since it started, even at the same version", () => {
    expect(staleReason("dev", { ...info, version: "dev", replaced: true }, true)).toBe("missing");
    expect(staleReason("1.4.0", { ...info, replaced: true }, true)).toBe("missing");
  });
  it("flags another version", () => {
    expect(staleReason("1.5.0", info, true)).toBe("mismatch");
    expect(staleReason("dev", info, true)).toBe("mismatch");
  });
});

describe("waitForService", () => {
  const noSleep = () => Promise.resolve();
  it("waits for a service that starts late", async () => {
    let calls = 0;
    const status = async () => ({ running: ++calls >= 4 });
    const got = await waitForService(status, true, 15_000, 300, noSleep);
    expect(got).toEqual({ status: { running: true }, settled: true });
    expect(calls).toBe(4);
  });
  it("waits for a service to stop", async () => {
    let calls = 0;
    const got = await waitForService(async () => ({ running: ++calls < 3 }), false, 15_000, 300, noSleep);
    expect(got.settled).toBe(true);
    expect(calls).toBe(3);
  });
  it("gives up after the timeout, with the last status", async () => {
    let calls = 0;
    const got = await waitForService(async () => (calls++, { running: false }), true, 1_000, 300, noSleep);
    expect(got).toEqual({ status: { running: false }, settled: false });
    expect(calls).toBe(5); // at 0, 300, 600, 900 and 1200 ms
  });
});

describe("withTimeout", () => {
  it("passes an answer through", async () => {
    await expect(withTimeout(Promise.resolve(7), 1_000)).resolves.toBe(7);
  });
  it("rejects a call that doesn't answer", async () => {
    await expect(withTimeout(new Promise(() => {}), 10)).rejects.toThrow("no answer");
  });
});

describe("shownVersion", () => {
  // Releases are vN.N.N where people read them, as the tags and docs write
  // them; the stamped version (compared with the service's) has no "v".
  it("adds the v to a release", () => {
    expect(shownVersion("0.6.2")).toBe("v0.6.2");
    expect(shownVersion("0.7.0-rc.1")).toBe("v0.7.0-rc.1");
    expect(shownVersion("0.6.2-3-gabc1234")).toBe("v0.6.2-3-gabc1234");
  });
  it("leaves anything else as it is", () => {
    for (const v of ["dev", "abc1234-dirty.5f3e2a1", "?", ""]) expect(shownVersion(v)).toBe(v);
  });
});

// REM-03: Desktop Studio remote bridge status indicator formatting.
describe("formatRemoteStatus", () => {
  it.each([
    { state: "offline" as const, detail: "network offline", wantKey: "desktop.status.remote.offline", wantWarn: true },
    { state: "reconnecting" as const, detail: "dial timeout", wantKey: "desktop.status.remote.reconnecting", wantWarn: true },
    { state: "stopped" as const, detail: "http 401", wantKey: "desktop.status.remote.stopped", wantWarn: true },
    { state: "connecting" as const, detail: "", wantKey: "desktop.status.remote.connecting", wantWarn: false },
    { state: "connected" as const, detail: "", wantKey: "desktop.status.remote.connected", wantWarn: false },
  ])("formats $state state", ({ state, detail, wantKey, wantWarn }) => {
    expect(formatRemoteStatus({ state, detail })).toEqual({
      state,
      key: wantKey,
      warn: wantWarn,
      detail,
    });
  });

  it("returns undefined when disabled or unknown", () => {
    expect(formatRemoteStatus(undefined)).toBeUndefined();
    expect(formatRemoteStatus({ state: "" })).toBeUndefined();
  });
});
