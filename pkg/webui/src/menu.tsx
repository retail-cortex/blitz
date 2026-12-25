/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Anchored menus, multi-select dropdowns and context menus.
import { useRef, useState, type CSSProperties, type KeyboardEvent, type ReactNode, type RefObject } from "react";
import { mdiCheckboxBlankOutline, mdiCheckboxMarked, mdiMenuDown } from "@mdi/js";
import { Icon, IconButton } from "./buttons";
import { FloatingLayer, useAnchoredMenu, useDismiss, useKeptInWindow } from "./floating";
import { t } from "./i18n";
import {
  filterMenu,
  focusFirstOnArrowDown,
  keyedMenuEntries,
  menuPosition,
  nudge,
  type Box,
  type MenuAction,
  type MenuEntry,
  type MenuItem,
} from "./menuMath";

export { FloatingLayer, useAnchoredMenu, useDismiss, useKeptInWindow };
export { filterMenu, keyedMenuEntries, menuPosition, nudge, type Box, type MenuAction, type MenuEntry, type MenuItem };

/** A Menu's list, floating. */
function FloatingMenu({
  items,
  onPick,
  style,
  className = "",
  listRef,
  searchAt = 0,
}: {
  items: MenuEntry[];
  onPick: () => void;
  style: CSSProperties;
  className?: string;
  listRef: RefObject<HTMLDivElement | null>;
  searchAt?: number;
}) {
  const [query, setQuery] = useState("");
  const searching = searchAt > 0 && items.filter((it) => typeof it === "object" && "label" in it).length >= searchAt;
  const shown = searching ? filterMenu(items, query) : items;
  return (
    <FloatingLayer style={style} className={className} layerRef={listRef}>
      {searching && (
        <input
          className="input menu-filter"
          placeholder={t("desktop.filter")}
          aria-label={t("desktop.filter")}
          value={query}
          autoFocus
          onChange={(e) => setQuery(e.target.value)}
          onKeyDown={focusFirstOnArrowDown}
        />
      )}
      <MenuItems items={shown} onPick={onPick} />
      {searching && !shown.some((it) => typeof it === "object" && "label" in it) && <div className="menu-label">{t("desktop.none_found")}</div>}
    </FloatingLayer>
  );
}

/** A button that opens a menu of items (or dividers and labels); clicking it again closes it. */
export function Menu({
  trigger,
  items,
  placement = "down start",
  className,
  searchAt,
}: {
  trigger: (props: { onClick: () => void; "aria-expanded": boolean; "aria-haspopup": "menu" }) => ReactNode;
  items: MenuEntry[];
  placement?: string;
  /** A class for the menu (its width, say). */
  className?: string;
  /** With this many items or more, a filter box tops the menu (0: never). */
  searchAt?: number;
}) {
  const { at, toggle, close, ref, layer: list } = useAnchoredMenu<HTMLSpanElement>(placement);
  return (
    <span className="menu-anchor" ref={ref}>
      {trigger({ onClick: toggle, "aria-expanded": !!at, "aria-haspopup": "menu" })}
      {at && <FloatingMenu items={items} onPick={close} style={at} className={className} listRef={list} searchAt={searchAt} />}
    </span>
  );
}

/**
 * A choice of several from a list, in the room of one field: a button
 * naming what's chosen opens the list with a check box each (and a filter
 * when it's long); it stays open while boxes are ticked. Chosen values the
 * list doesn't have (gone since) stay listed, so they can be unticked.
 */
