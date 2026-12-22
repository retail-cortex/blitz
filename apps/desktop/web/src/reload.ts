/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Reloading the agent files (spec_024_desktop DSK-91d): what a reload
// loaded, in a sentence, for the snackbar and /reload.

import { t, tn } from "./i18n";
import type { ReloadAgentFilesResponse } from "./gen/blitz/v1/workspace_pb";

/** What a reload loaded: "Reloaded 2 agents, 1 skill and 4 instruction files and rules." */
export function reloadSummary(res: Pick<ReloadAgentFilesResponse, "agents" | "skills" | "files">): string {
  return t("reload.done", {
    agents: tn("reload.agents", res.agents),
    skills: tn("reload.skills", res.skills),
    files: tn("reload.files", res.files.length),
  });
}
