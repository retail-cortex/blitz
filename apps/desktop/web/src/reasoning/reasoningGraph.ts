/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import type { Edge, Node } from "@xyflow/react";
import type { JsonObject } from "@bufbuild/protobuf";
import type { ReasoningNode } from "../gen/blitz/v1/session_pb";

/*
 * The reasoning graph's layout (spec_066_reasoning RSN-10, RSN-16, RSN-17):
 * turns read top to bottom as the chat does. Each turn's model calls make a
 * spine; each call's steps of reasoning stand to its left, and the skills,
 * tools, sub-agents and words it chose stand to its right. Prompt-attached
 * skills sit to the right of their turn card before Call 1. An open
 * sub-agent draws its own spine further right, under it.
 */

/** A card's kind: a node's, or the live one while a call is thinking. */
export type CardKind = "turn" | "call" | "thought" | "tool" | "skill" | "agent" | "text" | "live";

/** Whether the graph draws a single turn or the whole session. */
export type GraphScope = "turn" | "global";

/** One-click filter view presets for the reasoning graph. */
export type GraphPreset = "all" | "routing" | "skills" | "failures";

/** Skill capability types: 1 (SKILL.md), 2 (+references), 3 (+scripts). */
export type SkillTypeNum = 1 | 2 | 3;

/** Visibility toggles for non-spine node kinds. */
export interface GraphKinds {
  thoughts: boolean;
  skills: boolean;
  tools: boolean;
  agents: boolean;
  words: boolean;
}

/** Each kind's card size, fixed so the layout needn't measure. */
export const cardSize: Record<CardKind, { w: number; h: number }> = {
  turn: { w: 360, h: 100 },
  call: { w: 280, h: 76 },
  thought: { w: 280, h: 84 },
  tool: { w: 260, h: 64 },
  skill: { w: 276, h: 74 },
  agent: { w: 260, h: 76 },
  text: { w: 280, h: 84 },
  live: { w: 260, h: 76 },
};

const gapX = 56;
const gapY = 14;
const rowGap = 36;
const turnGap = 48;

const tierOrder: Record<string, number> = { lightweight: 0, mid: 1, frontier: 2 };

/** What's drawn: scope, preset, kinds, facets, folds, and the live call's text while one thinks. */
export interface GraphView {
  scope: GraphScope;
  preset: GraphPreset;
  kinds: GraphKinds;
  skillTypes: ReadonlySet<SkillTypeNum>;
  skillName: string;
  agent: string;
  tier: string;
  onlyFailed: boolean;
  query: string;
  /** Nodes the person opened or folded, against each kind's default (a call's steps open, a sub-agent's calls folded). */
  toggled: ReadonlySet<string>;
  /** The live call's streamed reasoning, or "" while it works without it; undefined when nothing runs. */
  live?: string;
}

/** Result of evaluating preset and facet filters on a reasoning node list. */
export interface FilterResult {
  visibleIds: ReadonlySet<string>;
  matchedIds: ReadonlySet<string>;
  autoOpenIds: ReadonlySet<string>;
}

/** What a card shows. */
export type CardData = {
  kind: CardKind;
  node?: ReasoningNode;
  /** Its steps of reasoning (a call), its calls (a sub-agent), or its calls (a turn in global mode). */
  inside: number;
  open: boolean;
  /** The live call's text. */
  live?: string;
  /** Its turn's number, from 1 (the turn's card). */
  turn?: number;
  /** Whether the graph is in global multi-turn mode. */
  global?: boolean;
  /** Whether the node directly matched an active filter or search query. */
  matched?: boolean;
  /** Distinct skill count in this turn (on turn cards). */
  turnSkills?: number;
  /** Distinct tiers used in this turn (on turn cards). */
  turnTiers?: string[];
};

/** A laid-out graph. */
export interface Laid {
  nodes: Node<CardData>[];
  edges: Edge[];
}

/** The live card's ID. */
export const liveId = "live";

/** Default GraphKinds with every non-spine kind enabled. */
export function defaultGraphKinds(): GraphKinds {
  return { thoughts: true, skills: true, tools: true, agents: true, words: true };
}

