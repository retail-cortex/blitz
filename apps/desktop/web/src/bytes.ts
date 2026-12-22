/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Sizes in bytes for people, in the page's language: the one way the
// window writes them (attachments, the editor, a service job's files).
import { language, t } from "./i18n";

/** A size in bytes: whole KB under a megabyte (at least 1), MB with one decimal from there, digits as the language writes them. */
export function formatBytes(n: bigint | number): string {
  const bytes = Number(n);
  const fmt = (v: number, digits: number) => v.toLocaleString(language(), { minimumFractionDigits: digits, maximumFractionDigits: digits });
  return bytes >= 1 << 20 ? t("desktop.attach.mb", { size: fmt(bytes / (1 << 20), 1) }) : t("desktop.attach.kb", { size: fmt(Math.max(1, Math.round(bytes / 1024)), 0) });
}
