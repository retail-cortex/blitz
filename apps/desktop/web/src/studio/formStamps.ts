/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

/**
 * Tells replies to an open form apart from replies to one that's gone:
 * stamp() before a request, current(stamp) once it answers; next() (a
 * form opened or closed) makes every earlier stamp stale.
 */
export class FormStamps {
  private n = 0;
  stamp = (): number => this.n;
  current = (s: number): boolean => s === this.n;
  next = (): void => {
    this.n++;
  };
}
