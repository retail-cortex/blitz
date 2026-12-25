/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Recursive 4-way split editor container for the Content pane (Implements: DESK-14).
import { useEffect, useMemo, useRef, useState, type DragEvent, type KeyboardEvent, type MouseEvent } from "react";
import { t } from "../i18n";
import type { Cursor } from "../status";
import { EditorPane } from "./EditorPane";
import {
  countGroups,
  EDITOR_TAB_DRAG_TYPE,
  parseTabDrag,
  topRightGroupId,
  type EditorGroupNode,
  type EditorLayoutNode,
  type EditorSplitNode,
  type SplitDirection,
} from "./editorGroups";
import type { ExternalRootInfo } from "./roots";
import type { EditorModel, Tab } from "./useEditor";
import { isWebPath } from "./webTabs";

type DropZone = "center" | SplitDirection;

/** Props for the recursive split-editor container. */
export interface EditorSplitViewProps {
  model: EditorModel;
  /** Active mounted external roots for breadcrumbs, links, and drops. */
  externalRoots?: readonly ExternalRootInfo[];
  onReveal: (path: string) => void;
  onCursor?: (c: Cursor | undefined) => void;
  /** The editor expanded over the chat, mounted on the top-rightmost group. */
  expand?: { expanded: boolean; toggle: () => void };
  /** Invoked when the user clicks "Change Language / Type" on a scratch tab (Implements: SCR-06). */
  onChangeScratchType?: (tab: Tab) => void;
  /** Invoked when the user clicks "Promote to Workspace" on a scratch tab (Implements: SCR-07). */
  onPromoteScratch?: (tab: Tab) => void;
  /** True when the active workspace is read-only (disables Promote to Workspace). */
  readOnlyWorkspace?: boolean;
}

interface SharedContext extends EditorSplitViewProps {
  tabByPath: ReadonlyMap<string, Tab>;
  groupCount: number;
  topRightId: string;
}

/**
 * Recursively renders the workspace Content window's editor groups and
 * draggable horizontal/vertical splitters (Implements: DESK-14).
 */
export function EditorSplitView(props: EditorSplitViewProps) {
  const tabByPath = useMemo(() => new Map(props.model.tabs.map((x) => [x.path, x])), [props.model.tabs]);
  const shared: SharedContext = {
    ...props,
    tabByPath,
    groupCount: countGroups(props.model.layout.root),
    topRightId: topRightGroupId(props.model.layout.root),
  };
  return <LayoutNodeView node={props.model.layout.root} shared={shared} />;
}

function LayoutNodeView({ node, shared }: { node: EditorLayoutNode; shared: SharedContext }) {
  return node.kind === "split" ? (
    <SplitBranchView node={node} shared={shared} />
  ) : (
    <GroupLeafView node={node} shared={shared} />
  );
}

function SplitBranchView({ node, shared }: { node: EditorSplitNode; shared: SharedContext }) {
  const containerRef = useRef<HTMLDivElement>(null);
  const cleanupDragRef = useRef<(() => void) | null>(null);
  useEffect(() => () => cleanupDragRef.current?.(), []);

  const { model } = shared;
  const isHorizontal = node.orientation === "horizontal";

  const startDrag = (e: MouseEvent<HTMLDivElement>) => {
    const container = containerRef.current;
    if (e.button !== 0 || !container) return;
    e.preventDefault();
    const rect = container.getBoundingClientRect();
    const bodyClass = isHorizontal ? "resizing" : "resizing-row";
    document.body.classList.add(bodyClass);
    const onMove = (ev: globalThis.MouseEvent) => {
      const span = isHorizontal ? rect.width : rect.height;
      if (span > 0) model.setSplitRatio(node.id, (isHorizontal ? ev.clientX - rect.left : ev.clientY - rect.top) / span);
    };
    const stop = () => {
      document.body.classList.remove(bodyClass);
      window.removeEventListener("mousemove", onMove);
      window.removeEventListener("mouseup", stop);
      cleanupDragRef.current = null;
    };
    cleanupDragRef.current?.();
    cleanupDragRef.current = stop;
    window.addEventListener("mousemove", onMove);
    window.addEventListener("mouseup", stop);
  };

  const handleKeyResize = (e: KeyboardEvent<HTMLDivElement>) => {
    const dec = isHorizontal ? "ArrowLeft" : "ArrowUp";
    const inc = isHorizontal ? "ArrowRight" : "ArrowDown";
    if (e.key === dec) {
      e.preventDefault();
      model.setSplitRatio(node.id, node.ratio - 0.05);
    } else if (e.key === inc) {
      e.preventDefault();
      model.setSplitRatio(node.id, node.ratio + 0.05);
    } else if (e.key === "Enter" || e.key === "0") {
      e.preventDefault();
      model.setSplitRatio(node.id, 0.5);
    }
  };

  return (
    <div className={`editor-split ${node.orientation}`} data-split-id={node.id} ref={containerRef}>
      <div className="editor-split-child" style={{ flexGrow: node.ratio, flexShrink: 1, flexBasis: 0 }}>
        <LayoutNodeView node={node.first} shared={shared} />
      </div>
      <div
        className={`editor-split-handle ${node.orientation}`}
        role="separator"
        aria-orientation={isHorizontal ? "vertical" : "horizontal"}
        aria-label={t("desktop.files.split_resize")}
        aria-valuenow={Math.round(node.ratio * 100)}
        aria-valuemin={15}
        aria-valuemax={85}
        tabIndex={0}
        onMouseDown={startDrag}
        onDoubleClick={() => model.setSplitRatio(node.id, 0.5)}
        onKeyDown={handleKeyResize}
      />
      <div className="editor-split-child" style={{ flexGrow: 1 - node.ratio, flexShrink: 1, flexBasis: 0 }}>
        <LayoutNodeView node={node.second} shared={shared} />
      </div>
    </div>
  );
}

