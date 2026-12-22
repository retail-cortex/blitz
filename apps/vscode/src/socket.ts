/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Where the Blitz service listens: the setting, else $BLITZ_SOCKET, else
// ~/.blitz/run/blitz.sock (pkg/socket's DefaultSocket).
import { homedir } from "node:os";
import { join } from "node:path";

/** Expands a leading ~ to the home directory. */
export function expandHome(p: string, home = homedir()): string {
  return p === "~" ? home : p.startsWith("~/") ? join(home, p.slice(2)) : p;
}

/** The service's socket, from the setting (may be ""), the environment and the home directory. */
export function serviceSocket(setting: string, env: NodeJS.ProcessEnv = process.env, home = homedir()): string {
  const p = setting.trim() || env.BLITZ_SOCKET || "~/.blitz/run/blitz.sock";
  return expandHome(p, home);
}
