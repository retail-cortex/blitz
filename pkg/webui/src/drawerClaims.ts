/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


// The window's one drawer: which view holds it, and what happens to the
// one it replaces (closed, or asked about first when it has unsaved
// changes). Kept apart from React so the rules are tested plainly.

/** A drawer, as the host knows it. */
export interface Claim {
  id: number;
  /** Closes it: its owner forgets it. */
  close: () => void;
  /** Whether it holds unsaved changes. */
  dirty: () => boolean;
  /** What it's called, for the question. */
  name: () => string;
}

/** A question for the user: discard a drawer's unsaved changes, or keep them. */
export interface Ask {
  name: string;
  discard: () => void;
  keep: () => void;
}

/**
 * Who holds the drawer. show hears which drawer is shown (null: none);
 * ask puts a question to the user.
 */
export class DrawerClaims {
  private held: Claim | null = null;

  constructor(
    private readonly show: (id: number | null) => void,
    private readonly ask: (a: Ask) => void,
  ) {}

  /**
   * c takes the drawer. The drawer it replaces closes, or, with unsaved
   * changes, asks first: keeping them closes c instead and shows the old
   * one again. Returns what to call when c goes away.
   */
  claim(c: Claim): () => void {
    const prev = this.held;
    this.held = c;
    this.show(c.id);
    this.replaceHeld(prev, c);
    return () => this.release(c.id);
  }

  private replaceHeld(prev: Claim | null, next: Claim): void {
    if (!prev) return;
    if (!prev.dirty()) {
      prev.close();
      return;
    }
    this.ask({
      name: prev.name(),
      discard: () => prev.close(),
      keep: () => {
        this.held = prev;
        this.show(prev.id);
        next.close();
      },
    });
  }

  private release(id: number): void {
    if (this.held?.id !== id) return;
    this.held = null;
    this.show(null);
  }

  /** The user closes c (✕, Escape): asked first when it has unsaved changes. */
  requestClose(c: Claim): void {
    if (c.dirty()) this.ask({ name: c.name(), discard: c.close, keep: () => {} });
    else c.close();
  }
}
