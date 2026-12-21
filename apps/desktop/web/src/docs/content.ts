/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The user docs the app carries (spec_024_desktop DSK-103): the
// repository's docs/content, the sections a user reads, as the release was
// built with them. Loaded with the viewer (its own chunk), never with the
// page.
const raw = import.meta.glob(
  ["../../../../../docs/content/_index.md", "../../../../../docs/content/{getting-started,tutorials,guide,products,releases}/**/*.md"],
  { query: "?raw", import: "default", eager: true },
) as Record<string, string>;

/** The docs' Markdown files, by their path in docs/content (guide/models.md, _index.md). */
export const docFiles: Record<string, string> = Object.fromEntries(Object.entries(raw).map(([k, v]) => [k.replace(/^.*\/docs\/content\//, ""), v]));

const pictures = import.meta.glob("../../../../../docs/static/images/**/*.png", { query: "?url", import: "default", eager: true }) as Record<string, string>;

/** The docs' pictures (static/images), by the path the site serves them at. */
export const docPictures: Record<string, string> = Object.fromEntries(Object.entries(pictures).map(([k, v]) => [k.replace(/^.*\/docs\/static\//, ""), v]));
