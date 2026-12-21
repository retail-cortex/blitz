/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The docs the app carries, loaded the first time something asks (the
// viewer, the palette, /docs): their own chunk, never the page's.
import { appVersion } from "../desktop";
import { loadDocs, withRelease } from "./index";

/** The docs, their pages and navigation, and the pictures they show. */
export type AppDocs = ReturnType<typeof loadDocs> & { pictures: Record<string, string> };

let loaded: Promise<AppDocs> | null = null;

/** The docs the app carries, loaded once. */
export function loadAppDocs(): Promise<AppDocs> {
  loaded ??= Promise.all([import("./content"), appVersion().catch(() => "dev")]).then(([m, version]) => ({
    ...loadDocs(withRelease(m.docFiles, version)),
    pictures: m.docPictures,
  }));
  return loaded;
}
