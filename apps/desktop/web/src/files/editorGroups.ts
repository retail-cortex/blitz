/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Pure immutable binary split-tree model for VS Code-style 4-way Content editor groups (Implements: DESK-14).

/** Direction to split or open a file beside/above/below an editor group. */
export type SplitDirection = "left" | "right" | "top" | "bottom";

/** Flex axis of a split container: horizontal (side-by-side) or vertical (stacked). */
export type SplitOrientation = "horizontal" | "vertical";

/** Leaf node representing a tabbed editor group. */
export interface EditorGroupNode {
  readonly kind: "group";
  readonly id: string;
  readonly tabs: readonly string[];
  readonly active: string | null;
}

/** Internal binary split node dividing space between two subtrees. */
export interface EditorSplitNode {
  readonly kind: "split";
  readonly id: string;
  readonly orientation: SplitOrientation;
  readonly ratio: number;
  readonly first: EditorLayoutNode;
  readonly second: EditorLayoutNode;
}

/** A node in the recursive editor split tree. */
export type EditorLayoutNode = EditorGroupNode | EditorSplitNode;

/** Complete editor split layout and focused group pointer. */
export interface EditorLayout {
  readonly root: EditorLayoutNode;
  readonly focusedGroupId: string;
}

/** Safe upper bound on simultaneous split editor groups. */
export const MAX_EDITOR_GROUPS = 8;

/** Minimum split ratio for the first child of a split container. */
export const MIN_SPLIT_RATIO = 0.15;

/** Maximum split ratio for the first child of a split container. */
export const MAX_SPLIT_RATIO = 0.85;

/** Default initial editor group identifier. */
export const DEFAULT_GROUP_ID = "g1";

/** Drag-and-drop MIME type for moving/splitting editor tabs across groups. */
export const EDITOR_TAB_DRAG_TYPE = "application/x-blitz-editor-tab";

/** Serialized drag payload for an editor tab. */
export interface EditorTabDragPayload {
  readonly groupId: string;
  readonly path: string;
}

/** Encodes a dragged tab's origin group and path for DataTransfer. */
export function serializeTabDrag(payload: EditorTabDragPayload): string {
  return JSON.stringify(payload);
}

/** Parses a dragged tab payload from DataTransfer, returning null if invalid. */
export function parseTabDrag(raw: string): EditorTabDragPayload | null {
  if (!raw) return null;
  try {
    const p = JSON.parse(raw) as { groupId?: unknown; path?: unknown } | null;
    if (p && typeof p.groupId === "string" && typeof p.path === "string") return { groupId: p.groupId, path: p.path };
  } catch {
    // Ignore malformed drag payloads.
  }
  return null;
}

/** Counts how many distinct groups currently contain path. */
export function countGroupsWithPath(root: EditorLayoutNode, path: string): number {
  if (root.kind === "group") return root.tabs.includes(path) ? 1 : 0;
  return countGroupsWithPath(root.first, path) + countGroupsWithPath(root.second, path);
}

/** Clamps a split ratio to [MIN_SPLIT_RATIO, MAX_SPLIT_RATIO], defaulting non-finite inputs to 0.5. */
export function clampSplitRatio(ratio: number): number {
  if (!Number.isFinite(ratio)) return 0.5;
  return Math.min(MAX_SPLIT_RATIO, Math.max(MIN_SPLIT_RATIO, ratio));
}

/** Creates an initial single-group editor layout. */
export function createInitialLayout(tabs: readonly string[] = [], active: string | null = null): EditorLayout {
  const unique: string[] = [];
  for (const p of tabs) {
    if (!unique.includes(p)) unique.push(p);
  }
  const resolvedActive = active !== null && unique.includes(active) ? active : (unique[0] ?? null);
  return {
    root: { kind: "group", id: DEFAULT_GROUP_ID, tabs: unique, active: resolvedActive },
    focusedGroupId: DEFAULT_GROUP_ID,
  };
}

/** Returns the group node matching id, or null if not present. */
export function findGroup(root: EditorLayoutNode, groupId: string): EditorGroupNode | null {
  if (root.kind === "group") return root.id === groupId ? root : null;
  return findGroup(root.first, groupId) ?? findGroup(root.second, groupId);
}

/** Returns the leftmost/topmost leaf group in the tree. */
export function firstGroup(root: EditorLayoutNode): EditorGroupNode {
  return root.kind === "group" ? root : firstGroup(root.first);
}

/** Returns the top-rightmost leaf group ID (where the Content expand/shrink control mounts). */
export function topRightGroupId(root: EditorLayoutNode): string {
  if (root.kind === "group") return root.id;
  return root.orientation === "horizontal" ? topRightGroupId(root.second) : topRightGroupId(root.first);
}

