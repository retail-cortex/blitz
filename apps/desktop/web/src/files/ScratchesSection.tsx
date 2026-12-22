// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Pinned collapsible Scratches section at the bottom of FilesShelf showing
// Workspace Scratches and a collapsible Global subgroup, with sorting,
// type grouping, inline rename, context menu, and drag-to-promote
// (Implements: SCR-01, SCR-02, SCR-06, SCR-07, SCR-08, SCR-09, SCR-12).
import { useEffect, useMemo, useRef, useState } from "react";
import {
  mdiAt,
  mdiChevronDown,
  mdiChevronRight,
  mdiCodeTags,
  mdiContentCopy,
  mdiDeleteOutline,
  mdiFileMoveOutline,
  mdiFolderMoveOutline,
  mdiFolderOpenOutline,
  mdiFormatListBulletedType,
  mdiGlobeModel,
  mdiPencilOutline,
  mdiPlus,
  mdiSortAlphabeticalAscending,
  mdiSortClockDescendingOutline,
} from "@mdi/js";
import { ContextMenu, Icon, IconButton, useSnackbar, type MenuEntry } from "@blitz/webui";
import { formatBytes } from "../bytes";
import { message } from "../errors";
import { ScratchScope, type ScratchEntry } from "../gen/blitz/v1/scratch_pb";
import { t } from "../i18n";
import { fileIcon } from "./icons";
import { extensionFromPath, scratchDrag, scratchDragType, scratchPath } from "./scratchTabs";
import type { ScratchesModel } from "./useScratches";

/** Sort mode for the Explorer Scratches section (Implements: SCR-09). */
export type ScratchSortMode = "modified" | "name";

function updatedMs(e: ScratchEntry): number {
  return Number(e.updatedAt?.seconds ?? 0n) * 1000 + Math.floor((e.updatedAt?.nanos ?? 0) / 1e6);
}

/** Sorts scratch entries by Last Modified (newest first) or Name (A-Z) (Implements: SCR-09). */
export function sortScratches(entries: readonly ScratchEntry[], mode: ScratchSortMode): ScratchEntry[] {
  const copy = [...entries];
  if (mode === "name") {
    copy.sort((a, b) => (a.ref?.name ?? "").localeCompare(b.ref?.name ?? ""));
  } else {
    copy.sort((a, b) => updatedMs(b) - updatedMs(a) || (a.ref?.name ?? "").localeCompare(b.ref?.name ?? ""));
  }
  return copy;
}

/** Groups scratch entries by extension/type label (Implements: SCR-09). */
export function groupScratchesByType(entries: readonly ScratchEntry[]): { ext: string; entries: ScratchEntry[] }[] {
  const byExt = new Map<string, ScratchEntry[]>();
  for (const e of entries) {
    const ext = (e.extension || extensionFromPath(e.ref?.name ?? "") || "txt").toLowerCase();
    const list = byExt.get(ext);
    if (list) list.push(e);
    else byExt.set(ext, [e]);
  }
  return [...byExt.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([ext, list]) => ({ ext, entries: list }));
}

function InlineScratchRename({ initial, onDone }: { initial: string; onDone: (next: string | null) => void }) {
  const [value, setValue] = useState(initial);
  const doneRef = useRef(false);
  const inputRef = useRef<HTMLInputElement>(null);

  useEffect(() => {
    const el = inputRef.current;
    if (!el) return;
    el.focus();
    const dot = initial.lastIndexOf(".");
    el.setSelectionRange(0, dot > 0 ? dot : initial.length);
  }, [initial]);

  const finish = (v: string | null) => {
    if (doneRef.current) return;
    doneRef.current = true;
    onDone(v);
  };

  return (
    <div className="tree-row naming scratch-row">
      <Icon path={fileIcon(value || initial)} size="sm" className="tree-icon" />
      <input
        ref={inputRef}
        className="input tree-input"
        aria-label={t("desktop.files.rename")}
        value={value}
        onChange={(e) => setValue(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") {
            e.preventDefault();
            finish(value.trim() || null);
          } else if (e.key === "Escape") {
            e.preventDefault();
            finish(null);
          }
        }}
        onBlur={() => finish(value.trim() || null)}
      />
    </div>
  );
}

/**
 * Pinned collapsible Scratches section at the bottom of FilesShelf
 * (Implements: SCR-01, SCR-02, SCR-06, SCR-07, SCR-08, SCR-09, SCR-12).
 */
