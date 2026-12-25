/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Floating layer and dismiss/anchor hooks shared by menus and popovers.
import { useCallback, useEffect, useLayoutEffect, useRef, useState, type CSSProperties, type ReactNode, type RefObject } from "react";
import { createPortal } from "react-dom";
import { menuItems, menuKeys, menuPosition, nudge } from "./menuMath";

/** Closes on a click outside ref or on Escape. */
export function useDismiss(open: boolean, ref: RefObject<HTMLElement | null> | RefObject<HTMLElement | null>[], close: () => void) {
  useEffect(() => {
    if (!open) return;
    const refs = Array.isArray(ref) ? ref : [ref];
    const down = (e: MouseEvent) => {
      if (refs.some((r) => r.current) && !refs.some((r) => r.current?.contains(e.target as Node))) close();
    };
    const key = (e: globalThis.KeyboardEvent) => {
      if (e.key === "Escape") {
        e.stopPropagation();
        close();
      }
    };
    document.addEventListener("mousedown", down);
    document.addEventListener("keydown", key, true);
    return () => {
      document.removeEventListener("mousedown", down);
      document.removeEventListener("keydown", key, true);
    };
  }, [open, ref, close]);
}

/**
 * Keeps a layer drawn without FloatingLayer (a panel of its own) inside
 * the window, as a menu is, each time it opens at a new place (at).
 */
export function useKeptInWindow(layer: RefObject<HTMLElement | null>, at: CSSProperties | null) {
  useLayoutEffect(() => {
    const el = layer.current;
    if (!el || !at) return;
    const { x, y } = nudge(el.getBoundingClientRect(), window.innerWidth, window.innerHeight);
    el.style.transform = x || y ? `translate(${x}px, ${y}px)` : "";
  }, [at, layer]);
}

/**
 * A menu of any content floating over the whole window (in document.body,
 * so no panel clips it or makes its position relative), at style (from
 * menuPosition, or a point), moved inside the window once its size is
 * known. Its items ([role=menuitem]) take arrow keys, Home and End, and the
 * chosen one (.on), else the first, has the focus as it opens.
 */
export function FloatingLayer({
  style,
  className = "",
  layerRef,
  label,
  children,
}: {
  style: CSSProperties;
  className?: string;
  layerRef: RefObject<HTMLDivElement | null>;
  label?: string;
  children: ReactNode;
}) {
  useLayoutEffect(() => {
    const el = layerRef.current;
    if (!el) return;
    const { x, y } = nudge(el.getBoundingClientRect(), window.innerWidth, window.innerHeight);
    if (x || y) el.style.transform = `translate(${x}px, ${y}px)`;
    (el.querySelector<HTMLElement>('.on[role="menuitem"]:not(:disabled)') ?? menuItems(el)[0])?.focus({ preventScroll: true });
  }, [layerRef]);
  return createPortal(
    <div className={`menu floating ${className}`} role="menu" aria-label={label} style={style} ref={layerRef} onKeyDown={menuKeys}>
      {children}
    </div>,
    document.body,
  );
}

/**
 * A menu opened from a button inside ref: at (its place, null while
 * closed), toggle and close. A click outside it and ref, Escape, or the
 * window changing size closes it; closing gives the focus back to the
 * button. The menu is drawn with FloatingLayer (layer).
 */
export function useAnchoredMenu<T extends HTMLElement>(placement: string) {
  const [at, setAt] = useState<CSSProperties | null>(null);
  const ref = useRef<T>(null);
  const layer = useRef<HTMLDivElement>(null);
  const close = useCallback(() => {
    setAt(null);
    ref.current?.querySelector<HTMLElement>("button, [tabindex]")?.focus({ preventScroll: true });
  }, []);
  useDismiss(!!at, [ref, layer], close);
  useEffect(() => {
    if (!at) return;
    window.addEventListener("resize", close);
    return () => window.removeEventListener("resize", close);
  }, [at, close]);
  const toggle = () => setAt((cur) => (cur || !ref.current ? null : menuPosition(ref.current.getBoundingClientRect(), placement, window.innerWidth, window.innerHeight)));
  return { at, toggle, close, ref, layer };
}
