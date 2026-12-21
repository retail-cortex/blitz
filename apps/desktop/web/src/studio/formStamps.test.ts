/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { FormStamps } from "./formStamps";

describe("FormStamps", () => {
  it("drops a reply to a form that's gone", () => {
    const s = new FormStamps();
    const asked = s.stamp();
    expect(s.current(asked)).toBe(true);
    s.next(); // another form opened before it answered
    expect(s.current(asked)).toBe(false);
    expect(s.current(s.stamp())).toBe(true);
  });
});