/** Returns all leaf groups in left-to-right / top-to-bottom order. */
export function allGroups(root: EditorLayoutNode): EditorGroupNode[] {
  if (root.kind === "group") return [root];
  return [...allGroups(root.first), ...allGroups(root.second)];
}

/** Returns the number of leaf editor groups in the layout tree. */
export function countGroups(root: EditorLayoutNode): number {
  if (root.kind === "group") return 1;
  return countGroups(root.first) + countGroups(root.second);
}

/** Returns the set of all file paths open in at least one group. */
export function allOpenPaths(root: EditorLayoutNode): Set<string> {
  const out = new Set<string>();
  const walk = (node: EditorLayoutNode) => {
    if (node.kind === "group") {
      for (const p of node.tabs) out.add(p);
      return;
    }
    walk(node.first);
    walk(node.second);
  };
  walk(root);
  return out;
}

function nextNodeId(root: EditorLayoutNode, prefix: "g" | "s"): string {
  let max = 0;
  const walk = (node: EditorLayoutNode) => {
    if (node.id.startsWith(prefix)) {
      const n = Number.parseInt(node.id.slice(prefix.length), 10);
      if (Number.isFinite(n) && n > max) max = n;
    }
    if (node.kind === "split") {
      walk(node.first);
      walk(node.second);
    }
  };
  walk(root);
  return `${prefix}${max + 1}`;
}

function nextActiveAfterRemoval(tabs: readonly string[], active: string | null, removed: ReadonlySet<string>): string | null {
  if (active === null || !removed.has(active)) return active;
  const idx = tabs.indexOf(active);
  const after = tabs.slice(idx + 1).find((p) => !removed.has(p));
  if (after !== undefined) return after;
  for (let i = idx - 1; i >= 0; i--) {
    if (!removed.has(tabs[i])) return tabs[i];
  }
  return null;
}

function mapGroups(node: EditorLayoutNode, fn: (group: EditorGroupNode) => EditorGroupNode): EditorLayoutNode {
  if (node.kind === "group") return fn(node);
  const first = mapGroups(node.first, fn);
  const second = mapGroups(node.second, fn);
  if (first === node.first && second === node.second) return node;
  return { ...node, first, second };
}

function replaceGroup(node: EditorLayoutNode, groupId: string, replacement: EditorLayoutNode): EditorLayoutNode {
  if (node.kind === "group") return node.id === groupId ? replacement : node;
  const first = replaceGroup(node.first, groupId, replacement);
  const second = replaceGroup(node.second, groupId, replacement);
  if (first === node.first && second === node.second) return node;
  return { ...node, first, second };
}

function collapseEmpty(node: EditorLayoutNode): EditorLayoutNode | null {
  if (node.kind === "group") return node.tabs.length === 0 ? null : node;
  const first = collapseEmpty(node.first);
  const second = collapseEmpty(node.second);
  if (first === null && second === null) return null;
  if (first === null) return second;
  if (second === null) return first;
  if (first === node.first && second === node.second) return node;
  return { ...node, first, second };
}

function resolveGroupId(layout: EditorLayout, groupId: string): string {
  if (findGroup(layout.root, groupId)) return groupId;
  if (findGroup(layout.root, layout.focusedGroupId)) return layout.focusedGroupId;
  return firstGroup(layout.root).id;
}

function resolveFocusAfterCollapse(nextRoot: EditorLayoutNode, preferredFocusId: string): string {
  if (findGroup(nextRoot, preferredFocusId)) return preferredFocusId;
  return firstGroup(nextRoot).id;
}

/** Opens (or activates) path in groupId and focuses that group. */
export function openInGroup(layout: EditorLayout, groupId: string, path: string): EditorLayout {
  const targetId = resolveGroupId(layout, groupId);
  const nextRoot = mapGroups(layout.root, (g) => {
    if (g.id !== targetId) return g;
    const has = g.tabs.includes(path);
    if (has && g.active === path) return g;
    return { ...g, tabs: has ? g.tabs : [...g.tabs, path], active: path };
  });
  if (nextRoot === layout.root && layout.focusedGroupId === targetId) return layout;
  return { root: nextRoot, focusedGroupId: targetId };
}

/** Moves focus to groupId if it exists in the layout. */
export function focusGroup(layout: EditorLayout, groupId: string): EditorLayout {
  if (layout.focusedGroupId === groupId) return layout;
  if (!findGroup(layout.root, groupId)) return layout;
  return { ...layout, focusedGroupId: groupId };
}

