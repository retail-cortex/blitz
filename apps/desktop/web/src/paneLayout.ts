/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Pure horizontal frame-order layout helpers for the three top-level workspace
// frames ("files", "content", "chat") (Implements: DESK-14).

/** A top-level horizontal workspace frame identifier (Implements: DESK-14). */
export type PaneId = "files" | "content" | "chat";

/** A left-to-right horizontal ordering of all three workspace frames (Implements: DESK-14). */
export type PaneOrder = readonly [PaneId, PaneId, PaneId];

/** The default left-to-right workspace frame order: Files, Content, Chat (Implements: DESK-14). */
export const DEFAULT_PANE_ORDER: PaneOrder = ["files", "content", "chat"] as const;

const VALID_PANES: ReadonlySet<string> = new Set<PaneId>(DEFAULT_PANE_ORDER);

/**
 * Normalizes an untrusted value into a valid 3-pane permutation, falling back
 * to a fresh copy of DEFAULT_PANE_ORDER when malformed (Implements: DESK-14).
 */
export function normalizePaneOrder(raw: unknown): PaneOrder {
  if (!Array.isArray(raw) || raw.length !== DEFAULT_PANE_ORDER.length) {
    return [...DEFAULT_PANE_ORDER] as PaneOrder;
  }
  const seen = new Set<string>();
  for (const item of raw) {
    if (typeof item !== "string" || !VALID_PANES.has(item) || seen.has(item)) {
      return [...DEFAULT_PANE_ORDER] as PaneOrder;
    }
    seen.add(item);
  }
  return [raw[0] as PaneId, raw[1] as PaneId, raw[2] as PaneId];
}

/**
 * Moves the frame at index `from` to index `to`, returning a new PaneOrder.
 * Out-of-bounds or no-op moves return the existing order (Implements: DESK-14).
 */
export function movePane(order: PaneOrder, from: number, to: number): PaneOrder {
  if (!Number.isInteger(from) || !Number.isInteger(to)) return order;
  if (from < 0 || from >= order.length || to < 0 || to >= order.length || from === to) {
    return order;
  }
  const next: PaneId[] = [...order];
  const [moved] = next.splice(from, 1);
  next.splice(to, 0, moved);
  return [next[0], next[1], next[2]];
}

/** Reports whether the given order matches DEFAULT_PANE_ORDER (Implements: DESK-14). */
export function isDefaultPaneOrder(order: PaneOrder): boolean {
  return order[0] === DEFAULT_PANE_ORDER[0] && order[1] === DEFAULT_PANE_ORDER[1] && order[2] === DEFAULT_PANE_ORDER[2];
}

/**
 * Returns which edge ("left" or "right") a fixed-width pane's resize handle
 * sits on relative to the flexible pane in the horizontal order (Implements: DESK-14).
 */
export function resizeEdgeFor(order: PaneOrder, pane: PaneId, flexPane: PaneId): "left" | "right" {
  return order.indexOf(pane) < order.indexOf(flexPane) ? "right" : "left";
}

/** Reports whether the Files frame is the leftmost horizontal frame (Implements: DESK-14). */
export function filesLeading(order: PaneOrder): boolean {
  return order[0] === "files";
}
