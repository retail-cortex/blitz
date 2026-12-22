/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import type { ReasoningRoutingSummary, ReasoningSkillSummary, ReasoningTurn } from "../gen/blitz/v1/session_pb";
import { t, tn } from "../i18n";
import { cost } from "../workflowRuns";
import { skillTypeDescription, tierLabel } from "./ReasoningCards";
import type { StoredReasoningView } from "./reasoningView";

/** Aggregated totals across all turns in Global scope. */
export interface GlobalTotals {
  turns: number;
  calls: number;
  thoughts: number;
  costUsd: number;
  priced: boolean;
}

function skillChipTitle(s: ReasoningSkillSummary): string {
  const totalUses = Math.max(1, s.activations + s.mentions + s.commands);
  const refs = s.refsAvailable > 0 ? `${s.refsRead}/${s.refsAvailable}` : String(s.refsRead);
  const scripts = s.scriptsAvailable > 0 ? `${s.scriptsRun}/${s.scriptsAvailable}` : String(s.scriptsRun);
  const params = { name: s.name, type: skillTypeDescription(s.skillType, s.meta), activations: totalUses, refs, scripts };
  return s.failures > 0 ? t("desktop.reasoning.skill_chip_tip_fail", { ...params, failures: s.failures }) : t("desktop.reasoning.skill_chip_tip", params);
}

/** Summary strip beneath the Reasoning filter bar: scope totals, clickable skill chips, tier mix and cost. */
export function ReasoningSummary({
  summary,
  globalTotals,
  skills,
  routing,
  view,
  onChange,
}: {
  summary?: ReasoningTurn;
  globalTotals?: GlobalTotals;
  skills: readonly ReasoningSkillSummary[];
  routing?: ReasoningRoutingSummary;
  view: StoredReasoningView;
  onChange: (updater: (prev: StoredReasoningView) => StoredReasoningView) => void;
}) {
  if (!summary && !globalTotals) return null;
  const calls = summary ? summary.calls : globalTotals!.calls;
  const thoughts = summary ? summary.thoughts : globalTotals!.thoughts;

  return (
    <div className="rsn-summary row">
      {summary ? (
        <span className="t-title-sm ellipsis spacer" title={summary.prompt}>
          {summary.prompt}
        </span>
      ) : (
        <span className="rsn-chip">{tn("desktop.reasoning.turns_count", globalTotals!.turns)}</span>
      )}
      <span className="rsn-chip">{tn("desktop.reasoning.calls", calls)}</span>
      {thoughts > 0 && <span className="rsn-chip">{tn("desktop.reasoning.steps", thoughts)}</span>}
      {skills.length > 0 && (
        <div className="rsn-summary-skills row">
          {skills.map((s) => {
            const active = view.skillName.toLowerCase() === s.name.toLowerCase();
            const skillType = s.skillType || 1;
            return (
              <button
                key={s.name}
                type="button"
                className={`rsn-skill-chip ${active ? "is-active" : ""} ${s.failures > 0 ? "is-failed" : ""}`}
                aria-pressed={active}
                title={skillChipTitle(s)}
                onClick={() => onChange((v) => ({ ...v, skillName: active ? "" : s.name }))}
              >
                <span>{s.name}</span>
                <span className={`rsn-skill-type is-type-${skillType}`} data-skill-type={skillType}>
                  {skillType}
                </span>
              </button>
            );
          })}
        </div>
      )}
      {routing && routing.byTier.length > 0 && (
        <div className="rsn-summary-tiers row">
          {routing.byTier.map((tu) => {
            const active = view.tier.toLowerCase() === tu.tier.toLowerCase();
            return (
              <button
                key={tu.tier}
                type="button"
                className={`rsn-tier-chip is-tier-${tu.tier} ${active ? "is-active" : ""}`}
                aria-pressed={active}
                onClick={() => onChange((v) => ({ ...v, tier: active ? "" : tu.tier }))}
              >
                {t("desktop.reasoning.tier_count", { tier: tierLabel(tu.tier), count: tu.usage?.calls ?? 0 })}
              </button>
            );
          })}
          {routing.escalations > 0 && (
            <button
              type="button"
              className={`rsn-tier-chip is-escalated ${view.tier === "escalated" ? "is-active" : ""}`}
              aria-pressed={view.tier === "escalated"}
              onClick={() => onChange((v) => ({ ...v, tier: v.tier === "escalated" ? "" : "escalated" }))}
            >
              {tn("desktop.reasoning.escalations", routing.escalations)}
            </button>
          )}
        </div>
      )}
      {!summary && <span className="spacer" aria-hidden="true" />}
      {summary?.usage && summary.usage.calls > 0 && (
        <span className="rsn-chip" title={t("desktop.reasoning.cost_estimated")}>
          {cost(summary.usage.costUsd, summary.usage.priced)}
        </span>
      )}
      {globalTotals && globalTotals.calls > 0 && (
        <span className="rsn-chip" title={t("desktop.reasoning.cost_estimated")}>
          {cost(globalTotals.costUsd, globalTotals.priced)}
        </span>
      )}
    </div>
  );
}
