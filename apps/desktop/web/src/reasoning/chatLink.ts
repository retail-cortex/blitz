/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import type { Entry } from "../turns";

/**
 * The live call's reasoning for the graph's live card while a turn runs:
 * the open thought's text, "" while the model works without one, and
 * undefined when nothing runs (spec_066_reasoning RSN-12).
 */
export function liveThought(entries: Entry[], running: boolean): string | undefined {
  if (!running) return undefined;
  const last = entries[entries.length - 1];
  return last?.kind === "thought" && last.open ? last.text : "";
}

/** Scrolls the chat to its turn-th prompt (from 0) and marks it a moment; false when it isn't shown. */
export function showPrompt(scroller: HTMLElement | null, turn: number): boolean {
  const el = scroller?.querySelectorAll<HTMLElement>("[data-prompt]")[turn];
  if (!el) return false;
  el.scrollIntoView({ block: "start", behavior: "smooth" });
  el.classList.remove("is-pointed");
  void el.offsetWidth; // restarts the mark's animation
  el.classList.add("is-pointed");
  setTimeout(() => el.classList.remove("is-pointed"), 1600);
  return true;
}
