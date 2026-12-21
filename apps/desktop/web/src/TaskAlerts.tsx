/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useEffect } from "react";
import { onTasksOpen } from "./desktop";
import { onArrived, showTasks, useTasks } from "./humanTasks";
import { t, tn } from "./i18n";
import { notify } from "./notify";
import { useSnackbar } from "@blitz/webui";

/**
 * Announces workflows' human tasks as they arrive, as [ui] task_alerts
 * says (spec_043_workflows WF-18): open shows the tasks dialog; notify
 * shows a snackbar with Open, or a system notification when the window
 * isn't in front (clicking it opens the dialog); off, nothing (the status
 * bar still shows them). The tray's "tasks waiting" opens the dialog too.
 */
export function TaskAlerts() {
  const { alerts } = useTasks();
  const snack = useSnackbar();
  useEffect(() => onTasksOpen(showTasks), []);
  useEffect(
    () =>
      onArrived((fresh) => {
        if (alerts === "off") return;
        if (alerts === "open") return showTasks();
        const first = fresh[0];
        const text = fresh.length === 1 ? first.title : tn("desktop.human_tasks.arrived_more", fresh.length - 1, { title: first.title });
        if (document.hasFocus()) snack(t("desktop.human_tasks.arrived", { workflow: first.workflow, title: text }), { action: { label: t("desktop.human_tasks.open"), run: showTasks } });
        else notify(t("desktop.human_tasks.notify_title", { workflow: first.workflow }), text, "");
      }),
    [alerts, snack],
  );
  return null;
}
