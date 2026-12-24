/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Base Material 3 icon and button primitives shared across controls, menus and dialogs.
import type { ButtonHTMLAttributes, CSSProperties } from "react";

/** A Material Design icon, given its SVG path (from @mdi/js). */
export function Icon({
  path,
  size,
  spin,
  className = "",
  style,
}: {
  path: string;
  size?: "sm" | "lg";
  spin?: boolean;
  className?: string;
  style?: CSSProperties;
}) {
  return (
    <svg className={`icon ${size ?? ""} ${spin ? "spin" : ""} ${className}`} style={style} viewBox="0 0 24 24" aria-hidden="true">
      <path d={path} />
    </svg>
  );
}

type Variant = "filled" | "tonal" | "outlined" | "text";

/** A Material 3 button: text (the default), tonal, filled or outlined, with an optional icon. */
export function Button({
  variant = "text",
  icon,
  danger,
  small,
  iconSpin,
  className = "",
  children,
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  variant?: Variant;
  icon?: string;
  danger?: boolean;
  small?: boolean;
  iconSpin?: boolean;
}) {
  return (
    <button type="button" className={`btn ${variant} ${icon ? "has-icon" : ""} ${danger ? "danger" : ""} ${small ? "small" : ""} ${className}`} {...rest}>
      {icon && <Icon path={icon} size="sm" spin={iconSpin} />}
      {children}
    </button>
  );
}

/** A button with only an icon; label is its tooltip and accessible name. */
export function IconButton({
  icon,
  label,
  variant,
  selected,
  small,
  className = "",
  ...rest
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  icon: string;
  label: string;
  variant?: "filled" | "tonal";
  selected?: boolean;
  small?: boolean;
}) {
  return (
    <button
      type="button"
      className={`icon-btn ${variant ?? ""} ${selected ? "selected" : ""} ${small ? "small" : ""} ${className}`}
      aria-label={label}
      title={label}
      aria-pressed={selected}
      {...rest}
    >
      <Icon path={icon} />
    </button>
  );
}
