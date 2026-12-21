/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Where the user guide was left (DSK-103): its page and how far down, so
// Help › User guide opens there again; Tutorials the first time. Kept in
// this window's storage, a convenience: without it (a private window,
// storage cleared or refused) the guide opens on Tutorials.

/** A place in the docs: a page by its site path, and the scroll in it. */
export interface DocsPlace {
  page: string;
  scroll?: number;
}

/** Where the guide opens the first time. */
export const firstPage = "tutorials";

const key = "blitz.desktop.docs";

/** Where the guide was left, or Tutorials. */
export function lastPlace(storage: Pick<Storage, "getItem"> | undefined = globalThis.localStorage): DocsPlace {
  try {
    const v = JSON.parse(storage?.getItem(key) ?? "null") as Partial<DocsPlace> | null;
    if (v && typeof v.page === "string") return { page: v.page, scroll: typeof v.scroll === "number" && v.scroll > 0 ? v.scroll : undefined };
  } catch {
    // unreadable: start over
  }
  return { page: firstPage };
}

/** Remembers where the guide is. */
export function savePlace(place: DocsPlace, storage: Pick<Storage, "setItem"> | undefined = globalThis.localStorage) {
  try {
    storage?.setItem(key, JSON.stringify({ page: place.page, scroll: Math.round(place.scroll ?? 0) }));
  } catch {
    // storage refused: the guide starts on Tutorials next time
  }
}

/** A place in the guide's history: a page, the heading asked for, and how far down it was left. */
export type Place = { page: string; anchor?: string; scroll?: number };

/** The history with how far down its place at index was left (when leaving it, for back and forward). */
export function keepScroll(history: Place[], index: number, scroll: number): Place[] {
  return history.map((p, i) => (i === index ? { ...p, scroll } : p));
}
