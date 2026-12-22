/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The pinned composer: with prefs.composer "pinned", the shown workspace's
// composer (and its task list) renders into a bar across the window's foot,
// above the status bar, instead of under its conversation. The
// conversation still owns it (a portal), so drafts, steering, @ completion
// and attachments work the same in either place.
import { createContext } from "react";

/** The bar the pinned composer renders into; null when it's with the conversation. */
export const ComposerDock = createContext<HTMLElement | null>(null);

/** Asks the shown workspace's composer to take the keyboard (⌘L / Ctrl+L). */
export const focusComposerEvent = "blitz:focus-composer";

/** Whether a key press is the shortcut that focuses the composer. */
export function isFocusComposerKey(e: Pick<KeyboardEvent, "key" | "metaKey" | "ctrlKey" | "altKey" | "shiftKey">): boolean {
  return (e.metaKey || e.ctrlKey) && !e.altKey && !e.shiftKey && e.key.toLowerCase() === "l";
}

const interactiveComposerSelector = 'button, a, input, select, textarea, [role="option"], [role="button"], .attachment.clickable, .key-hint, .command-menu, .queued-prompts';

/**
 * Whether pressing on target inside `.composer` should move focus to its
 * textarea (empty padding, prompt mark, or non-interactive whitespace).
 */
export function shouldFocusComposerTarget(target: { closest?: (selector: string) => unknown } | null): boolean {
  if (!target || typeof target.closest !== "function") return false;
  return !target.closest(interactiveComposerSelector);
}