/** Creates a default GraphView with optional overrides. */
export function defaultGraphView(overrides: Partial<GraphView> = {}): GraphView {
  return {
    scope: "turn",
    preset: "all",
    kinds: defaultGraphKinds(),
    skillTypes: new Set<SkillTypeNum>(),
    skillName: "",
    agent: "",
    tier: "",
    onlyFailed: false,
    query: "",
    toggled: new Set<string>(),
    ...overrides,
  };
}

/** Whether any narrowing preset or facet filter is active on view. */
export function hasActiveFilters(view: GraphView): boolean {
  return (
    view.preset !== "all" ||
    view.skillTypes.size > 0 ||
    view.skillName.trim() !== "" ||
    view.agent.trim() !== "" ||
    view.tier.trim() !== "" ||
    view.onlyFailed ||
    view.query.trim() !== ""
  );
}

/** Whether n is open by default: calls open, sub-agents folded, turns open when <= 5 or last turn. */
export function isOpen(n: ReasoningNode, toggled: ReadonlySet<string>, turnCount = 1, isLastTurn = true): boolean {
  const base = n.kind === "agent" ? false : n.kind === "turn" ? turnCount <= 5 || isLastTurn : true;
  return base !== toggled.has(n.id);
}

const argKeys = ["path", "file_path", "command", "query", "pattern", "url", "agent_name", "skill_name", "skill", "script", "name", "directory", "sql"];

/** A tool or skill call's arguments in a few words: its path, command, skill, or first text. */
export function argSummary(args: JsonObject | undefined, max = 60): string {
  if (!args) return "";
  const pick = argKeys.map((k) => args[k]).find((v) => typeof v === "string" && v.trim()) ?? Object.values(args).find((v) => typeof v === "string" && v.trim());
  const s = typeof pick === "string" ? pick.replace(/\s+/g, " ").trim() : "";
  return s.length > max ? `${s.slice(0, max - 1)}…` : s;
}

function kindEnabled(kind: string, kinds: GraphKinds): boolean {
  switch (kind) {
    case "thought":
      return kinds.thoughts;
    case "skill":
      return kinds.skills;
    case "tool":
      return kinds.tools;
    case "agent":
      return kinds.agents;
    case "text":
      return kinds.words;
    default:
      return true;
  }
}

function matchesSearch(n: ReasoningNode, q: string): boolean {
  const fields = [n.title, n.text, n.tool, n.model, n.provider, n.author, n.skillName, n.skillAction, n.tier, n.effort, n.routingNote, argSummary(n.args, 200)];
  return fields.some((f) => f && f.toLowerCase().includes(q));
}

/**
 * Evaluates preset and facet filters on reasoning nodes while retaining every
 * ancestor spine node (turn, call, agent) along paths to matching nodes so
 * the call stack stays connected with zero orphaned cards.
 */
