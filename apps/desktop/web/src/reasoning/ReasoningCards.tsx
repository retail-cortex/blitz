/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { memo } from "react";
import { Handle, Position, type Node, type NodeProps } from "@xyflow/react";
import {
  mdiAccountOutline,
  mdiAlertCircleOutline,
  mdiCheckCircleOutline,
  mdiChevronDown,
  mdiChevronUp,
  mdiCreationOutline,
  mdiEyeOffOutline,
  mdiLightbulbOnOutline,
  mdiMessageTextOutline,
  mdiProgressClock,
  mdiRobotOutline,
  mdiSchoolOutline,
  mdiWrenchOutline,
} from "@mdi/js";
import { Icon } from "@blitz/webui";
import type { ReasoningNode } from "../gen/blitz/v1/session_pb";
import type { Usage } from "../gen/blitz/v1/turn_pb";
import { t, tn } from "../i18n";
import { cost, tokens } from "../workflowRuns";
import { argSummary, cardSize, liveTail, type CardData, type CardKind } from "./reasoningGraph";

/** Each kind's icon. */
export const kindIcons: Record<CardKind, string> = {
  turn: mdiAccountOutline,
  call: mdiCreationOutline,
  thought: mdiLightbulbOnOutline,
  tool: mdiWrenchOutline,
  skill: mdiSchoolOutline,
  agent: mdiRobotOutline,
  text: mdiMessageTextOutline,
  live: mdiCreationOutline,
};

/** A status's icon (ok, failed, running). */
export const statusIcons: Record<string, string> = { ok: mdiCheckCircleOutline, failed: mdiAlertCircleOutline, running: mdiProgressClock };

/** A duration in milliseconds, short: 820 ms, 4.2 s, 3m 10s. */
export function duration(ms: bigint | number): string {
  const v = Number(ms);
  if (v <= 0) return "";
  if (v < 1000) return `${v} ms`;
  const s = v / 1000;
  if (s < 60) return `${s < 10 ? s.toFixed(1) : Math.round(s)} s`;
  return `${Math.floor(s / 60)}m ${Math.round(s % 60)}s`;
}

/** A call's tokens in and out, with its reasoning's. */
export function tokenLine(u: Usage | undefined): string {
  if (!u || (!u.input && !u.output)) return "";
  const parts = [t("desktop.reasoning.tokens", { input: tokens(u.input), output: tokens(u.output) })];
  if (u.reasoning) parts.push(t("desktop.reasoning.reasoning_tokens", { n: tokens(u.reasoning) }));
  return parts.join(" · ");
}

/**
 * A card's preview of text: plain (no Markdown marks), going on from its
 * title when the text starts with it.
 */
