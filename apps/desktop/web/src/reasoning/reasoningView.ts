/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import type { GetReasoningResponse } from "../gen/blitz/v1/session_pb";
import {
  defaultGraphKinds,
  type GraphKinds,
  type GraphPreset,
  type GraphScope,
  type SkillTypeNum,
} from "./reasoningGraph";

/** LocalStorage key for Reasoning view preferences. */
export const viewStorageKey = "blitz.reasoning.view";

const viewSchemaVersion = 2;

/** Persisted and interactive filter/scope state for the Reasoning drawer. */
export interface StoredReasoningView {
  scope: GraphScope;
  preset: GraphPreset;
  kinds: GraphKinds;
  skillTypes: SkillTypeNum[];
  skillName: string;
  agent: string;
  tier: string;
  onlyFailed: boolean;
  query: string;
}

const validScopes = new Set<GraphScope>(["turn", "global"]);
const validPresets = new Set<GraphPreset>(["all", "routing", "skills", "failures"]);
const validSkillTypes = new Set<number>([1, 2, 3]);
const validTiers = new Set<string>(["", "lightweight", "mid", "frontier", "escalated"]);

/** Default view state (Turn scope, All preset, every kind visible, no facet filters). */
export function defaultStoredView(): StoredReasoningView {
  return {
    scope: "turn",
    preset: "all",
    kinds: defaultGraphKinds(),
    skillTypes: [],
    skillName: "",
    agent: "",
    tier: "",
    onlyFailed: false,
    query: "",
  };
}

/** Loads view preferences from localStorage with safe schema-v2 migration and fallback. */
export function loadReasoningView(storage: Pick<Storage, "getItem"> | undefined = typeof localStorage !== "undefined" ? localStorage : undefined): StoredReasoningView {
  const fallback = defaultStoredView();
  if (!storage) return fallback;
  try {
    const raw = storage.getItem(viewStorageKey);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw) as Record<string, unknown>;
    if (!parsed || typeof parsed !== "object") return fallback;

    // Migrate legacy v1 shape ({ thoughts, tools, words }).
    if (parsed.v !== viewSchemaVersion) {
      return {
        ...fallback,
        kinds: {
          thoughts: typeof parsed.thoughts === "boolean" ? parsed.thoughts : true,
          skills: true,
          tools: typeof parsed.tools === "boolean" ? parsed.tools : true,
          agents: true,
          words: typeof parsed.words === "boolean" ? parsed.words : true,
        },
      };
    }

    const k = (parsed.kinds && typeof parsed.kinds === "object" ? parsed.kinds : {}) as Record<string, unknown>;
    const scope = typeof parsed.scope === "string" && validScopes.has(parsed.scope as GraphScope) ? (parsed.scope as GraphScope) : "turn";
    const preset = typeof parsed.preset === "string" && validPresets.has(parsed.preset as GraphPreset) ? (parsed.preset as GraphPreset) : "all";
    const tier = typeof parsed.tier === "string" && validTiers.has(parsed.tier) ? parsed.tier : "";
    const skillTypes = Array.isArray(parsed.skillTypes)
      ? ([...new Set(parsed.skillTypes.filter((x): x is SkillTypeNum => typeof x === "number" && validSkillTypes.has(x)))].sort() as SkillTypeNum[])
      : [];

    return {
      scope,
      preset,
      kinds: {
        thoughts: typeof k.thoughts === "boolean" ? k.thoughts : true,
        skills: typeof k.skills === "boolean" ? k.skills : true,
        tools: typeof k.tools === "boolean" ? k.tools : true,
        agents: typeof k.agents === "boolean" ? k.agents : true,
        words: typeof k.words === "boolean" ? k.words : true,
      },
      skillTypes,
      skillName: typeof parsed.skillName === "string" ? parsed.skillName : "",
      agent: typeof parsed.agent === "string" ? parsed.agent : "",
      tier,
      onlyFailed: typeof parsed.onlyFailed === "boolean" ? parsed.onlyFailed : false,
      query: typeof parsed.query === "string" ? parsed.query : "",
    };
  } catch {
    return fallback;
  }
}

/** Saves schema-versioned Reasoning view preferences to localStorage (ignoring private-mode errors). */
export function saveReasoningView(view: StoredReasoningView, storage: Pick<Storage, "setItem"> | undefined = typeof localStorage !== "undefined" ? localStorage : undefined): void {
  if (!storage) return;
  try {
    storage.setItem(viewStorageKey, JSON.stringify({ v: viewSchemaVersion, ...view }));
  } catch {
    // Private browsing or quota errors fall back cleanly to defaults.
  }
}

/** Counts active narrowing filters (preset + facets + hidden kinds) for the Reset badge. */
export function countActiveFilters(v: StoredReasoningView): number {
  let count = 0;
  if (v.preset !== "all") count++;
  if (v.skillTypes.length > 0) count++;
  if (v.skillName.trim()) count++;
  if (v.agent.trim()) count++;
  if (v.tier.trim()) count++;
  if (v.onlyFailed) count++;
  if (v.query.trim()) count++;
  if (!v.kinds.thoughts || !v.kinds.skills || !v.kinds.tools || !v.kinds.agents || !v.kinds.words) count++;
  return count;
}

/** Resets all presets, facets, and kind toggles while preserving the active scope. */
export function resetReasoningFilters(v: StoredReasoningView): StoredReasoningView {
  return { ...defaultStoredView(), scope: v.scope };
}

/** Available facet values derived from the active GetReasoningResponse. */
export interface ReasoningFacets {
  skills: string[];
  agents: string[];
  tiers: string[];
  hasEscalations: boolean;
}

const tierRank: Record<string, number> = { lightweight: 0, mid: 1, frontier: 2 };

/** Extracts sorted distinct skill names, agent names, and tiers from a reasoning response. */
export function extractFacets(data: GetReasoningResponse | undefined): ReasoningFacets {
  const skills = new Set<string>();
  const agents = new Set<string>();
  const tiers = new Set<string>();
  let hasEscalations = Boolean(data?.routing && data.routing.escalations > 0);

  for (const s of data?.skills ?? []) {
    if (s.name) skills.add(s.name);
    for (const a of s.agents) if (a) agents.add(a);
  }
  for (const t of data?.routing?.byTier ?? []) {
    if (t.tier) tiers.add(t.tier);
  }
  for (const n of data?.nodes ?? []) {
    if (n.kind === "skill" && (n.skillName || n.title)) skills.add(n.skillName || n.title);
    if (n.author && n.author !== "user") agents.add(n.author);
    if (n.kind === "agent" && n.title) agents.add(n.title);
    if (n.tier) tiers.add(n.tier);
    if (n.escalated) hasEscalations = true;
  }

  return {
    skills: [...skills].sort((a, b) => a.localeCompare(b)),
    agents: [...agents].sort((a, b) => a.localeCompare(b)),
    tiers: [...tiers].sort((a, b) => (tierRank[a] ?? 9) - (tierRank[b] ?? 9) || a.localeCompare(b)),
    hasEscalations,
  };
}
