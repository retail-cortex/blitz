/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { describe, expect, it } from "vitest";
import { fit, wheelFactor, zoomAt } from "./panzoom";

describe("pan and zoom", () => {
  it("keeps the point under the pointer where it is", () => {
    const v = zoomAt(fit, 2, 100, 50);
    expect(v).toEqual({ scale: 2, x: -100, y: -50 });
    // The diagram's point (100, 50) is still at 100, 50: x + scale * 100.
    expect(v.x + v.scale * 100).toBe(100);
    const back = zoomAt(v, 0.5, 100, 50);
    expect(back.scale).toBe(1);
    expect(back.x).toBeCloseTo(0);
    expect(back.y).toBeCloseTo(0);
  });

  it("stays between a quarter and eight times", () => {
    expect(zoomAt(fit, 100, 0, 0).scale).toBe(8);
    expect(zoomAt(fit, 0.001, 0, 0).scale).toBe(0.25);
  });

  it("zooms in for a wheel up, out for down, in lines and pages too", () => {
    expect(wheelFactor(-100, 0)).toBeGreaterThan(1);
    expect(wheelFactor(100, 0)).toBeLessThan(1);
    expect(wheelFactor(-3, 1)).toBeCloseTo(wheelFactor(-48, 0));
    expect(wheelFactor(1, 2)).toBeCloseTo(wheelFactor(100, 0)); // capped
    expect(wheelFactor(0, 0)).toBe(1);
  });
});