export function MultiSelect({
  label,
  options,
  chosen,
  onChange,
  none,
  id,
}: {
  label: string;
  options: { value: string; detail?: string }[];
  chosen: string[];
  onChange: (v: string[]) => void;
  /** What the button says with nothing chosen. */
  none: string;
  id?: string;
}) {
  const { at, toggle, ref, layer } = useAnchoredMenu<HTMLSpanElement>("down start");
  const [filter, setFilter] = useState("");
  const all = [...options, ...chosen.filter((c) => !options.some((o) => o.value === c)).map((value) => ({ value, detail: undefined }))];
  const q = filter.trim().toLowerCase();
  const shown = q ? all.filter((o) => o.value.toLowerCase().includes(q) || o.detail?.toLowerCase().includes(q)) : all;
  const flip = (v: string) => onChange(chosen.includes(v) ? chosen.filter((x) => x !== v) : [...chosen, v]);
  return (
    <span className="menu-anchor multi-select" ref={ref}>
      <button type="button" id={id} className="select multi-select-button" aria-haspopup="menu" aria-expanded={!!at} aria-label={`${label}: ${chosen.join(", ") || none}`} onClick={toggle}>
        <span className={`ellipsis spacer ${chosen.length ? "" : "muted"}`}>{chosen.length ? chosen.join(", ") : none}</span>
        {chosen.length > 1 && <span className="multi-select-count">{chosen.length}</span>}
        <Icon path={mdiMenuDown} size="sm" />
      </button>
      {at && (
        <FloatingLayer style={{ ...at, minWidth: ref.current?.getBoundingClientRect().width }} className="multi-select-menu" layerRef={layer} label={label}>
          {all.length > 8 && (
            <input className="input multi-select-filter" placeholder={t("desktop.filter")} aria-label={t("desktop.filter")} value={filter} autoFocus onChange={(e) => setFilter(e.target.value)} />
          )}
          {shown.map((o) => {
            const on = chosen.includes(o.value);
            return (
              <button key={o.value} type="button" role="menuitemcheckbox" aria-checked={on} className={`menu-item ${on ? "on" : ""}`} onClick={() => flip(o.value)}>
                <Icon path={on ? mdiCheckboxMarked : mdiCheckboxBlankOutline} className={on ? "multi-select-on" : undefined} />
                <span>
                  {o.value}
                  {o.detail && <small>{o.detail}</small>}
                </span>
              </button>
            );
          })}
          {shown.length === 0 && <div className="menu-label">{t("desktop.none_found")}</div>}
        </FloatingLayer>
      )}
    </span>
  );
}

function MenuItems({ items, onPick }: { items: MenuEntry[]; onPick: () => void }) {
  return (
    <>
      {keyedMenuEntries(items).map(({ entry, key }) => {
        if (entry === "divider") return <div key={key} className="menu-divider" />;
        if ("heading" in entry) return <div key={key} className="menu-label">{entry.heading}</div>;
        return <MenuRow key={key} it={entry} onPick={onPick} />;
      })}
    </>
  );
}

function MenuRow({ it, onPick }: { it: MenuItem; onPick: () => void }) {
  const actions = it.actions ?? [];
  const press = (a: MenuAction) => {
    onPick();
    a.onSelect();
  };
  const remover = actions.find((a) => a.removes);
  const onKeyDown = (e: KeyboardEvent<HTMLButtonElement>) => {
    if (!remover || (e.key !== "Delete" && e.key !== "Backspace")) return;
    e.preventDefault();
    press(remover);
  };
  const item = (
    <button
      type="button"
      role="menuitem"
      className={["menu-item", it.on ? "on" : "", it.tone ? `is-${it.tone}` : ""].filter(Boolean).join(" ")}
      disabled={it.disabled}
      style={it.danger ? { color: "var(--md-error)" } : undefined}
      onClick={() => {
        onPick();
        it.onSelect();
      }}
      onKeyDown={onKeyDown}
    >
      {it.icon && <Icon path={it.icon} style={it.iconColor ? { color: it.iconColor } : undefined} />}
      <span>
        {it.label}
        {it.detail && <small>{it.detail}</small>}
      </span>
    </button>
  );
  if (actions.length === 0) return item;
  return (
    <div className="menu-row" style={{ ["--actions" as string]: actions.length }}>
      {item}
      <span className="menu-row-action">
        {actions.map((a) => (
          <IconButton key={a.label} icon={a.icon} label={a.label} small onClick={() => press(a)} />
        ))}
      </span>
    </div>
  );
}

/** A menu at a point (a right click); a click elsewhere or Escape closes it. */
export function ContextMenu({ x, y, items, onClose }: { x: number; y: number; items: MenuEntry[]; onClose: () => void }) {
  const list = useRef<HTMLDivElement>(null);
  useDismiss(true, list, onClose);
  return <FloatingMenu items={items} onPick={onClose} style={{ left: x, top: y, maxHeight: window.innerHeight - 16 }} className="context-menu" listRef={list} />;
}
