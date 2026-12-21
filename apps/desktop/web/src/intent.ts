/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// What the top bar's menus ask a view to do with one of its items.

/**
 * Add an item, show, edit or remove one (asking first), or for a worker
 * run or disable it, by its id: an agent's file path, a worker's name. n
 * tells requests apart, so the same one asked twice is done twice.
 */
export interface ItemIntent {
  kind: "new" | "show" | "edit" | "delete" | "run" | "disable";
  id: string;
  n: number;
}

let counter = 0;

/** A new request to a view. */
export function intent(kind: ItemIntent["kind"], id = ""): ItemIntent {
  return { kind, id, n: ++counter };
}
