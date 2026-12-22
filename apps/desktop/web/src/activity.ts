/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useEffect } from "react";
import { markUsed } from "./desktop";

/** How often, at most, the page tells the host it's in use. */
export const USED_EVERY_MS = 10 * 60 * 1000;

/**
 * A function that marks use (mark), at most every USED_EVERY_MS and only
 * while the page is shown (hidden): the hook's logic, apart for tests.
 */
export function usedThrottle(now: () => number, hidden: () => boolean, mark: () => void) {
  let last = -Infinity;
  return () => {
    if (hidden() || now() - last < USED_EVERY_MS) return;
    last = now();
    mark();
  };
}

/**
 * Tells the host the window is in use when it opens and each time it comes
 * forward (focus, or shown again), at most every USED_EVERY_MS: the host
 * counts the install as active once a day (spec_054_active_installs AI-01).
 */
export function useCountUse() {
  useEffect(() => {
    const used = usedThrottle(Date.now, () => document.visibilityState === "hidden", markUsed);
    const shown = () => {
      if (document.visibilityState === "visible") used();
    };
    used();
    window.addEventListener("focus", used);
    document.addEventListener("visibilitychange", shown);
    return () => {
      window.removeEventListener("focus", used);
      document.removeEventListener("visibilitychange", shown);
    };
  }, []);
}
