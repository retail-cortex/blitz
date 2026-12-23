/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import {
  mdiAlertCircleOutline,
  mdiFilterRemoveOutline,
  mdiLightbulbOnOutline,
  mdiMagnify,
  mdiMessageTextOutline,
  mdiRobotOutline,
  mdiSchoolOutline,
  mdiWrenchOutline,
} from "@mdi/js";
import { Icon, IconButton } from "@blitz/webui";
import { t } from "../i18n";
import { skillTypeDescription, tierLabel } from "./ReasoningCards";
import type { GraphKinds, GraphPreset, SkillTypeNum } from "./reasoningGraph";
import { countActiveFilters, type ReasoningFacets, type StoredReasoningView } from "./reasoningView";

const presets: GraphPreset[] = ["all", "routing", "skills", "failures"];
const skillTypeNums: SkillTypeNum[] = [1, 2, 3];
const kindButtons: { key: keyof GraphKinds; icon: string; labelKey: string }[] = [
  { key: "thoughts", icon: mdiLightbulbOnOutline, labelKey: "desktop.reasoning.show_thoughts" },
  { key: "skills", icon: mdiSchoolOutline, labelKey: "desktop.reasoning.show_skills" },
  { key: "tools", icon: mdiWrenchOutline, labelKey: "desktop.reasoning.show_tools" },
  { key: "agents", icon: mdiRobotOutline, labelKey: "desktop.reasoning.show_agents" },
  { key: "words", icon: mdiMessageTextOutline, labelKey: "desktop.reasoning.show_words" },
];

/** Compact filter bar for the Reasoning drawer: presets, node-kind toggles, skill/agent/tier/status facets, and search. */
export function ReasoningFilterBar({
  view,
  facets,
  onChange,
  onReset,
}: {
  view: StoredReasoningView;
  facets: ReasoningFacets;
  onChange: (updater: (prev: StoredReasoningView) => StoredReasoningView) => void;
  onReset: () => void;
}) {
  const activeCount = countActiveFilters(view);
  const toggleSkillType = (num: SkillTypeNum) =>
    onChange((v) => {
      const has = v.skillTypes.includes(num);
      const next = has ? v.skillTypes.filter((x) => x !== num) : ([...v.skillTypes, num].sort() as SkillTypeNum[]);
      return { ...v, skillTypes: next };
    });

  const tierOptions = ["lightweight", "mid", "frontier", "escalated"];

  return (
    <div className="rsn-filter-bar" role="region" aria-label={t("desktop.reasoning.filters")}>
      <div className="rsn-filter-row">
        <div className="rsn-filter-presets" role="group" aria-label={t("desktop.reasoning.filters")}>
          {presets.map((p) => (
            <button
              key={p}
              type="button"
              className={`rsn-filter-pill ${view.preset === p ? "is-active" : ""}`}
              aria-pressed={view.preset === p}
              onClick={() => onChange((v) => ({ ...v, preset: p }))}
            >
              {t(`desktop.reasoning.preset.${p}`)}
            </button>
          ))}
        </div>
        <span className="rsn-filter-sep" aria-hidden="true" />
        <div className="rsn-filter-kinds row">
          {kindButtons.map((kb) => (
            <IconButton
              key={kb.key}
              icon={kb.icon}
              small
              selected={view.kinds[kb.key]}
              label={t(kb.labelKey)}
              onClick={() => onChange((v) => ({ ...v, kinds: { ...v.kinds, [kb.key]: !v.kinds[kb.key] } }))}
            />
          ))}
        </div>
        <span className="rsn-filter-sep" aria-hidden="true" />
        <div className="rsn-filter-facets">
          <div className="rsn-filter-types" role="group" aria-label={t("desktop.reasoning.filter.skill_type")}>
            {skillTypeNums.map((num) => {
              const active = view.skillTypes.includes(num);
              return (
                <button
                  key={num}
                  type="button"
                  className={`rsn-filter-type is-type-${num} ${active ? "is-active" : ""}`}
                  data-skill-type={num}
                  aria-pressed={active}
                  aria-label={t("desktop.reasoning.filter.skill_type_n", { n: num })}
                  title={skillTypeDescription(num)}
                  onClick={() => toggleSkillType(num)}
                >
                  {num}
                </button>
              );
            })}
          </div>
          {(facets.skills.length > 0 || view.skillName) && (
            <select
              className="select rsn-filter-select"
              aria-label={t("desktop.reasoning.filter.skill")}
              value={view.skillName}
              onChange={(e) => onChange((v) => ({ ...v, skillName: e.target.value }))}
            >
              <option value="">{t("desktop.reasoning.filter.all_skills")}</option>
              {facets.skills.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          )}
          {(facets.agents.length > 0 || view.agent) && (
            <select
              className="select rsn-filter-select"
              aria-label={t("desktop.reasoning.filter.agent")}
              value={view.agent}
              onChange={(e) => onChange((v) => ({ ...v, agent: e.target.value }))}
            >
              <option value="">{t("desktop.reasoning.filter.all_agents")}</option>
              {facets.agents.map((a) => (
                <option key={a} value={a}>
                  {a}
                </option>
              ))}
            </select>
          )}
          <select
            className="select rsn-filter-select"
            aria-label={t("desktop.reasoning.filter.tier")}
            value={view.tier}
            onChange={(e) => onChange((v) => ({ ...v, tier: e.target.value }))}
          >
            <option value="">{t("desktop.reasoning.filter.all_tiers")}</option>
            {tierOptions.map((tier) => (
              <option key={tier} value={tier}>
                {tierLabel(tier)}
              </option>
            ))}
          </select>
          <button
            type="button"
            className={`rsn-filter-pill is-failed-toggle ${view.onlyFailed ? "is-active" : ""}`}
            aria-pressed={view.onlyFailed}
            onClick={() => onChange((v) => ({ ...v, onlyFailed: !v.onlyFailed }))}
          >
            <Icon path={mdiAlertCircleOutline} size="sm" />
            <span>{t("desktop.reasoning.filter.only_failed")}</span>
          </button>
          <label className="rsn-filter-search">
            <Icon path={mdiMagnify} size="sm" />
            <input
              type="search"
              className="input rsn-filter-input"
              value={view.query}
              onChange={(e) => onChange((v) => ({ ...v, query: e.target.value }))}
              placeholder={t("desktop.reasoning.filter.search")}
              aria-label={t("desktop.reasoning.filter.search")}
            />
          </label>
          {activeCount > 0 && (
            <button type="button" className="rsn-filter-reset" onClick={onReset} title={t("desktop.reasoning.filter.active_count", { count: activeCount })}>
              <Icon path={mdiFilterRemoveOutline} size="sm" />
              <span>{t("desktop.reasoning.filter.reset")}</span>
              <span className="rsn-filter-badge">{activeCount}</span>
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