/**
 * Splits groupId in direction ("left" | "right" -> horizontal, "top" | "bottom" -> vertical)
 * and opens path in the newly created group.
 * When opts.move is true (e.g. web: tabs), moves path out of its existing group rather than duplicating it.
 * Caps total groups at MAX_EDITOR_GROUPS.
 */
export function splitGroup(
  layout: EditorLayout,
  groupId: string,
  path: string,
  direction: SplitDirection,
  opts?: { move?: boolean },
): EditorLayout {
  const targetId = resolveGroupId(layout, groupId);
  const target = findGroup(layout.root, targetId)!;

  // Splitting an empty root group or exceeding the group cap falls back to opening in targetId.
  if (target.tabs.length === 0 || countGroups(layout.root) >= MAX_EDITOR_GROUPS) {
    return openInGroup(layout, targetId, path);
  }

  const move = Boolean(opts?.move);
  // Moving the sole tab out of the target group would leave an empty sibling, so keep it in place.
  if (move && target.tabs.length === 1 && target.tabs[0] === path) {
    return openInGroup(layout, targetId, path);
  }

  let baseRoot = layout.root;
  if (move) {
    // Remove path from any other group first (e.g., openTo on an already-open web: tab).
    const removedSet = new Set([path]);
    const stripped = mapGroups(baseRoot, (g) => {
      if (g.id === targetId || !g.tabs.includes(path)) return g;
      return {
        ...g,
        tabs: g.tabs.filter((p) => p !== path),
        active: nextActiveAfterRemoval(g.tabs, g.active, removedSet),
      };
    });
    const collapsed = collapseEmpty(stripped);
    baseRoot = collapsed ?? stripped;
  }

  const resolvedTarget = findGroup(baseRoot, targetId);
  if (!resolvedTarget) {
    const fallback = firstGroup(baseRoot);
    return openInGroup({ root: baseRoot, focusedGroupId: fallback.id }, fallback.id, path);
  }

  const updatedTarget: EditorGroupNode =
    move && resolvedTarget.tabs.includes(path)
      ? {
          ...resolvedTarget,
          tabs: resolvedTarget.tabs.filter((p) => p !== path),
          active: nextActiveAfterRemoval(resolvedTarget.tabs, resolvedTarget.active, new Set([path])),
        }
      : resolvedTarget;

  const newGroupId = nextNodeId(baseRoot, "g");
  const newGroup: EditorGroupNode = { kind: "group", id: newGroupId, tabs: [path], active: path };
  const orientation: SplitOrientation = direction === "left" || direction === "right" ? "horizontal" : "vertical";
  const leadNew = direction === "left" || direction === "top";
  const splitNode: EditorSplitNode = {
    kind: "split",
    id: nextNodeId(baseRoot, "s"),
    orientation,
    ratio: 0.5,
    first: leadNew ? newGroup : updatedTarget,
    second: leadNew ? updatedTarget : newGroup,
  };
  return { root: replaceGroup(baseRoot, targetId, splitNode), focusedGroupId: newGroupId };
}

/**
 * Closes several tabs in groupId, auto-collapsing the group into its sibling if it becomes empty.
 * Returns the updated layout and the list of closed paths no longer open in any remaining group.
 */
export function closeManyInGroup(
  layout: EditorLayout,
  groupId: string,
  paths: readonly string[],
): { layout: EditorLayout; removedPaths: string[] } {
  const target = findGroup(layout.root, groupId);
  if (!target || paths.length === 0) return { layout, removedPaths: [] };

  const toClose = new Set(paths);
  const affected = target.tabs.filter((p) => toClose.has(p));
  if (affected.length === 0) return { layout, removedPaths: [] };

  const updated = mapGroups(layout.root, (g) =>
    g.id !== groupId
      ? g
      : { ...g, tabs: g.tabs.filter((p) => !toClose.has(p)), active: nextActiveAfterRemoval(g.tabs, g.active, toClose) },
  );

  const nextRoot: EditorLayoutNode = collapseEmpty(updated) ?? { kind: "group", id: groupId, tabs: [], active: null };
  const remaining = allOpenPaths(nextRoot);
  return {
    layout: { root: nextRoot, focusedGroupId: resolveFocusAfterCollapse(nextRoot, layout.focusedGroupId) },
    removedPaths: affected.filter((p) => !remaining.has(p)),
  };
}

/**
 * Closes a single tab in groupId, auto-collapsing the group into its sibling if empty,
 * and reports whether path remains open in another group.
 */
