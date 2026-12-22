/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from "react";
import { Background, Controls, MiniMap, ReactFlow, type Node, type ReactFlowInstance } from "@xyflow/react";
import "@xyflow/react/dist/style.css";
import {
  mdiAlertCircleOutline,
  mdiArrowCollapseAll,
  mdiArrowExpandAll,
  mdiChevronLeft,
  mdiChevronRight,
  mdiCrosshairsGps,
  mdiFilterOutline,
  mdiGraphOutline,
} from "@mdi/js";
import { Button, Drawer, Icon, IconButton, Segmented } from "@blitz/webui";
import { sessions } from "../api";
import { message } from "../errors";
import type { GetReasoningResponse } from "../gen/blitz/v1/session_pb";
import { t, tn } from "../i18n";
import { nodeTypes } from "./ReasoningCards";
import { ReasoningDetail } from "./ReasoningDetail";
import { ReasoningFilterBar } from "./ReasoningFilterBar";
import { ReasoningSummary, type GlobalTotals } from "./ReasoningSummary";
import { isOpen, layoutReasoning, liveId, readingOrder, type CardData, type GraphScope, type GraphView } from "./reasoningGraph";
import {
  countActiveFilters,
  extractFacets,
  loadReasoningView,
  resetReasoningFilters,
  saveReasoningView,
  type StoredReasoningView,
} from "./reasoningView";
import "./reasoning.css";

/** How often a running turn's graph is asked for again, at most. */
export const refreshMs = 700;

/**
 * The Reasoning view (spec_066_reasoning): a session's turns as graphs of
 * their model calls, the reasoning each shared, the skills and tools it
 * applied and the sub-agents it asked, drawn as the turn runs. It fills the
 * drawer under the top menu, which stays usable.
 */