export function filterReasoningNodes(list: ReasoningNode[], view: GraphView): FilterResult {
  const byId = new Map<string, ReasoningNode>();
  for (const n of list) byId.set(n.id, n);

  const ancestorsOf = (n: ReasoningNode): ReasoningNode[] => {
    const chain: ReasoningNode[] = [];
    const seen = new Set<string>([n.id]);
    let cur = n.parent ? byId.get(n.parent) : undefined;
    while (cur && !seen.has(cur.id)) {
      seen.add(cur.id);
      chain.push(cur);
      cur = cur.parent ? byId.get(cur.parent) : undefined;
    }
    return chain;
  };

  const hasHiddenAgentAncestor = (ancestors: ReasoningNode[]): boolean =>
    !view.kinds.agents && ancestors.some((a) => a.kind === "agent");

  const effectiveTier = (n: ReasoningNode, ancestors: ReasoningNode[]): string => {
    if (n.tier) return n.tier;
    const callAnc = ancestors.find((a) => a.kind === "call" || a.kind === "agent");
    return callAnc?.tier ?? "";
  };

  const effectiveEscalated = (n: ReasoningNode, ancestors: ReasoningNode[]): boolean => {
    if (n.escalated) return true;
    const callAnc = ancestors.find((a) => a.kind === "call" || a.kind === "agent");
    return Boolean(callAnc?.escalated);
  };

  const visibleIds = new Set<string>();
  const matchedIds = new Set<string>();
  const autoOpenIds = new Set<string>();

  const skillName = view.skillName.trim().toLowerCase();
  const agentFilter = view.agent.trim().toLowerCase();
  const tierFilter = view.tier.trim().toLowerCase();
  const query = view.query.trim().toLowerCase();
  const hasFacet = view.skillTypes.size > 0 || skillName !== "" || agentFilter !== "" || tierFilter !== "" || view.onlyFailed || query !== "";
  const narrowing = view.preset !== "all" || hasFacet;

  if (!narrowing) {
    for (const n of list) {
      if (!kindEnabled(n.kind, view.kinds)) continue;
      if (hasHiddenAgentAncestor(ancestorsOf(n))) continue;
      visibleIds.add(n.id);
    }
    return { visibleIds, matchedIds, autoOpenIds };
  }

  const retainWithAncestors = (n: ReasoningNode, ancestors: ReasoningNode[], markMatched: boolean) => {
    visibleIds.add(n.id);
    if (markMatched) matchedIds.add(n.id);
    for (const a of ancestors) {
      visibleIds.add(a.id);
      if (a.kind === "agent" || a.kind === "turn" || (a.kind === "call" && n.kind === "thought")) {
        autoOpenIds.add(a.id);
      }
    }
  };

  for (const n of list) {
    const ancestors = ancestorsOf(n);
    if (hasHiddenAgentAncestor(ancestors)) continue;

    // Preset kind filtering.
    if (view.preset === "routing") {
      if (n.kind !== "call" && n.kind !== "agent") continue;
      if (n.kind === "agent" && !view.kinds.agents) continue;
    } else if (view.preset === "skills") {
      if (n.kind !== "skill" || !view.kinds.skills) continue;
    } else if (view.preset === "failures") {
      if (n.kind !== "turn" && n.kind !== "call" && !kindEnabled(n.kind, view.kinds)) continue;
      const isFailureOrEscalation = n.status === "failed" || n.escalated || Boolean(n.routingNote);
      if (!isFailureOrEscalation) continue;
    } else {
      if (!kindEnabled(n.kind, view.kinds)) continue;
    }

    // Facet predicates (AND-composed).
    if (view.skillTypes.size > 0) {
      if (n.kind !== "skill" || !view.skillTypes.has(n.skillType as SkillTypeNum)) continue;
    }
    if (skillName) {
      if (n.kind !== "skill" || n.skillName.toLowerCase() !== skillName) continue;
    }
    if (agentFilter) {
      const matchesAgent = n.author.toLowerCase() === agentFilter || (n.kind === "agent" && n.title.toLowerCase() === agentFilter);
      if (!matchesAgent) continue;
    }
    if (tierFilter) {
      if (tierFilter === "escalated") {
        if (!effectiveEscalated(n, ancestors)) continue;
      } else if (effectiveTier(n, ancestors).toLowerCase() !== tierFilter) {
        continue;
      }
    }
    if (view.onlyFailed && n.status !== "failed") continue;
    if (query && !matchesSearch(n, query)) continue;

    // In routing preset without extra facets, keep all calls/agents visible
    // and highlight those carrying routing/escalation metadata.
    let markMatched = true;
    if (view.preset === "routing" && !hasFacet) {
      markMatched = Boolean(n.escalated || n.tier || n.routingNote);
    } else if (view.preset === "all" && tierFilter && !view.skillTypes.size && !skillName && !view.onlyFailed && !query) {
      markMatched = tierFilter === "escalated" ? n.escalated : n.tier.toLowerCase() === tierFilter;
    }

    retainWithAncestors(n, ancestors, markMatched);
  }

  return { visibleIds, matchedIds, autoOpenIds };
}