export function closeTabInGroup(
  layout: EditorLayout,
  groupId: string,
  path: string,
): { layout: EditorLayout; stillOpenElsewhere: boolean } {
  const { layout: nextLayout } = closeManyInGroup(layout, groupId, [path]);
  return { layout: nextLayout, stillOpenElsewhere: allOpenPaths(nextLayout.root).has(path) };
}

function insertAt(tabs: readonly string[], path: string, toIndex?: number): string[] {
  const without = tabs.filter((p) => p !== path);
  const idx = toIndex === undefined ? without.length : Math.min(without.length, Math.max(0, toIndex));
  return [...without.slice(0, idx), path, ...without.slice(idx)];
}

/**
 * Moves a tab from fromGroupId to toGroupId (optionally at toIndex).
 * Reorders within the same group when fromGroupId === toGroupId; auto-collapses fromGroupId if emptied.
 */
export function moveTabToGroup(
  layout: EditorLayout,
  fromGroupId: string,
  path: string,
  toGroupId: string,
  toIndex?: number,
): EditorLayout {
  const from = findGroup(layout.root, fromGroupId);
  const to = findGroup(layout.root, toGroupId);
  if (!from || !to || !from.tabs.includes(path)) return layout;

  if (fromGroupId === toGroupId) {
    const nextRoot = mapGroups(layout.root, (g) =>
      g.id === fromGroupId ? { ...g, tabs: insertAt(g.tabs, path, toIndex), active: path } : g,
    );
    return { root: nextRoot, focusedGroupId: fromGroupId };
  }

  const removedSet = new Set([path]);
  const updated = mapGroups(layout.root, (g) => {
    if (g.id === fromGroupId) {
      return { ...g, tabs: g.tabs.filter((p) => p !== path), active: nextActiveAfterRemoval(g.tabs, g.active, removedSet) };
    }
    if (g.id === toGroupId) {
      return { ...g, tabs: insertAt(g.tabs, path, toIndex), active: path };
    }
    return g;
  });

  const nextRoot = collapseEmpty(updated) ?? updated;
  return { root: nextRoot, focusedGroupId: resolveFocusAfterCollapse(nextRoot, toGroupId) };
}

/** Updates a split node's ratio, clamped to [0.15, 0.85]. */
export function setSplitRatio(layout: EditorLayout, splitId: string, ratio: number): EditorLayout {
  const clamped = clampSplitRatio(ratio);
  const update = (node: EditorLayoutNode): EditorLayoutNode => {
    if (node.kind === "group") return node;
    const first = update(node.first);
    const second = update(node.second);
    if (node.id === splitId) {
      if (node.ratio === clamped && first === node.first && second === node.second) return node;
      return { ...node, ratio: clamped, first, second };
    }
    if (first === node.first && second === node.second) return node;
    return { ...node, first, second };
  };
  const nextRoot = update(layout.root);
  return nextRoot === layout.root ? layout : { ...layout, root: nextRoot };
}

/** Renames fromPath to toPath across every group in the layout, deduplicating per group. */
export function renamePathInAllGroups(layout: EditorLayout, fromPath: string, toPath: string): EditorLayout {
  if (fromPath === toPath) return layout;
  const nextRoot = mapGroups(layout.root, (g) => {
    if (!g.tabs.includes(fromPath) && g.active !== fromPath) return g;
    const nextTabs: string[] = [];
    for (const p of g.tabs) {
      const mapped = p === fromPath ? toPath : p;
      if (!nextTabs.includes(mapped)) nextTabs.push(mapped);
    }
    return {
      ...g,
      tabs: nextTabs,
      active: g.active === fromPath ? toPath : g.active,
    };
  });
  return nextRoot === layout.root ? layout : { ...layout, root: nextRoot };
}

/** Removes path from every group in the layout, auto-collapsing emptied non-root groups. */
export function removePathFromAllGroups(layout: EditorLayout, path: string): EditorLayout {
  const removed = new Set([path]);
  const updated = mapGroups(layout.root, (g) => {
    if (!g.tabs.includes(path)) return g;
    return {
      ...g,
      tabs: g.tabs.filter((p) => p !== path),
      active: nextActiveAfterRemoval(g.tabs, g.active, removed),
    };
  });
  if (updated === layout.root) return layout;
  const collapsed = collapseEmpty(updated);
  const nextRoot: EditorLayoutNode = collapsed ?? { kind: "group", id: DEFAULT_GROUP_ID, tabs: [], active: null };
  return {
    root: nextRoot,
    focusedGroupId: resolveFocusAfterCollapse(nextRoot, layout.focusedGroupId),
  };
}
