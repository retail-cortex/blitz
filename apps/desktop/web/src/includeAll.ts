/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Include all changes (spec_029_files FIL-59a): every change in the
// workspace staged for the next commit, new files included and what git
// ignores left out, from the Changes view, its menu and the Files tree.
import { files } from "./api";
import { GitAction } from "./gen/blitz/v1/file_pb";

/** Stages every change in the workspace dir (git add --all). */
export async function includeAll(dir: string): Promise<void> {
  await files.gitFileAction({ workspace: dir, path: "", action: GitAction.STAGE });
}
