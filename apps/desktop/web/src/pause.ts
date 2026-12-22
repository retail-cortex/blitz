/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Waiting between a stream's tries.

/**
 * Resolves after ms, or at once when signal aborts; the abort listener
 * goes either way, so a loop that waits again and again on one signal
 * doesn't gather them.
 */
export function pause(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise<void>((res) => {
    if (signal.aborted) return res();
    const done = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", done);
      res();
    };
    const timer = setTimeout(done, ms);
    signal.addEventListener("abort", done);
  });
}
