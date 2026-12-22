/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


// The window's width, followed as it changes (a resize, a move to another
// display), and panel widths kept to what fits it.
import { useEffect, useState } from "react";

/** The window's width, updated as it's resized or moved to another display. */
export function useWindowWidth(): number {
  const [width, setWidth] = useState(() => window.innerWidth);
  useEffect(() => {
    let frame = 0;
    const f = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => setWidth(window.innerWidth));
    };
    window.addEventListener("resize", f);
    // A move to a display with another scale can change the width without
    // a resize event in some web views.
    const scale = window.matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`);
    scale.addEventListener?.("change", f);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("resize", f);
      scale.removeEventListener?.("change", f);
    };
  }, []);
  return width;
}

/**
 * A panel's width: the saved one (0: fallback), kept between min and max
 * (max never below min), so a width saved on a larger display still fits.
 */
export function panelWidth(saved: number, fallback: number, min: number, max: number): number {
  return Math.round(Math.min(Math.max(saved || fallback, min), Math.max(min, max)));
}