export function ScratchesSection({
  dir,
  scratches,
  active,
  readOnly = "",
  onOpen,
  onNewScratch,
  onChangeType,
  onPromote,
  onAttach,
  onMovedScratch,
}: {
  dir: string;
  scratches: ScratchesModel;
  active: string | null;
  readOnly?: string;
  onOpen: (path: string) => void;
  onNewScratch: (scope: ScratchScope) => void;
  onChangeType: (entry: ScratchEntry) => void;
  onPromote: (entry: ScratchEntry) => void;
  onAttach: (entry: ScratchEntry) => void;
  onMovedScratch?: (fromPath: string, toPath: string | null) => void;
}) {
  const snack = useSnackbar();
  const [expanded, setExpanded] = useState(true);
  // Global subgroup is collapsed by default when empty (SCR-02).
  const [globalUserOpen, setGlobalUserOpen] = useState<boolean | null>(null);
  const globalExpanded = globalUserOpen !== null ? globalUserOpen : scratches.global.length > 0;
  const [sortBy, setSortBy] = useState<ScratchSortMode>("modified");
  const [groupByType, setGroupByType] = useState(false);
  const [renaming, setRenaming] = useState<{ scope: ScratchScope; name: string } | null>(null);
  const [menu, setMenu] = useState<{ x: number; y: number; entry: ScratchEntry } | null>(null);

  const sortedWorkspace = useMemo(() => sortScratches(scratches.workspace, sortBy), [scratches.workspace, sortBy]);
  const sortedGlobal = useMemo(() => sortScratches(scratches.global, sortBy), [scratches.global, sortBy]);
  const totalCount = scratches.workspace.length + scratches.global.length;

  const commitRename = async (entry: ScratchEntry, nextName: string | null) => {
    setRenaming(null);
    if (!nextName || !entry.ref || nextName === entry.ref.name) return;
    const fromPath = scratchPath(entry.ref.scope, entry.ref.name);
    try {
      const updated = await scratches.rename(entry.ref, nextName);
      if (updated.ref) onMovedScratch?.(fromPath, scratchPath(updated.ref.scope, updated.ref.name));
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const handleTransfer = async (entry: ScratchEntry, copyOnly: boolean) => {
    if (!entry.ref) return;
    const targetScope = entry.ref.scope === ScratchScope.GLOBAL ? ScratchScope.WORKSPACE : ScratchScope.GLOBAL;
    const fromPath = scratchPath(entry.ref.scope, entry.ref.name);
    try {
      const moved = await scratches.transfer(entry.ref, targetScope, copyOnly);
      if (!copyOnly && moved.ref) {
        onMovedScratch?.(fromPath, scratchPath(moved.ref.scope, moved.ref.name));
      }
      if (targetScope === ScratchScope.GLOBAL) setGlobalUserOpen(true);
      snack(
        t(
          targetScope === ScratchScope.GLOBAL
            ? copyOnly
              ? "desktop.scratches.copied_to_global"
              : "desktop.scratches.moved_to_global"
            : copyOnly
              ? "desktop.scratches.copied_to_workspace"
              : "desktop.scratches.moved_to_workspace",
          { name: entry.ref.name },
        ),
      );
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const handleDelete = async (entry: ScratchEntry) => {
    if (!entry.ref) return;
    const path = scratchPath(entry.ref.scope, entry.ref.name);
    try {
      await scratches.remove(entry.ref);
      onMovedScratch?.(path, null);
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const buildMenuItems = (entry: ScratchEntry): MenuEntry[] => {
    const ref = entry.ref;
    if (!ref) return [];
    const path = scratchPath(ref.scope, ref.name);
    const isGlobal = ref.scope === ScratchScope.GLOBAL;
    const canTransferToWorkspace = Boolean(dir);
    const canPromote = Boolean(dir) && !readOnly;

    return [
      { label: t("desktop.scratches.menu.open"), icon: mdiFolderOpenOutline, onSelect: () => onOpen(path) },
      { label: t("desktop.files.rename"), icon: mdiPencilOutline, onSelect: () => setRenaming({ scope: ref.scope, name: ref.name }) },
      { label: t("desktop.scratches.change_type"), icon: mdiCodeTags, onSelect: () => onChangeType(entry) },
      "divider",
      {
        label: t(isGlobal ? "desktop.scratches.menu.move_to_workspace" : "desktop.scratches.menu.move_to_global"),
        icon: mdiFolderMoveOutline,
        disabled: isGlobal && !canTransferToWorkspace,
        onSelect: () => void handleTransfer(entry, false),
      },
      {
        label: t(isGlobal ? "desktop.scratches.menu.copy_to_workspace" : "desktop.scratches.menu.copy_to_global"),
        icon: mdiContentCopy,
        disabled: isGlobal && !canTransferToWorkspace,
        onSelect: () => void handleTransfer(entry, true),
      },
      {
        label: t("desktop.scratches.promote"),
        icon: mdiFileMoveOutline,
        disabled: !canPromote,
        onSelect: () => onPromote(entry),
      },
      "divider",
      { label: t("desktop.scratches.attach"), icon: mdiAt, onSelect: () => onAttach(entry) },
      "divider",
      { label: t("desktop.files.delete"), icon: mdiDeleteOutline, danger: true, onSelect: () => void handleDelete(entry) },
    ];
  };

  const renderEntry = (entry: ScratchEntry) => {
    const ref = entry.ref;
    if (!ref) return null;
    const path = scratchPath(ref.scope, ref.name);
    const isRenaming = renaming?.scope === ref.scope && renaming.name === ref.name;
    if (isRenaming) {
      return <InlineScratchRename key={path} initial={ref.name} onDone={(next) => void commitRename(entry, next)} />;
    }
    const sizeText = Number(entry.sizeBytes) > 0 ? formatBytes(Number(entry.sizeBytes)) : "";
    return (
      <button
        key={path}
        type="button"
        role="listitem"
        data-scratch-path={path}
        className={`tree-row scratch-row ${active === path ? "active" : ""}`}
        draggable={Boolean(dir) && !readOnly}
        title={sizeText ? `${ref.name} · ${sizeText}` : ref.name}
        onClick={() => onOpen(path)}
        onDragStart={(ev) => {
          const payload = { scope: ref.scope, workspaceId: ref.workspaceId, name: ref.name };
          scratchDrag.current = payload;
          ev.dataTransfer.setData(scratchDragType, JSON.stringify(payload));
          ev.dataTransfer.effectAllowed = "copyMove";
        }}
        onDragEnd={() => {
          scratchDrag.current = null;
        }}
        onContextMenu={(ev) => {
          ev.preventDefault();
          setMenu({ x: ev.clientX, y: ev.clientY, entry });
        }}
      >
        <Icon path={fileIcon(ref.name)} size="sm" className="tree-icon" />
        <span className="ellipsis tree-name">{ref.name}</span>
        {sizeText && <span className="scratch-row-meta muted t-label-sm">{sizeText}</span>}
      </button>
    );
  };

  const renderList = (entries: readonly ScratchEntry[], emptyKey: string, scopeLabel: string) => {
    if (entries.length === 0) {
      return <p className="muted t-body-sm scratch-empty">{t(emptyKey)}</p>;
    }
    if (!groupByType) {
      return (
        <div role="list" aria-label={scopeLabel}>
          {entries.map(renderEntry)}
        </div>
      );
    }
    const groups = groupScratchesByType(entries);
    return (
      <div role="list" aria-label={scopeLabel}>
        {groups.map((g) => (
          <div key={g.ext} className="scratch-type-group">
            <div className="scratch-type-group-head muted t-label-sm">.{g.ext}</div>
            {g.entries.map(renderEntry)}
          </div>
        ))}
      </div>
    );
  };

  return (
    <section className={`scratches-section ${expanded ? "open" : "collapsed"}`} aria-label={t("desktop.scratches.title")}>
      <div className="scratches-head">
        <button
          type="button"
          className="scratches-toggle"
          aria-expanded={expanded}
          onClick={() => setExpanded((e) => !e)}
        >
          <Icon path={expanded ? mdiChevronDown : mdiChevronRight} size="sm" />
          <span className="t-label scratches-title">{t("desktop.scratches.title")}</span>
          {totalCount > 0 && <span className="scratches-count muted t-label-sm">{totalCount}</span>}
        </button>
        <span className="scratches-actions">
          <IconButton
            icon={sortBy === "modified" ? mdiSortClockDescendingOutline : mdiSortAlphabeticalAscending}
            label={t(sortBy === "modified" ? "desktop.scratches.sort_name" : "desktop.scratches.sort_modified")}
            small
            onClick={() => setSortBy((m) => (m === "modified" ? "name" : "modified"))}
          />
          <IconButton
            icon={mdiFormatListBulletedType}
            label={t("desktop.scratches.group_by_type")}
            small
            selected={groupByType}
            onClick={() => setGroupByType((g) => !g)}
          />
          <IconButton
            icon={mdiPlus}
            label={t("desktop.scratches.new")}
            small
            onClick={() => {
              setExpanded(true);
              onNewScratch(dir ? ScratchScope.WORKSPACE : ScratchScope.GLOBAL);
            }}
          />
        </span>
      </div>
      {expanded && (
        <div className="scratches-body">
          {scratches.error && <p className="error-text t-body-sm scratch-empty">{scratches.error}</p>}
          {dir && renderList(sortedWorkspace, "desktop.scratches.empty_workspace", t("desktop.scratches.workspace_list"))}
          <div className="scratches-subgroup">
            <div className="scratches-subhead">
              <button
                type="button"
                className="scratches-toggle"
                aria-expanded={globalExpanded}
                onClick={() => setGlobalUserOpen(!globalExpanded)}
              >
                <Icon path={globalExpanded ? mdiChevronDown : mdiChevronRight} size="sm" />
                <Icon path={mdiGlobeModel} size="sm" className="tree-icon" />
                <span className="t-label-sm">{t("desktop.scratches.global")}</span>
                {scratches.global.length > 0 && <span className="scratches-count muted t-label-sm">{scratches.global.length}</span>}
              </button>
              <IconButton
                icon={mdiPlus}
                label={t("desktop.scratches.new_global")}
                small
                onClick={() => {
                  setGlobalUserOpen(true);
                  onNewScratch(ScratchScope.GLOBAL);
                }}
              />
            </div>
            {globalExpanded && renderList(sortedGlobal, "desktop.scratches.empty_global", t("desktop.scratches.global_list"))}
          </div>
        </div>
      )}
      {menu && <ContextMenu x={menu.x} y={menu.y} items={buildMenuItems(menu.entry)} onClose={() => setMenu(null)} />}
    </section>
  );
}
