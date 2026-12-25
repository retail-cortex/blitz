/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Material 3 controls, drawn with the tokens in m3.css. Small and
// dependency-free: each is the few behaviours the app needs.
import { useId, type ButtonHTMLAttributes, type KeyboardEvent, type ReactNode } from "react";
import { mdiMagnify } from "@mdi/js";
import { Icon } from "./buttons";
import { t } from "./i18n";

export { Button, Icon, IconButton } from "./buttons";
export * from "./dialog";
export * from "./menu";

/** A Material 3 chip: a small labelled button or status, optionally selected or toned. */
export function Chip({
  icon,
  selected,
  tone,
  className = "",
  children,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & { icon?: string; selected?: boolean; tone?: "warn" | "danger" }) {
  return (
    <button type="button" className={`chip ${selected ? "selected" : ""} ${tone ?? ""} ${className}`} {...rest}>
      {icon && <Icon path={icon} />}
      {children}
    </button>
  );
}

/**
 * A segmented button: one of a few options, as radio buttons. Each option
 * is named by its label, even where its text is hidden (icons only).
 * Equal makes every option as wide as the widest, as Settings' are.
 */
export function Segmented<T extends string>({
  value,
  options,
  onChange,
  small,
  equal,
  label,
}: {
  value: T;
  options: { value: T; label: string; icon?: string }[];
  onChange: (v: T) => void;
  small?: boolean;
  equal?: boolean;
  label: string;
}) {
  return (
    <div className={`seg${small ? " small" : ""}${equal ? " equal" : ""}`} role="radiogroup" aria-label={label}>
      {options.map((o) => (
        <button key={o.value} type="button" role="radio" aria-checked={o.value === value} aria-label={o.label} className={o.value === value ? "on" : ""} onClick={() => onChange(o.value)}>
          {o.icon && <Icon path={o.icon} size="sm" />}
          <span className="seg-label">{o.label}</span>
        </button>
      ))}
    </div>
  );
}

/**
 * Tabs over one panel: the chosen one marked; ← and → (Home, End) move
 * between them, as a tab list does. The panel is the caller's.
 */
export function Tabs<T extends string>({
  value,
  tabs,
  onChange,
  label,
}: {
  value: T;
  tabs: { value: T; label: string; icon?: string; note?: ReactNode; count?: number }[];
  onChange: (v: T) => void;
  label: string;
}) {
  const key = (e: KeyboardEvent) => {
    const i = tabs.findIndex((x) => x.value === value);
    const to = e.key === "ArrowRight" ? i + 1 : e.key === "ArrowLeft" ? i - 1 : e.key === "Home" ? 0 : e.key === "End" ? tabs.length - 1 : -2;
    if (to === -2) return;
    e.preventDefault();
    const next = tabs[(to + tabs.length) % tabs.length];
    onChange(next.value);
    (e.currentTarget.querySelector(`[data-tab="${next.value}"]`) as HTMLElement | null)?.focus();
  };
  return (
    <div className="tabs" role="tablist" aria-label={label} onKeyDown={key}>
      {tabs.map((x) => (
        <button
          key={x.value}
          type="button"
          role="tab"
          data-tab={x.value}
          aria-selected={x.value === value}
          tabIndex={x.value === value ? 0 : -1}
          className={`tab ${x.value === value ? "on" : ""}`}
          onClick={() => onChange(x.value)}
        >
          {x.icon && <Icon path={x.icon} size="sm" />}
          <span>{x.label}</span>
          {!!x.count && <span className="badge tab-badge">{x.count}</span>}
          {x.note}
        </button>
      ))}
    </div>
  );
}

const mac = typeof navigator !== "undefined" && /Mac/i.test(navigator.platform);

/**
 * The top bar's search: an M3 search bar that opens the command palette
 * (files, chats, commands…), with its key; an icon in narrow windows.
 */
export function ToolbarSearch({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" className="toolbar-search" aria-label={t("desktop.search_hint")} title={t("desktop.search_hint")} aria-keyshortcuts={mac ? "Meta+K" : "Control+K"} onClick={onClick}>
      <Icon path={mdiMagnify} />
      <span className="toolbar-search-text ellipsis">{t("desktop.search_hint")}</span>
      <kbd className="toolbar-search-key">
        {mac ? "⌘" : t("desktop.keys.ctrl")}
        {mac ? "" : " "}K
      </kbd>
    </button>
  );
}

/** A labelled field around an input, select or text area. */
export function Field({ label, supporting, error, children }: { label: string; supporting?: ReactNode; error?: string; children: (id: string) => ReactNode }) {
  const id = useId();
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {children(id)}
      {error ? <span className="supporting error-text">{error}</span> : supporting && <span className="supporting">{supporting}</span>}
    </div>
  );
}

/** An on/off switch; label is its accessible name. */
export function Switch({ checked, onChange, label, disabled }: { checked: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <span className="switch">
      <input type="checkbox" role="switch" aria-label={label} checked={checked} disabled={disabled} onChange={(e) => onChange(e.target.checked)} />
      <span />
    </span>
  );
}
