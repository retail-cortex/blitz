/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { pause } from "./pause";

describe("pause", () => {
  afterEach(() => vi.restoreAllMocks());

  it.each([
    { name: "the time passing", abort: false },
    { name: "an abort", abort: true },
  ])("ends with $name and leaves no listener", async ({ abort }) => {
    const ctl = new AbortController();
    const add = vi.spyOn(ctl.signal, "addEventListener");
    const remove = vi.spyOn(ctl.signal, "removeEventListener");
    const waited = pause(abort ? 60_000 : 1, ctl.signal);
    if (abort) ctl.abort();
    await waited;
    expect(add).toHaveBeenCalledTimes(1);
    expect(remove).toHaveBeenCalledWith("abort", add.mock.calls[0][1]);
  });

  it("ends at once when already aborted", async () => {
    const ctl = new AbortController();
    ctl.abort();
    await expect(pause(60_000, ctl.signal)).resolves.toBeUndefined();
  });
});