/** Lays out one turn's or a full session's nodes (GetReasoning's, in order) as view asks. */
export function layoutReasoning(list: ReasoningNode[], view: GraphView, turnNumber: number): Laid {
  const filter = filterReasoningNodes(list, view);
  const allKids = new Map<string, ReasoningNode[]>();
  const visKids = new Map<string, ReasoningNode[]>();
  for (const n of list) {
    const ak = allKids.get(n.parent) ?? [];
    ak.push(n);
    allKids.set(n.parent, ak);
    if (filter.visibleIds.has(n.id)) {
      const vk = visKids.get(n.parent) ?? [];
      vk.push(n);
      visKids.set(n.parent, vk);
    }
  }

  const nodes: Node<CardData>[] = [];
  const edges: Edge[] = [];
  const visibleChildrenOf = (id: string) => visKids.get(id) ?? [];
  const allChildrenOf = (id: string) => allKids.get(id) ?? [];

  const place = (kind: CardKind, x: number, y: number, data: Omit<CardData, "kind">, id?: string) => {
    const s = cardSize[kind];
    const nodeId = id ?? data.node!.id;
    nodes.push({
      id: nodeId,
      type: "card",
      position: { x, y },
      data: { kind, matched: filter.matchedIds.has(nodeId), ...data },
      width: s.w,
      height: s.h,
      draggable: false,
      connectable: false,
    });
  };

  // The spine's links step straight down; links to the sides curve.
  const link = (from: string, to: string, kind: string, sourceHandle: string, targetHandle: string, extra: Partial<Edge> = {}) =>
    edges.push({
      id: `${from}-${to}`,
      source: from,
      target: to,
      sourceHandle,
      targetHandle,
      type: sourceHandle === "b" ? "smoothstep" : "default",
      className: `rsn-link is-${kind}`,
      focusable: false,
      ...extra,
    });

  const nodeOpen = (n: ReasoningNode, defaultOpen: boolean) => {
    const base = filter.autoOpenIds.has(n.id) ? true : defaultOpen;
    return base !== view.toggled.has(n.id);
  };

  // Compute turn-level skill count and distinct tiers from all descendants of a turn.
  const turnStats = (turnId: string): { skills: number; tiers: string[] } => {
    const skillNames = new Set<string>();
    const tiers = new Set<string>();
    const stack = [...allChildrenOf(turnId)];
    while (stack.length) {
      const cur = stack.pop()!;
      if (cur.kind === "skill" && (cur.skillName || cur.title)) skillNames.add(cur.skillName || cur.title);
      if ((cur.kind === "call" || cur.kind === "agent") && cur.tier) tiers.add(cur.tier);
      for (const ch of allChildrenOf(cur.id)) stack.push(ch);
    }
    return {
      skills: skillNames.size,
      tiers: [...tiers].sort((a, b) => (tierOrder[a] ?? 9) - (tierOrder[b] ?? 9) || a.localeCompare(b)),
    };
  };

  // A spine of calls from (x, y): returns its bottom and its last call.
  const spine = (parent: string, x: number, y: number, depth: number): { bottom: number; last?: string } => {
    let prev = "";
    let bottom = y;
    for (const c of visibleChildrenOf(parent).filter((n) => n.kind === "call")) {
      const inner = visibleChildrenOf(c.id);
      const steps = inner.filter((n) => n.kind === "thought");
      const open = nodeOpen(c, true);
      place("call", x, y, { node: c, inside: steps.length, open });
      if (prev) link(prev, c.id, "next", "b", "t");
      prev = c.id;

      let left = y;
      if (open && view.kinds.thoughts) {
        const lx = x - gapX - cardSize.thought.w;
        for (const s of steps) {
          place("thought", lx, left, { node: s, inside: 0, open: false });
          link(c.id, s.id, "thought", "l-out", "r-in");
          left += cardSize.thought.h + gapY;
        }
      }

      let right = y;
      const rx = x + cardSize.call.w + gapX;
      for (const r of inner) {
        const kind = r.kind as CardKind;
        if (kind === "thought" || kind === "call" || kind === "turn" || !(kind in cardSize)) continue;
        const calls = kind === "agent" ? visibleChildrenOf(r.id).filter((n) => n.kind === "call") : [];
        const agentOpen = kind === "agent" && nodeOpen(r, false) && depth < 3;
        place(kind, rx, right, { node: r, inside: calls.length, open: agentOpen });
        link(c.id, r.id, r.status === "failed" ? "failed" : kind, "r-out", "l-in");
        let end = right + cardSize[kind].h;
        if (agentOpen && calls.length) {
          const nx = rx + cardSize.agent.w + gapX + cardSize.thought.w + gapX;
          const ny = right + cardSize.agent.h / 2 + 28;
          const sub = spine(r.id, nx, ny, depth + 1);
          link(r.id, calls[0].id, "agent", "r-out", "t");
          end = Math.max(end, sub.bottom);
        }
        right = end + gapY;
      }

      bottom = Math.max(y + cardSize.call.h, left - gapY, right - gapY);
      y = bottom + rowGap;
    }
    return { bottom, last: prev || undefined };
  };

  const turns = list.filter((n) => n.kind === "turn" && filter.visibleIds.has(n.id));
  if (!turns.length) return { nodes, edges };

  const spineX = cardSize.thought.w + gapX;
  const turnX = spineX + cardSize.call.w / 2 - cardSize.turn.w / 2;
  const turnSkillX = turnX + cardSize.turn.w + gapX;
  const isGlobal = view.scope === "global" || turns.length > 1;
  const allZeroIndex = turns.length > 1 && turns.every((t) => t.turnIndex === 0);

  let y = 0;
  let lastAnchor = "";
  let finalBottom = 0;

  for (let i = 0; i < turns.length; i++) {
    const turn = turns[i];
    const turnCalls = visibleChildrenOf(turn.id).filter((n) => n.kind === "call");
    const turnSkills = visibleChildrenOf(turn.id).filter((n) => n.kind === "skill");
    const defaultTurnOpen = !isGlobal || turns.length <= 5 || i === turns.length - 1;
    const turnOpen = isGlobal ? nodeOpen(turn, defaultTurnOpen) : true;
    const turnNum = isGlobal ? (allZeroIndex ? i + 1 : turn.turnIndex + 1) : turnNumber;
    const stats = turnStats(turn.id);

    place("turn", turnX, y, {
      node: turn,
      inside: turnCalls.length,
      open: turnOpen,
      turn: turnNum,
      global: isGlobal,
      turnSkills: stats.skills,
      turnTiers: stats.tiers,
    });
    if (lastAnchor) link(lastAnchor, turn.id, "turn-next", "b", "t");

    let turnBottom = y + cardSize.turn.h;
    let anchor = turn.id;

    if (turnOpen) {
      if (turnSkills.length) {
        let sy = y;
        for (const sk of turnSkills) {
          place("skill", turnSkillX, sy, { node: sk, inside: 0, open: false });
          link(turn.id, sk.id, sk.status === "failed" ? "failed" : "skill", "r-out", "l-in");
          sy += cardSize.skill.h + gapY;
        }
        turnBottom = Math.max(turnBottom, sy - gapY);
      }

      if (turnCalls.length) {
        link(turn.id, turnCalls[0].id, "next", "b", "t");
        const sub = spine(turn.id, spineX, turnBottom + rowGap, 0);
        turnBottom = sub.bottom;
        anchor = sub.last ?? turn.id;
      }
    }

    lastAnchor = anchor;
    finalBottom = turnBottom;
    y = turnBottom + turnGap;
  }

  if (view.live !== undefined && lastAnchor) {
    place("live", spineX, finalBottom + rowGap, { inside: 0, open: false, live: view.live }, liveId);
    link(lastAnchor, liveId, "live", "b", "t", { animated: true });
  }

  return { nodes, edges };
}

/** The node IDs in reading order (keyboard moves through them). */
export function readingOrder(laid: Laid): string[] {
  return [...laid.nodes].sort((a, b) => a.position.y - b.position.y || a.position.x - b.position.x).map((n) => n.id);
}

/** The last few lines of the live call's text, for its card. */
export function liveTail(text: string, max = 160): string {
  const s = text.replace(/\s+/g, " ").trim();
  return s.length > max ? `…${s.slice(s.length - max + 1)}` : s;
}
