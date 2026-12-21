/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Studio's grade badges (spec_044_health HL-15): each list's items show
// the judge's grade, from the dashboard Studio follows.

import { createContext, useContext } from "react";
import { t } from "../i18n";
import { gradeTone } from "@blitz/webui";

/** What the badges show, by item key (kind/name): its grade, and whether a check is judging it now. */
export interface Grades {
  grades: Map<string, string>;
  judging?: string;
}

/** The grades Studio's lists show; none outside Studio. */
export const GradesContext = createContext<Grades | null>(null);

/** An item's grade as a small badge: a dot while it's judged, nothing when not judged. */
export function GradeBadge({ kind, name }: { kind: string; name: string }) {
  const g = useContext(GradesContext);
  if (!g) return null;
  const key = `${kind}/${name}`;
  if (g.judging === key) return <span className="grade-badge judging" title={t("desktop.health.judging_now")} aria-label={t("desktop.health.judging_now")} />;
  const grade = g.grades.get(key);
  if (!grade) return null;
  return (
    <span className={`grade-badge ${gradeTone(grade)}`} title={t("desktop.health.grade_is", { grade })}>
      {grade}
    </span>
  );
}