export function preview(text: string, title: string): string {
  const plain = text.replace(/\*\*|__|`|^#+\s*/gm, "").trim();
  return plain.startsWith(title) ? plain.slice(title.length).replace(/^[\s:;,.\u2014-]+/, "") : plain;
}

/** A usage's estimated cost, or "" for none. */
export const costOf = (u: Usage | undefined) => (u && u.calls ? cost(u.costUsd, u.priced) : "");

const knownSkillActions = new Set(["activate", "mention", "command", "reference", "script"]);
const knownTiers = new Set(["lightweight", "mid", "frontier", "escalated"]);

/** Accessible description of a Skill Type (1, 2, or 3), noting meta skills when set. */
export function skillTypeDescription(skillType: number, meta = false): string {
  const clamped = skillType === 3 ? 3 : skillType === 2 ? 2 : 1;
  const desc = t(`desktop.reasoning.skill_type.${clamped}`);
  return meta ? t("desktop.reasoning.skill_type_meta", { desc }) : desc;
}

/** Localized label for a skill trigger action (activate, mention, command, reference, script). */
export function skillActionLabel(action: string): string {
  return knownSkillActions.has(action) ? t(`desktop.reasoning.skill_action.${action}`) : t("desktop.reasoning.skill_action.activate");
}

/** Localized label for a model-routing tier identifier. */
export function tierLabel(tier: string): string {
  const lower = tier.toLowerCase();
  return knownTiers.has(lower) ? t(`desktop.reasoning.tier.${lower}`) : tier;
}

/** Whether a Type 2 or Type 3 skill activation was only applied at a shallower depth. */
export function isUnderutilizedSkill(node: ReasoningNode | undefined): boolean {
  if (!node || node.kind !== "skill") return false;
  const isEntry = node.skillAction === "activate" || node.skillAction === "mention" || node.skillAction === "command" || !node.skillAction;
  return isEntry && node.skillType >= 2 && node.skillAppliedType > 0 && node.skillAppliedType < node.skillType;
}

/** Concise body text for a skill card showing action and artifact utilization. */
export function skillBodyText(node: ReasoningNode | undefined): string {
  if (!node) return "";
  const action = skillActionLabel(node.skillAction);
  if (node.skillAction === "reference" || node.skillAction === "script") {
    const detail = argSummary(node.args, 48);
    return detail ? `${action} · ${detail}` : action;
  }
  const parts = [action];
  if (node.refsAvailable > 0) parts.push(t("desktop.reasoning.skill_refs_short", { read: node.refsRead, avail: node.refsAvailable }));
  if (node.scriptsAvailable > 0) parts.push(t("desktop.reasoning.skill_scripts_short", { run: node.scriptsRun, avail: node.scriptsAvailable }));
  return parts.join(" · ");
}

const Handles = () => (
  <>
    <Handle type="target" position={Position.Top} id="t" isConnectable={false} />
    <Handle type="source" position={Position.Bottom} id="b" isConnectable={false} />
    <Handle type="source" position={Position.Left} id="l-out" isConnectable={false} />
    <Handle type="target" position={Position.Left} id="l-in" isConnectable={false} />
    <Handle type="source" position={Position.Right} id="r-out" isConnectable={false} />
    <Handle type="target" position={Position.Right} id="r-in" isConnectable={false} />
  </>
);

/** One card of the graph; open/fold is the card's own button (onToggle). */
export const ReasoningCard = memo(function ReasoningCard({ data, selected }: NodeProps<Node<CardData>>) {
  const { kind, node, inside, open } = data;
  const status = node?.status ?? "ok";
  const size = cardSize[kind];
  const meta: string[] = [];
  let title = node?.title ?? "";
  let body = "";
  const skillType = kind === "skill" ? (node?.skillType || 1) : 0;
  const underused = isUnderutilizedSkill(node);

  switch (kind) {
    case "turn":
      meta.push(tn("desktop.reasoning.calls", node?.usage?.calls ?? 0));
      if (data.turnSkills && data.turnSkills > 0) meta.push(tn("desktop.reasoning.skills_count", data.turnSkills));
      if (data.turnTiers && data.turnTiers.length > 0) meta.push(data.turnTiers.map(tierLabel).join(" → "));
      meta.push(duration(node?.durationMs ?? 0), costOf(node?.usage));
      break;
    case "call":
      title = node?.model || t("desktop.reasoning.call");
      if (node?.usage && (node.usage.input || node.usage.output)) meta.push(t("desktop.reasoning.tokens", { input: tokens(node.usage.input), output: tokens(node.usage.output) }));
      if (node?.effort) meta.push(t("desktop.reasoning.effort_tag", { effort: node.effort }));
      meta.push(duration(node?.durationMs ?? 0), costOf(node?.usage));
      break;
    case "thought":
    case "text":
      body = preview(node?.text ?? "", title);
      break;
    case "tool":
      body = argSummary(node?.args);
      break;
    case "skill":
      title = node?.skillName || node?.title || t("desktop.reasoning.kind.skill");
      body = skillBodyText(node);
      break;
    case "agent":
      meta.push(tn("desktop.reasoning.calls", node?.usage?.calls ?? 0), duration(node?.durationMs ?? 0), costOf(node?.usage));
      break;
    case "live":
      title = t("desktop.reasoning.thinking");
      body = liveTail(data.live ?? "") || t("desktop.reasoning.working");
      break;
  }

  const line = meta.filter(Boolean).join(" · ");
  const classes = [
    "rsn-card",
    `is-${kind}`,
    `is-${status}`,
    selected ? "selected" : "",
    node?.hidden ? "is-hidden" : "",
    data.matched ? "is-matched" : "",
    underused ? "is-underused" : "",
  ]
    .filter(Boolean)
    .join(" ");

  const toggles = (kind === "call" && inside > 0) || (kind === "agent" && inside > 0) || (kind === "turn" && Boolean(data.global) && inside > 0);
  const toggleTitle =
    kind === "turn"
      ? t(open ? "desktop.reasoning.fold_turn" : "desktop.reasoning.open_turn")
      : kind === "agent"
        ? t(open ? "desktop.reasoning.fold_agent" : "desktop.reasoning.open_agent")
        : t(open ? "desktop.reasoning.fold_steps" : "desktop.reasoning.open_steps");

  return (
    <div className={classes} style={{ width: size.w, height: size.h }} data-kind={kind}>
      <Handles />
      <div className="rsn-card-head">
        <span className="rsn-card-icon">
          <Icon path={kindIcons[kind]} size="sm" className={kind === "live" ? "pulse" : undefined} />
        </span>
        {kind === "turn" && <span className="rsn-card-kicker">{t("desktop.reasoning.turn_n", { n: data.turn ?? 1 })}</span>}
        {kind !== "turn" && <span className="rsn-card-title ellipsis">{title}</span>}
        {kind === "skill" && skillType > 0 && (
          <span className={`rsn-skill-type is-type-${skillType}`} data-skill-type={skillType} title={skillTypeDescription(skillType, node?.skillMeta)}>
            {skillType}
          </span>
        )}
        {(kind === "call" || kind === "agent") && node?.tier && (
          <span className={`rsn-tier-badge is-tier-${node.tier}`} title={t("desktop.reasoning.tier")}>
            {tierLabel(node.tier)}
          </span>
        )}
        {(kind === "call" || kind === "agent") && node?.escalated && (
          <span className="rsn-tier-badge is-escalated" title={node.routingNote || t("desktop.reasoning.escalated")}>
            {t("desktop.reasoning.escalated")}
          </span>
        )}
        {(kind === "call" || kind === "agent") && !node?.escalated && node?.routingNote && (
          <span className="rsn-tier-badge is-fallback" title={node.routingNote}>
            {t("desktop.reasoning.fallback")}
          </span>
        )}
        {(kind === "tool" || kind === "skill") && node?.durationMs ? <span className="rsn-card-took">{duration(node.durationMs)}</span> : null}
        {(kind === "tool" || kind === "skill" || kind === "agent" || kind === "turn") && status !== "ok" && (
          <span className={`rsn-status is-${status}`} title={t(`desktop.reasoning.status.${status}`)}>
            <Icon path={statusIcons[status] ?? mdiCheckCircleOutline} size="sm" className={status === "running" ? "pulse" : undefined} />
          </span>
        )}
        {node?.hidden && (
          <span className="rsn-status is-hidden" title={t("desktop.reasoning.hidden")}>
            <Icon path={mdiEyeOffOutline} size="sm" />
          </span>
        )}
        {toggles && (
          <button type="button" className="rsn-toggle nodrag" data-toggle={node?.id} aria-expanded={open} title={toggleTitle}>
            <span>{kind === "call" ? tn("desktop.reasoning.steps", inside) : tn("desktop.reasoning.calls_short", inside)}</span>
            <Icon path={open ? mdiChevronUp : mdiChevronDown} size="sm" />
          </button>
        )}
      </div>
      {kind === "turn" && <div className="rsn-card-prompt">{title}</div>}
      {body && <div className={`rsn-card-body ${kind === "tool" ? "mono" : ""}`}>{body}</div>}
      {underused && node && (
        <div className="rsn-card-meta">
          <span className="rsn-skill-underused">{t("desktop.reasoning.skill_underused", { applied: node.skillAppliedType, declared: node.skillType })}</span>
        </div>
      )}
      {!underused && line && <div className="rsn-card-meta ellipsis">{line}</div>}
    </div>
  );
});

/** The graph's one node type. */
export const nodeTypes = { card: ReasoningCard };