export function ReasoningDrawer({
  dir,
  sessionId,
  running,
  activity,
  live,
  initialScope,
  onShowInChat,
  onClose,
}: {
  dir: string;
  sessionId: string;
  running: boolean;
  /** Changes as the conversation does (its entries), so a running turn's graph is asked for again. */
  activity: number;
  /** The live call's streamed reasoning while a turn runs ("" before any); undefined when idle. */
  live?: string;
  /** Optional scope override when opened from a specific action (e.g., Session Manager "View reasoning"). */
  initialScope?: GraphScope;
  onShowInChat: (turn: number) => void;
  onClose: () => void;
}) {
  const [data, setData] = useState<GetReasoningResponse>();
  const [error, setError] = useState("");
  const [asked, setAsked] = useState<number>();
  const [follow, setFollow] = useState(true);
  const [stored, setStored] = useState<StoredReasoningView>(() => {
    const base = loadReasoningView();
    return initialScope ? { ...base, scope: initialScope } : base;
  });
  const [filtersOpen, setFiltersOpen] = useState(true);
  const [toggled, setToggled] = useState<ReadonlySet<string>>(new Set());
  const [selected, setSelected] = useState("");
  const flow = useRef<ReactFlowInstance<Node<CardData>> | null>(null);
  const shownTurn = data && data.turn >= 0 ? data.turn : undefined;
  const isGlobal = stored.scope === "global";

  useEffect(() => {
    if (!initialScope) return;
    setStored((prev) => (prev.scope === initialScope ? prev : { ...prev, scope: initialScope }));
  }, [initialScope]);

  const updateView = useCallback((updater: (prev: StoredReasoningView) => StoredReasoningView) => {
    setStored((prev) => {
      const next = updater(prev);
      saveReasoningView(next);
      return next;
    });
  }, []);

  // The graph, asked for again as the conversation changes; at most every refreshMs while it runs.
  const last = useRef(0);
  useEffect(() => {
    if (!sessionId) return;
    let gone = false;
    const wait = running ? Math.max(0, last.current + refreshMs - Date.now()) : 0;
    const timer = window.setTimeout(async () => {
      last.current = Date.now();
      try {
        const r = await sessions.getReasoning({
          workspace: dir,
          sessionId,
          turn: isGlobal || follow ? undefined : asked,
          global: isGlobal,
        });
        if (gone) return;
        setData(r);
        setError("");
      } catch (e) {
        if (!gone) setError(message(e));
      }
    }, wait);
    return () => {
      gone = true;
      window.clearTimeout(timer);
    };
  }, [dir, sessionId, running, activity, asked, follow, isGlobal]);

  // A new turn or scope starts with its own folds and nothing selected.
  useEffect(() => {
    setToggled(new Set());
    setSelected("");
  }, [shownTurn, sessionId, stored.scope]);

  const following = follow && running;
  const view: GraphView = useMemo(
    () => ({
      scope: stored.scope,
      preset: stored.preset,
      kinds: stored.kinds,
      skillTypes: new Set(stored.skillTypes),
      skillName: stored.skillName,
      agent: stored.agent,
      tier: stored.tier,
      onlyFailed: stored.onlyFailed,
      query: stored.query,
      toggled,
      live: following && live !== undefined ? live : undefined,
    }),
    [stored, toggled, following, live],
  );

  const laid = useMemo(() => layoutReasoning(data?.nodes ?? [], view, (shownTurn ?? 0) + 1), [data, view, shownTurn]);
  const nodes = useMemo(() => laid.nodes.map((n) => (n.id === selected ? { ...n, selected: true } : n)), [laid, selected]);
  const order = useMemo(() => readingOrder(laid), [laid]);
  const node = data?.nodes.find((n) => n.id === selected);
  const facets = useMemo(() => extractFacets(data), [data]);
  const activeFilterCount = useMemo(() => countActiveFilters(stored), [stored]);

  // Each turn's canvas fits itself when it's shown (its key); while
  // following, the view keeps the newest card in sight.
  useEffect(() => {
    const f = flow.current;
    if (!f || !following || !laid.nodes.length) return;
    const end = laid.nodes.reduce((a, b) => (b.position.y > a.position.y ? b : a));
    void f.setCenter(end.position.x + (end.width ?? 0) / 2, end.position.y + (end.height ?? 0) / 2, { zoom: Math.max(f.getZoom(), 0.75), duration: 240 });
  }, [laid, following]);

  const choose = (turn: number) => {
    setFollow(turn === (data?.turns.length ?? 1) - 1);
    setAsked(turn);
  };

  const foldAll = (open: boolean) => {
    const list = data?.nodes ?? [];
    const turnNodes = list.filter((n) => n.kind === "turn");
    const turnCount = turnNodes.length || 1;
    const lastTurnId = turnNodes[turnNodes.length - 1]?.id;
    const next = new Set<string>();
    for (const n of list) {
      if (n.kind === "call" || n.kind === "agent" || (isGlobal && n.kind === "turn")) {
        const def = isOpen(n, new Set(), turnCount, n.id === lastTurnId);
        if (def !== open) next.add(n.id);
      }
    }
    setToggled(next);
  };

  // A sub-agent opened: the view moves to show it and its calls.
  const [focus, setFocus] = useState("");
  const toggle = useCallback(
    (id: string) => {
      const n = data?.nodes.find((x) => x.id === id);
      if (n?.kind === "agent" && !isOpen(n, toggled)) setFocus(id);
      setToggled((s) => (s.has(id) ? new Set([...s].filter((x) => x !== id)) : new Set([...s, id])));
    },
    [data, toggled],
  );

  useEffect(() => {
    if (!focus || !flow.current) return;
    const ids = new Set([focus]);
    for (const n of data?.nodes ?? []) if (ids.has(n.parent)) ids.add(n.id);
    const shown = laid.nodes.filter((n) => ids.has(n.id)).map((n) => ({ id: n.id }));
    void flow.current.fitView({ nodes: shown, padding: 0.2, maxZoom: 1, duration: 300 });
    setFocus("");
  }, [focus, laid, data]);

  const center = (id: string) => {
    const n = laid.nodes.find((x) => x.id === id);
    if (n && flow.current) void flow.current.setCenter(n.position.x + (n.width ?? 0) / 2, n.position.y + (n.height ?? 0) / 2, { zoom: flow.current.getZoom(), duration: 200 });
  };

  const move = (step: number) => {
    if (!order.length) return;
    const i = order.indexOf(selected);
    const next = order[Math.min(order.length - 1, Math.max(0, i < 0 ? 0 : i + step))];
    if (next === liveId) return;
    setSelected(next);
    center(next);
  };

  const turns = data?.turns ?? [];
  const summary = !isGlobal && shownTurn !== undefined ? turns[shownTurn] : undefined;
  const globalTotals = useMemo((): GlobalTotals | undefined => {
    if (!isGlobal || !turns.length) return undefined;
    let calls = 0;
    let thoughts = 0;
    let costUsd = 0;
    let priced = false;
    for (const x of turns) {
      calls += x.calls;
      thoughts += x.thoughts;
      if (x.usage) {
        costUsd += x.usage.costUsd;
        if (x.usage.priced) priced = true;
      }
    }
    return { turns: turns.length, calls, thoughts, costUsd, priced };
  }, [isGlobal, turns]);

  const scopeOptions: { value: GraphScope; label: string }[] = [
    { value: "turn", label: t("desktop.reasoning.scope.turn") },
    { value: "global", label: t("desktop.reasoning.scope.global") },
  ];

  const header = (
    <>
      <Segmented<GraphScope>
        small
        value={stored.scope}
        options={scopeOptions}
        label={t("desktop.reasoning.scope")}
        onChange={(scope) => updateView((v) => ({ ...v, scope }))}
      />
      {!isGlobal && (
        <div className="rsn-turns row">
          <IconButton icon={mdiChevronLeft} small label={t("desktop.reasoning.prev")} disabled={!shownTurn} onClick={() => choose((shownTurn ?? 0) - 1)} />
          <select className="select rsn-turn-select" aria-label={t("desktop.reasoning.turn")} value={shownTurn ?? ""} disabled={!turns.length} onChange={(e) => choose(Number(e.target.value))}>
            {turns.map((x) => (
              <option key={x.index} value={x.index}>
                {x.skills > 0
                  ? t("desktop.reasoning.turn_option_skills", { n: x.index + 1, prompt: x.prompt || "…", skills: tn("desktop.reasoning.skills_count", x.skills) })
                  : t("desktop.reasoning.turn_option", { n: x.index + 1, prompt: x.prompt || "…" })}
              </option>
            ))}
          </select>
          <IconButton icon={mdiChevronRight} small label={t("desktop.reasoning.next")} disabled={shownTurn === undefined || shownTurn >= turns.length - 1} onClick={() => choose((shownTurn ?? 0) + 1)} />
        </div>
      )}
      <span className="spacer" aria-hidden="true" />
      <IconButton
        icon={mdiFilterOutline}
        small
        selected={filtersOpen || activeFilterCount > 0}
        label={t("desktop.reasoning.filters")}
        onClick={() => setFiltersOpen((o) => !o)}
      />
      <span className="rsn-head-line" aria-hidden="true" />
      <IconButton icon={mdiArrowExpandAll} small label={t("desktop.reasoning.expand_all")} onClick={() => foldAll(true)} />
      <IconButton icon={mdiArrowCollapseAll} small label={t("desktop.reasoning.collapse_all")} onClick={() => foldAll(false)} />
      <IconButton
        icon={mdiCrosshairsGps}
        small
        selected={follow}
        label={t("desktop.reasoning.follow")}
        onClick={() => (follow ? setFollow(false) : isGlobal ? setFollow(true) : choose(turns.length - 1))}
        disabled={!turns.length}
      />
      <span className="rsn-head-line" aria-hidden="true" />
    </>
  );

  const empty = !sessionId || (data && !turns.length);
  const filteredOut = !empty && (data?.nodes.length ?? 0) > 0 && laid.nodes.length === 0;

  return (
    <Drawer title={t("desktop.reasoning")} icon={mdiGraphOutline} onClose={onClose} className="reasoning-drawer" headerActions={header}>
      {filtersOpen && !empty && (
        <ReasoningFilterBar view={stored} facets={facets} onChange={updateView} onReset={() => updateView(resetReasoningFilters)} />
      )}
      <ReasoningSummary
        summary={summary}
        globalTotals={globalTotals}
        skills={data?.skills ?? []}
        routing={data?.routing}
        view={stored}
        onChange={updateView}
      />
      {error && (
        <div className="card error row" role="alert">
          <Icon path={mdiAlertCircleOutline} />
          <span className="spacer">{error}</span>
        </div>
      )}
      {data?.cut && (
        <div className="card warn row">
          <Icon path={mdiAlertCircleOutline} />
          <span className="spacer">{t(data.global ? "desktop.reasoning.cut_global" : "desktop.reasoning.cut")}</span>
        </div>
      )}
      {empty ? (
        <div className="rsn-empty">
          <Icon path={mdiGraphOutline} size="lg" />
          <span className="t-title">{t("desktop.reasoning.empty_title")}</span>
          <span className="muted">{t("desktop.reasoning.empty")}</span>
        </div>
      ) : (
        <div className="rsn-body">
          <div
            className="rsn-canvas"
            tabIndex={0}
            aria-label={t("desktop.reasoning.canvas")}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown" || e.key === "j") (e.preventDefault(), move(1));
              else if (e.key === "ArrowUp" || e.key === "k") (e.preventDefault(), move(-1));
              else if ((e.key === "Enter" || e.key === " ") && selected) {
                const n = data?.nodes.find((x) => x.id === selected);
                if (n && (n.kind === "call" || n.kind === "agent" || (isGlobal && n.kind === "turn"))) (e.preventDefault(), toggle(selected));
              }
            }}
          >
            {filteredOut ? (
              <div className="rsn-empty rsn-filter-empty">
                <Icon path={mdiFilterOutline} size="lg" />
                <span className="muted">{t("desktop.reasoning.filter.no_matches")}</span>
                <Button small variant="tonal" onClick={() => updateView(resetReasoningFilters)}>
                  {t("desktop.reasoning.filter.reset")}
                </Button>
              </div>
            ) : (
              <ReactFlow<Node<CardData>>
                key={`${sessionId}:${stored.scope}:${isGlobal ? "all" : shownTurn}`}
                fitView
                fitViewOptions={{ padding: 0.12, maxZoom: 1, minZoom: 0.3 }}
                nodes={nodes}
                edges={laid.edges}
                nodeTypes={nodeTypes}
                nodesDraggable={false}
                nodesConnectable={false}
                edgesFocusable={false}
                onlyRenderVisibleElements
                minZoom={0.15}
                maxZoom={1.6}
                colorMode={document.documentElement.dataset.theme === "dark" ? "dark" : "light"}
                onInit={(f: ReactFlowInstance<Node<CardData>>) => (flow.current = f)}
                onNodeClick={(e: ReactMouseEvent, n: Node<CardData>) => {
                  const fold = (e.target as HTMLElement).closest<HTMLElement>("[data-toggle]")?.dataset.toggle;
                  if (fold) return toggle(fold);
                  if (n.id !== liveId) setSelected(n.id);
                }}
                onPaneClick={() => setSelected("")}
                onMoveStart={(e: MouseEvent | TouchEvent | null) => e && following && setFollow(false)}
                proOptions={{ hideAttribution: true }}
              >
                <Background gap={24} />
                <MiniMap pannable zoomable position="top-right" className="rsn-minimap" style={{ width: 168, height: 112 }} nodeClassName={(n) => `rsn-mini is-${(n.data as CardData).kind}`} />
                <Controls showInteractive={false} position="bottom-left" />
              </ReactFlow>
            )}
          </div>
          <ReasoningDetail node={node} turn={shownTurn} onShowInChat={onShowInChat} onClose={() => setSelected("")} />
        </div>
      )}
    </Drawer>
  );
}
