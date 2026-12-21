/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The colour themes, for light and for dark (Settings › Appearance, as
// VS Code's preferred light and dark themes): Blitz's own (m3.css, with
// its glass), and the others themes.css gives (solid). Their names are
// the themes' own, not translated. The desktop host keeps the IDs too
// (pkg/pagehost/prefs.go lightThemes, darkThemes; a test there holds them
// equal), and resets any other to "blitz".

/** The themes for light. */
export const lightThemes = [
  { id: "blitz", name: "Blitz" },
  { id: "one-light", name: "One Light" },
] as const;
/** The themes for dark. */
export const darkThemes = [
  { id: "blitz", name: "Blitz" },
  { id: "one-dark-pro", name: "One Dark Pro" },
] as const;
/** A theme for light, by its ID (html[data-palette]). */
export type LightThemeId = (typeof lightThemes)[number]["id"];
/** A theme for dark, by its ID (html[data-palette]). */
export type DarkThemeId = (typeof darkThemes)[number]["id"];