function GroupLeafView({ node, shared }: { node: EditorGroupNode; shared: SharedContext }) {
  const { model, tabByPath, groupCount, topRightId } = shared;
  const slotRef = useRef<HTMLDivElement>(null);
  const [dropZone, setDropZone] = useState<DropZone | null>(null);
  const groupTabs = useMemo(
    () => node.tabs.map((p) => tabByPath.get(p)).filter((x): x is Tab => x !== undefined),
    [node.tabs, tabByPath],
  );

  const handleDragOver = (e: DragEvent<HTMLDivElement>) => {
    if (!e.dataTransfer?.types.includes(EDITOR_TAB_DRAG_TYPE) || !slotRef.current) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = "move";
    const zone = dropZoneForPoint(slotRef.current.getBoundingClientRect(), e.clientX, e.clientY);
    setDropZone((cur) => (cur === zone ? cur : zone));
  };

  const handleDrop = (e: DragEvent<HTMLDivElement>) => {
    const zone = dropZone;
    setDropZone(null);
    if (!e.dataTransfer?.types.includes(EDITOR_TAB_DRAG_TYPE)) return;
    const payload = parseTabDrag(e.dataTransfer.getData(EDITOR_TAB_DRAG_TYPE));
    if (!payload) return;
    e.preventDefault();
    const resolved = zone ?? (slotRef.current ? dropZoneForPoint(slotRef.current.getBoundingClientRect(), e.clientX, e.clientY) : "center");
    if (resolved === "center") {
      model.moveTab(payload.groupId, payload.path, node.id);
      return;
    }
    model.splitTab(node.id, payload.path, resolved);
    if (payload.groupId !== node.id && !isWebPath(payload.path)) model.closeInGroup(payload.groupId, payload.path);
  };

  return (
    <div
      className="editor-group-slot"
      data-group-id={node.id}
      ref={slotRef}
      onDragOver={handleDragOver}
      onDragLeave={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && setDropZone(null)}
      onDrop={handleDrop}
    >
      <EditorPane
        model={model}
        externalRoots={shared.externalRoots}
        onReveal={shared.onReveal}
        onCursor={shared.onCursor}
        expand={node.id === topRightId ? shared.expand : undefined}
        onChangeScratchType={shared.onChangeScratchType}
        onPromoteScratch={shared.onPromoteScratch}
        readOnlyWorkspace={shared.readOnlyWorkspace}
        groupId={node.id}
        groupTabs={groupTabs}
        groupActive={node.active}
        groupFocused={model.layout.focusedGroupId === node.id}
        isSplit={groupCount > 1}
        onFocusGroup={() => model.focusGroup(node.id)}
        onActivateTab={(p) => model.activateInGroup(node.id, p)}
        onCloseTab={(p) => model.closeInGroup(node.id, p)}
        onCloseManyTabs={(ps) => model.closeManyInGroup(node.id, ps)}
        onSplitTab={(p, dir) => model.splitTab(node.id, p, dir)}
        onMoveTab={(from, p, idx) => model.moveTab(from, p, node.id, idx)}
      />
      {dropZone && <div className={`editor-drop-overlay ${dropZone}`} data-drop-zone={dropZone} aria-hidden="true" />}
    </div>
  );
}

/** Determines whether a drag point lands on an edge split zone (25% band) or center move zone. */
export function dropZoneForPoint(rect: Pick<DOMRect, "left" | "top" | "width" | "height">, clientX: number, clientY: number): DropZone {
  if (rect.width <= 0 || rect.height <= 0) return "center";
  const rx = (clientX - rect.left) / rect.width;
  const ry = (clientY - rect.top) / rect.height;
  if (rx < 0.25) return "left";
  if (rx > 0.75) return "right";
  if (ry < 0.25) return "top";
  if (ry > 0.75) return "bottom";
  return "center";
}
