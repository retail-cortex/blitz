/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


// Asking before the service is stopped or restarted while workflow runs
// or jobs' runs go on in it: stopping it stops them (spec_043_workflows
// WF-19). An eval run is stopped too, and recorded as stopped (EV-07a);
// the service has no list of them across workspaces to ask about.

import { useState, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { mdiAlertOutline } from "@mdi/js";
import { sessions, workers } from "./api";
import { t, tn } from "./i18n";
import { Button, Dialog } from "@blitz/webui";
import { isGoing, useWorkflowRuns } from "./workflowRuns";

/** The background chats going in the service, by their prompt's first line ([] when it can't say). */
export async function runningBackground(): Promise<string[]> {
  try {
    return (await sessions.listBackground({})).runs.filter((r) => r.state === "running" || r.state === "waiting").map((r) => r.prompt);
  } catch {
    return [];
  }
}

/** The jobs whose runs are going in the service ([] when it can't say). */
export async function runningJobs(): Promise<string[]> {
  try {
    return [...new Set((await workers.listRunningWorkerRuns({})).runs.map((r) => r.worker))];
  } catch {
    return [];
  }
}

/**
 * guard runs action at once when no run is going (a workflow's or a
 * job's), else after the user says to stop the runs; dialog is what asks
 * (render it).
 */
export function useStopGuard(): { guard: (action: () => void) => void; dialog: ReactNode } {
  const { runs } = useWorkflowRuns();
  const going = runs.filter(isGoing);
  const [jobs, setJobs] = useState<string[]>([]);
  // Background chats are stopped too: asked about with the runs (N26
  // desktop-4#35). An eval run is recorded as stopped (EV-07a).
  const [chats, setChats] = useState<string[]>([]);
  const [pending, setPending] = useState<(() => void) | null>(null);
  const guard = (action: () => void) =>
    void Promise.all([runningJobs(), runningBackground()]).then(([names, bg]) => {
      if (!going.length && !names.length && !bg.length) return action();
      setJobs(names);
      setChats(bg);
      setPending(() => action);
    });
  const close = () => setPending(null);
  const dialog =
    pending &&
    createPortal(
      <Dialog
        title={t("desktop.service.stop_runs_title")}
        icon={mdiAlertOutline}
        onClose={close}
        footer={
          <>
            <Button onClick={close}>{t("desktop.cancel")}</Button>
            <Button
              variant="filled"
              danger
              onClick={() => {
                close();
                pending();
              }}
            >
              {t("desktop.service.stop_runs_go")}
            </Button>
          </>
        }
      >
        <p>{tn("desktop.service.stop_runs_body", going.length + jobs.length + chats.length)}</p>
        <ul>
          {going.map((r) => (
            <li key={r.id} className="mono">
              /{r.workflow}
            </li>
          ))}
          {jobs.map((name) => (
            <li key={`job:${name}`}>{t("desktop.service.stop_runs_job", { name })}</li>
          ))}
          {chats.map((prompt, i) => (
            <li key={`bg:${i}`}>{t("desktop.service.stop_runs_chat", { prompt })}</li>
          ))}
        </ul>
      </Dialog>,
      document.body,
    );
  return { guard, dialog };
}
