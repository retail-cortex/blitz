/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { mdiAccountCheckOutline } from "@mdi/js";
import type { HumanTask } from "../gen/blitz/v1/workspace_pb";
import { t } from "../i18n";
import { Icon } from "@blitz/webui";
import { A2uiForm } from "./A2uiForm";
import { parseMessages, problemText, type FormAction } from "./model";

/** A human task a run waits on: its title, message and form, answered by the form's buttons. */
export function TaskCard({ task, onAnswer, busy }: { task: HumanTask; onAnswer: (action: FormAction) => void; busy?: boolean }) {
  // The form as the service sent it: A2UI's messages, filled from the run.
  const parsed = parseMessages(task.a2uiJson);
  return (
    <div className="card outlined stack task-card" style={{ gap: 8 }} aria-busy={busy || undefined}>
      <span className="row t-title-sm" style={{ gap: 6 }}>
        <Icon path={mdiAccountCheckOutline} size="sm" />
        {task.title}
      </span>
      <small className="muted">{t("desktop.human_tasks.from", { workflow: task.workflow })}</small>
      {task.message && <p className="t-body task-message">{task.message}</p>}
      {parsed.form ? <A2uiForm form={parsed.form} onAction={onAnswer} disabled={busy} /> : <span className="t-body-sm error-text">{t("desktop.flows.form_problem", { problem: parsed.problem ? problemText(parsed.problem) : "" })}</span>}
    </div>
  );
}
