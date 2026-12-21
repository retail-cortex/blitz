/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The commit dialog's rules: what a staged file's status letter says, how
// long the subject line is, and when Commit can be pressed.

/** The longest subject line git's tools show whole (pkg/engine/commit.go's commitInstruction asks the model for the same). */
export const subjectLimit = 72;

/** The i18n key for a staged file's git status letter (A, M, D, …). */
export function statusKey(letter: string): string {
  switch (letter) {
    case "A":
      return "desktop.commit.status.added";
    case "D":
      return "desktop.commit.status.deleted";
    case "R":
      return "desktop.commit.status.renamed";
    case "T":
      return "desktop.commit.status.type";
    default:
      return "desktop.commit.status.modified";
  }
}

/** The message's first line, trimmed. */
export function subject(message: string): string {
  return message.trimStart().split("\n", 1)[0].trimEnd();
}

/** Whether Commit can be pressed: something staged, a message, nothing under way. */
export function canCommit(s: { files: number; message: string; busy: boolean }): boolean {
  return s.files > 0 && s.message.trim() !== "" && !s.busy;
}
