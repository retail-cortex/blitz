/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// The worker runs going now (Studio › Jobs, a workspace's; Settings ›
// Workers, every workspace's), each with Stop (spec_024_desktop DSK-91a).

import { timestampDate } from "@bufbuild/protobuf/wkt";
import type { WorkerRun } from "./gen/blitz/v1/worker_pb";
import { language, t } from "./i18n";

/**
 * A running row's detail: the run's workspace, by the name workspaceName
 * gives it, when it isn't dir (none for ""), and since when it runs.
 */
export function runDetail(r: WorkerRun, dir: string, workspaceName: (dir: string) => string): string {
  return [
    dir && r.workspace === dir ? "" : workspaceName(r.workspace),
    r.started ? t("desktop.menu.workers.since", { time: timestampDate(r.started).toLocaleTimeString(language(), { hour: "numeric", minute: "2-digit" }) }) : "",
  ]
    .filter(Boolean)
    .join(" · ");
}
