/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Pure positioning, filtering, key generation and keyboard helpers for menus.
import type { CSSProperties, KeyboardEvent } from "react";

/** An item of a menu: its label, icon and detail, and what choosing it does. */
export interface MenuItem {
  label: string;
  detail?: string;
  icon?: string;
  /** The icon's colour (a workspace's), instead of the menu's. */
  iconColor?: string;
  on?: boolean;
  danger?: boolean;
  /** Visual urgency tone for the row (amber warning or red danger), distinct from destructive-action `danger`. */
  tone?: "warn" | "danger";
  disabled?: boolean;
  onSelect: () => void;
  /**
   * Buttons at the end of the row, shown on hover or focus (Run, Edit,
   * Delete, say). Delete or Backspace on the item presses the one that
   * removes.
   */
  actions?: MenuAction[];
}

/** A button on a menu item's row. */
export interface MenuAction {
  icon: string;
  label: string;
  onSelect: () => void;
  /** It removes the item: Delete or Backspace on the item presses it. */
  removes?: boolean;
}

/** What a menu lists: items, dividers and headings. */
export type MenuEntry = MenuItem | "divider" | { heading: string };

/** A rectangle in the window, as getBoundingClientRect gives it. */
export interface Box {
  top: number;
  bottom: number;
  left: number;
  right: number;
}

/**
 * Where a menu opens beside its anchor (placement "up" or "down", "start"
 * or "end"), fixed to the window: above or below it (the other side when
 * that one has under 200 px and the other more), aligned with its start or
 * end, and no taller than the room on its side.
 */
export function menuPosition(anchor: Box, placement: string, vw: number, vh: number): CSSProperties {
  const above = anchor.top - 12;
  const below = vh - anchor.bottom - 12;
  let up = placement.includes("up");
  if (up && above < 200 && below > above) up = false;
  else if (!up && below < 200 && above > below) up = true;
  const s: CSSProperties = up
    ? { bottom: vh - anchor.top + 4, maxHeight: Math.max(120, anchor.top - 12) }
    : { top: anchor.bottom + 4, maxHeight: Math.max(120, vh - anchor.bottom - 12) };
  if (placement.includes("end")) s.right = vw - anchor.right;
  else s.left = anchor.left;
  return s;
}

/** How far to move a box so it's inside the window, with a margin. */
export function nudge(box: Box, vw: number, vh: number, margin = 8): { x: number; y: number } {
  const x = box.right > vw - margin ? vw - margin - box.right : 0;
  const y = box.bottom > vh - margin ? vh - margin - box.bottom : 0;
  return { x: box.left + x < margin ? margin - box.left : x, y: box.top + y < margin ? margin - box.top : y };
}

/**
 * The entries of a menu whose label or detail has q (any case): a heading
 * stays when an item under it does, and dividers only between what's left.
 */
export function filterMenu(items: MenuEntry[], q: string): MenuEntry[] {
  const want = q.trim().toLowerCase();
  if (!want) return items;
  const out: MenuEntry[] = [];
  let heading: MenuEntry | null = null;
  for (const it of items) {
    if (it === "divider") {
      if (out.length && out[out.length - 1] !== "divider") out.push(it);
      heading = null;
    } else if ("heading" in it) {
      heading = it;
    } else if (it.label.toLowerCase().includes(want) || it.detail?.toLowerCase().includes(want)) {
      if (heading) out.push(heading), (heading = null);
      out.push(it);
    }
  }
  while (out[out.length - 1] === "divider") out.pop();
  return out;
}

/** Pairs each menu entry with a stable unique React key. */
export function keyedMenuEntries(items: MenuEntry[]): { entry: MenuEntry; key: string }[] {
  const seen = new Map<string, number>();
  return items.map((entry) => {
    const base =
      entry === "divider" ? "divider" : "heading" in entry ? `heading:${entry.heading}` : `item:${entry.label}:${entry.detail ?? ""}`;
    const count = seen.get(base) ?? 0;
    seen.set(base, count + 1);
    return { entry, key: count === 0 ? base : `${base}#${count}` };
  });
}

/** A menu's items that can be chosen. */
export function menuItems(el: HTMLElement): HTMLElement[] {
  return [...el.querySelectorAll<HTMLElement>('[role="menuitem"]:not(:disabled), [role="menuitemcheckbox"]:not(:disabled)')];
}

/** Arrow keys move through a menu's items (wrapping), Home and End to its ends. */
export function menuKeys(e: KeyboardEvent<HTMLDivElement>): void {
  const items = menuItems(e.currentTarget);
  if (!items.length) return;
  const at = items.indexOf(document.activeElement as HTMLElement);
  const to = { ArrowDown: at + 1, ArrowUp: at < 0 ? items.length - 1 : at - 1, Home: 0, End: items.length - 1 }[e.key];
  if (to === undefined) return;
  e.preventDefault();
  items[(to + items.length) % items.length].focus();
}

/** Moves focus from a menu's filter box to its first selectable item on ArrowDown. */
export function focusFirstOnArrowDown(e: KeyboardEvent<HTMLInputElement>): void {
  if (e.key !== "ArrowDown") return;
  e.preventDefault();
  const parent = e.currentTarget.parentElement;
  if (parent) menuItems(parent)[0]?.focus();
}
