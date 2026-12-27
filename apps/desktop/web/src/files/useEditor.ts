/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// A workspace's open files (spec_029_files §6): their tabs, and the
// editor state of each, kept while the workspace is open so unsaved
// changes survive switching views and workspaces.
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { EditorState } from "@codemirror/state";
import { files, scratches } from "../api";
import { onPreviewState, previewClose } from "../desktop";
import { errorMeta, message, reason } from "../errors";
import type { PageReach } from "../events";
import {
  ScratchScope,
  WatchScratchesResponse_EventType,
  type WatchScratchesResponse,
} from "../gen/blitz/v1/scratch_pb";
import { secretCompletion } from "./secretCompletion";
import { fileState, languageOf, languageSupport, withReadOnly } from "./codemirror";
import { endLanguageSession, languageExtension, languageSession, type LanguageHooks } from "./language";
import {
  extensionFromPath,
  isScratchPath,
  parseScratchPath,
  scratchAutoSaveMs,
  scratchName,
  scratchPath,
  scratchRefFromPath,
} from "./scratchTabs";
import {
  allGroups,
  closeManyInGroup as closeManyInLayoutGroup,
  createInitialLayout,
  findGroup,
  focusGroup as focusLayoutGroup,
  moveTabToGroup,
  openInGroup,
  removePathFromAllGroups,
  renamePathInAllGroups,
  setSplitRatio as setLayoutSplitRatio,
  splitGroup,
  type EditorLayout,
  type SplitDirection,
} from "./editorGroups";
import { nameOf } from "./tree";
import { isWebPath, newWebId, openedPreviews, webId, webPath, webTabName } from "./webTabs";

const encoder = new TextEncoder();
const decoder = new TextDecoder();

/** Metadata for a scratch file tab (Implements: SCR-01, SCR-02, SCR-05, SCR-08). */
export interface ScratchTabMeta {
  scope: ScratchScope;
  workspaceId: string;
  name: string;
  /** Newly created empty scratch; automatically pruned on close if never edited (SCR-08). */
  pristineEmpty?: boolean;
}

/** An open file: its tab, the version its text is based on, and what the editor knows about it. */
export interface Tab {
  path: string;
  name: string;
  loading: boolean;
  error?: string;
  /** The version the editor's text is based on. */
  version: string;
  size: number;
  binary: boolean;
  tooLarge: boolean;
  agentRule: string;
  /** Whether the file lives in a read-only root and cannot be modified or saved. */
  readOnly: boolean;
  dirty: boolean;
  /** Changed or deleted on disk while the tab has unsaved changes. */
  disk?: "changed" | "deleted";
  /** A save was refused: the file changed since (its version now). */
  conflict?: string;
  /** A web page's tab (path web:<id>, spec_038_electron EL-100), not a file's. */
  web?: WebPage;
  /** A scratch file tab (path scratch:workspace:<name> or scratch:global:<name>; Implements: SCR-01..SCR-08). */
  scratch?: ScratchTabMeta;
}

/** A web tab's page, as its preview last said. */
export interface WebPage {
  url: string;
  title: string;
  loading: boolean;
  back: boolean;
  forward: boolean;
  /** The agent's view, which it drives (spec_050_agent_browser); false once the user takes it over. */
  agent?: boolean;
  /** The browser profile it's signed in with (BP-08): an agent's open_page that named one. */
  profile?: string;
  /** What it may reach, when the agent opened it (BP-08a). */
  reach?: PageReach;
}

/** Where to put the cursor when a tab is shown next. */
export interface Target {
  path: string;
  line?: number;
  column?: number;
  /** Words a search found at the line, to mark in the preview. */
  find?: string[];
}

/**
 * The open files and what can be done with them, for the editor pane, the
 * shelf and the workspace.
 */
export interface EditorModel {
  dir: string;
  tabs: Tab[];
  active: string | null;
  /** Recursive binary split-group layout for Content panes (Implements: DESK-14). */
  layout: EditorLayout;
  target: Target | null;
  wrap: boolean;
  setWrap: (wrap: boolean) => void;
  /** The editor state of a tab (and to keep the view's latest, broadcasting edits to sibling views). */
  state: (path: string) => EditorState | undefined;
  keepState: (path: string, s: EditorState, sourceId?: string) => void;
  /** Subscribes to document text updates for path from sibling split views or setText (Implements: DESK-14). */
  subscribeDoc: (path: string, fn: (doc: string, sourceId?: string) => void) => () => void;
  clearTarget: () => void;
  open: (path: string, line?: number, column?: number, find?: string[]) => void;
  /** Opens path in a new split group in direction ("left" | "right" | "top" | "bottom") (Implements: DESK-14). */
  openTo: (path: string, direction: SplitDirection, line?: number, column?: number, find?: string[]) => void;
  activate: (path: string) => void;
  /** Focuses an editor group in the split layout (Implements: DESK-14). */
  focusGroup: (groupId: string) => void;
  /** Synchronously checks whether groupId is focused in the latest layout state (Implements: DESK-14). */
  isGroupFocused?: (groupId: string) => boolean;
  /** Activates (or opens) path inside a specific editor group and focuses it (Implements: DESK-14). */
  activateInGroup: (groupId: string, path: string) => void;
  /** Splits groupId in direction with path (moving web: tabs rather than duplicating; Implements: DESK-14). */
  splitTab: (groupId: string, path: string, direction: SplitDirection) => void;
  close: (path: string) => void;
  /** Closes several tabs at once, unsaved changes and all (FIL-40a). */
  closeMany: (paths: readonly string[]) => void;
  /** Closes a single tab in groupId, collapsing the group if empty (Implements: DESK-14). */
  closeInGroup: (groupId: string, path: string) => void;
  /** Closes several tabs in groupId, disposing resources only for tabs closed in all groups (Implements: DESK-14). */
  closeManyInGroup: (groupId: string, paths: readonly string[]) => void;
  /** Moves or reorders a tab between (or within) editor groups (Implements: DESK-14). */
  moveTab: (fromGroupId: string, path: string, toGroupId: string, toIndex?: number) => void;
  /** Resizes a split container ratio (clamped 0.15..0.85) (Implements: DESK-14). */
  setSplitRatio: (splitId: string, ratio: number) => void;
  save: (path: string, overwrite?: boolean) => Promise<boolean>;
  reload: (path: string) => Promise<void>;
  /** Asks the service whether open files changed elsewhere. */
  check: () => Promise<void>;
  /** Refreshes read-only and agent-rule metadata across open tabs after config changes. */
  refreshMeta: () => Promise<void>;
  /** A file was renamed or deleted in the shelf. */
  moved: (from: string, to: string | null) => void;
  /** Opens a scratch file tab (Implements: SCR-01, SCR-02, SCR-08). */
  openScratch: (path: string, opts?: { pristineEmpty?: boolean }) => void;
  /** Updates an open scratch tab after rename, language change, scope transfer, or deletion (Implements: SCR-06, SCR-07, SCR-08). */
  movedScratch: (fromPath: string, toPath: string | null) => Promise<void>;
  /** Applies a WatchScratches stream event to open scratch tabs with self-save suppression (Implements: SCR-05). */
  handleScratchEvent: (ev: WatchScratchesResponse) => void;
  /** Returns the active editor tab's selected text and file extension, if non-empty (Implements: SCR-04). */
  activeSelection: () => { text: string; ext: string } | null;
  /** Opens a web page in a tab of its own (spec_038_electron EL-100); returns the tab's path. */
  openWeb: (url: string, profile?: string, reach?: PageReach) => string;
  /** Shows the agent's watched view id as a tab (spec_050_agent_browser AB-03). */
  openAgentWeb: (id: string) => void;
  /** What a web tab's preview said of its page. */
  setWeb: (path: string, page: Partial<WebPage>) => void;
  /** Replaces a tab's text (the visual editor's Markdown), as an edit. */
  setText: (path: string, text: string) => void;
  /** The language servers' hooks, for the visual editor's code blocks (none: no servers). */
  language?: LanguageHooks;
  dirtyCount: number;
}

// Closes a web tab's page in the window, and forgets it was opened.
function closePreview(id: string) {
  openedPreviews.delete(id);
  void previewClose(id);
}

/**
 * A workspace's open files: loading, saving (refused over someone else's
 * change), reloading, and noticing changes made elsewhere.
 */
export function useEditor(dir: string, language?: Omit<LanguageHooks, "open">): EditorModel {
  const [tabs, setTabs] = useState<Tab[]>([]);
  const [layout, setLayoutState] = useState<EditorLayout>(() => createInitialLayout());
  const [target, setTarget] = useState<Target | null>(null);
  const [wrap, setWrap] = useState(false);
  const states = useRef(new Map<string, EditorState>());
  const saved = useRef(new Map<string, string>());
  const docListeners = useRef(new Map<string, Set<(doc: string, sourceId?: string) => void>>());
  const scratchTimers = useRef(new Map<string, ReturnType<typeof setTimeout>>());
  const lastSavedScratch = useRef(new Map<string, string>());
  const pristineEmptyRef = useRef(new Set<string>());
  const tabsRef = useRef(tabs);
  tabsRef.current = tabs;
  const layoutRef = useRef(layout);
  layoutRef.current = layout;
  const active = findGroup(layout.root, layout.focusedGroupId)?.active ?? null;
  const activeRef = useRef(active);
  activeRef.current = active;
  // Keeps per-directory tabs & split layout when switching between main checkout and worktrees (Implements: DESK-07, DSK-112, DESK-14).
  const dirRef = useRef(dir);
  const mountedRef = useRef(true);
  const byDir = useRef(new Map<string, { tabs: Tab[]; layout: EditorLayout; states: Map<string, EditorState>; saved: Map<string, string> }>());

  const updateLayout = useCallback((fn: (l: EditorLayout) => EditorLayout): EditorLayout => {
    const next = fn(layoutRef.current);
    layoutRef.current = next;
    activeRef.current = findGroup(next.root, next.focusedGroupId)?.active ?? null;
    setLayoutState(next);
    return next;
  }, []);

  const notifyDoc = useCallback((path: string, doc: string, sourceId?: string) => {
    const listeners = docListeners.current.get(path);
    if (!listeners) return;
    for (const fn of listeners) fn(doc, sourceId);
  }, []);

  const subscribeDoc = useCallback((path: string, fn: (doc: string, sourceId?: string) => void) => {
    let listeners = docListeners.current.get(path);
    if (!listeners) {
      listeners = new Set();
      docListeners.current.set(path, listeners);
    }
    listeners.add(fn);
    return () => {
      const set = docListeners.current.get(path);
      if (!set) return;
      set.delete(fn);
      if (set.size === 0) docListeners.current.delete(path);
    };
  }, []);

  const keepState = useCallback(
    (path: string, s: EditorState, sourceId?: string) => {
      const prevDoc = states.current.get(path)?.doc.toString();
      states.current.set(path, s);
      const nextDoc = s.doc.toString();
      if (prevDoc !== undefined && nextDoc !== prevDoc) notifyDoc(path, nextDoc, sourceId);
    },
    [notifyDoc],
  );

  useEffect(() => {
    const prev = dirRef.current;
    if (prev === dir) return;
    for (const timer of scratchTimers.current.values()) clearTimeout(timer);
    scratchTimers.current.clear();
    byDir.current.set(prev, {
      tabs: tabsRef.current,
      layout: layoutRef.current,
      states: states.current,
      saved: saved.current,
    });
    dirRef.current = dir;
    const restored = byDir.current.get(dir);
    if (restored) {
      states.current = restored.states;
      saved.current = restored.saved;
      tabsRef.current = restored.tabs;
      layoutRef.current = restored.layout;
      activeRef.current = findGroup(restored.layout.root, restored.layout.focusedGroupId)?.active ?? null;
      setTabs(restored.tabs);
      setLayoutState(restored.layout);
    } else {
      const fresh = createInitialLayout();
      states.current = new Map();
      saved.current = new Map();
      tabsRef.current = [];
      layoutRef.current = fresh;
      activeRef.current = null;
      setTabs([]);
      setLayoutState(fresh);
    }
    setTarget(null);
  }, [dir]);

  const patch = useCallback((path: string, p: Partial<Tab>) => setTabs((ts) => ts.map((t) => (t.path === path ? { ...t, ...p } : t))), []);
  // The language servers' hooks; open is the model's own (defined below).
  const hooks = useRef(language);
  hooks.current = language;
  const openRef = useRef<EditorModel["open"]>(() => {});
  const saveRef = useRef<EditorModel["save"]>(async () => false);

  const clearScratchTimer = useCallback((path: string) => {
    const existing = scratchTimers.current.get(path);
    if (existing !== undefined) {
      clearTimeout(existing);
      scratchTimers.current.delete(path);
    }
  }, []);

  const scheduleScratchSave = useCallback(
    (path: string) => {
      clearScratchTimer(path);
      const timer = setTimeout(() => {
        scratchTimers.current.delete(path);
        void saveRef.current(path);
      }, scratchAutoSaveMs);
      scratchTimers.current.set(path, timer);
    },
    [clearScratchTimer],
  );

  // A new editor state for text; its changes mark the tab dirty (and trigger 500ms auto-save for scratches; SCR-05).
  const makeState = useCallback(
    async (path: string, text: string, readOnly = false) => {
      const isScratch = isScratchPath(path);
      const langPath = isScratch ? scratchName(path) : path;
      const lang = await languageSupport(langPath);
      saved.current.set(path, text);
      const h = hooks.current;
      // A file the editor has no grammar for is coloured by its server (VE-38); scratches skip LSP.
      const servers = !isScratch && h ? languageExtension(dir, path, { ...h, open: (p, line, column) => openRef.current(p, line, column) }, undefined, !languageOf(path)) : [];
      const s = fileState(
        text,
        lang,
        {
          save: () => void saveRef.current(path),
          changed: (st) => {
            const cur = st.doc.toString();
            const dirty = cur !== saved.current.get(path);
            if (isScratch) {
              if (pristineEmptyRef.current.has(path)) {
                pristineEmptyRef.current.delete(path);
                const existingTab = tabsRef.current.find((t) => t.path === path);
                if (existingTab?.scratch?.pristineEmpty) {
                  patch(path, { scratch: { ...existingTab.scratch, pristineEmpty: false }, dirty });
                }
              }
              if (dirty) scheduleScratchSave(path);
              else clearScratchTimer(path);
            }
            if (tabsRef.current.find((t) => t.path === path)?.dirty !== dirty) patch(path, { dirty });
          },
        },
        false,
        [servers, secretCompletion(dir)],
        true,
        readOnly,
      );
      states.current.set(path, s);
      notifyDoc(path, text);
      return s;
    },
    [dir, patch, scheduleScratchSave, clearScratchTimer, notifyDoc],
  );

  // Loads path's text; with keepEdits (a reload because the file changed
  // on disk), edits made while it was read are kept, the change on disk
  // then shown as a conflict, never dropped.
  const load = useCallback(
    async (path: string, keepEdits = false) => {
      try {
        if (isScratchPath(path)) {
          const ref = scratchRefFromPath(path, dir);
          if (!ref) throw new Error(`Invalid scratch path: ${path}`);
          const res = await scratches.readScratch({ ref });
          if (!mountedRef.current || dirRef.current !== dir) return;
          const text = decoder.decode(res.content);
          const now = states.current.get(path)?.doc.toString();
          if (keepEdits && now !== undefined && now !== saved.current.get(path)) {
            patch(path, { dirty: true, disk: "changed" });
            return;
          }
          if (text.length > 0) pristineEmptyRef.current.delete(path);
          lastSavedScratch.current.set(path, text);
          await makeState(path, text, false);
          if (!mountedRef.current || dirRef.current !== dir) return;
          const version = `${res.entry?.updatedAt?.seconds ?? 0n}:${res.entry?.updatedAt?.nanos ?? 0}`;
          const existing = tabsRef.current.find((t) => t.path === path);
          const scratchMeta = existing?.scratch
            ? { ...existing.scratch, pristineEmpty: pristineEmptyRef.current.has(path) }
            : { scope: ref.scope, workspaceId: ref.workspaceId, name: ref.name, pristineEmpty: pristineEmptyRef.current.has(path) };
          patch(path, {
            version,
            size: Number(res.entry?.sizeBytes ?? res.content.byteLength),
            binary: false,
            tooLarge: false,
            agentRule: "",
            readOnly: false,
            scratch: scratchMeta,
            loading: false,
            error: undefined,
            dirty: false,
            disk: undefined,
            conflict: undefined,
          });
          return;
        }
        const f = await files.readFile({ workspace: dir, path });
        if (!mountedRef.current || dirRef.current !== dir) return;
        const info = { version: f.version, size: Number(f.size), binary: f.binary, tooLarge: f.tooLarge, agentRule: f.agentRule, readOnly: f.readOnly };
        const now = states.current.get(path)?.doc.toString();
        if (keepEdits && now !== undefined && now !== saved.current.get(path)) {
          const cur = states.current.get(path);
          if (cur) states.current.set(path, withReadOnly(cur, f.readOnly));
          patch(path, { dirty: true, disk: "changed", readOnly: f.readOnly, agentRule: f.agentRule });
          return;
        }
        if (!f.binary && !f.tooLarge) await makeState(path, f.text, f.readOnly);
        if (!mountedRef.current || dirRef.current !== dir) return;
        patch(path, { ...info, loading: false, error: undefined, dirty: false, disk: undefined, conflict: undefined });
      } catch (e) {
        if (!mountedRef.current || dirRef.current !== dir) return;
        patch(path, { loading: false, error: message(e) });
      }
    },
    [dir, makeState, patch],
  );

  const ensureOpenTab = useCallback(
    (path: string, opts?: { pristineEmpty?: boolean }): boolean => {
      if (isScratchPath(path)) {
        const parsed = parseScratchPath(path);
        if (!parsed) return false;
        if (tabsRef.current.some((t) => t.path === path)) return true;
        if (opts?.pristineEmpty) pristineEmptyRef.current.add(path);
        else pristineEmptyRef.current.delete(path);
        const tab: Tab = {
          path,
          name: parsed.name,
          loading: true,
          version: "",
          size: 0,
          binary: false,
          tooLarge: false,
          agentRule: "",
          readOnly: false,
          dirty: false,
          scratch: {
            scope: parsed.scope,
            workspaceId: parsed.scope === ScratchScope.WORKSPACE ? dir : "",
            name: parsed.name,
            pristineEmpty: Boolean(opts?.pristineEmpty),
          },
        };
        tabsRef.current = [...tabsRef.current, tab];
        setTabs((ts) => (ts.some((t) => t.path === path) ? ts : [...ts, tab]));
        void load(path);
        return true;
      }
      if (isWebPath(path)) return tabsRef.current.some((t) => t.path === path);
      if (tabsRef.current.some((t) => t.path === path)) return true;
      const tab: Tab = {
        path,
        name: nameOf(path),
        loading: true,
        version: "",
        size: 0,
        binary: false,
        tooLarge: false,
        agentRule: "",
        readOnly: false,
        dirty: false,
      };
      tabsRef.current = [...tabsRef.current, tab];
      setTabs((ts) => (ts.some((t) => t.path === path) ? ts : [...ts, tab]));
      void load(path);
      return true;
    },
    [dir, load],
  );

  const openScratch = useCallback(
    (path: string, opts?: { pristineEmpty?: boolean }) => {
      if (!ensureOpenTab(path, opts)) return;
      updateLayout((l) => openInGroup(l, l.focusedGroupId, path));
      setTarget(null);
    },
    [ensureOpenTab, updateLayout],
  );

  const open = useCallback(
    (path: string, line?: number, column?: number, find?: string[]) => {
      if (isScratchPath(path)) {
        openScratch(path);
        return;
      }
      updateLayout((l) => openInGroup(l, l.focusedGroupId, path));
      setTarget(line ? { path, line, column, find } : null);
      ensureOpenTab(path);
    },
    [ensureOpenTab, openScratch, updateLayout],
  );

  // Opens path in a new split group relative to the currently focused group (Implements: DESK-14).
  const openTo = useCallback(
    (path: string, direction: SplitDirection, line?: number, column?: number, find?: string[]) => {
      if (isScratchPath(path) && !parseScratchPath(path)) return;
      ensureOpenTab(path);
      updateLayout((l) => splitGroup(l, l.focusedGroupId, path, direction, { move: isWebPath(path) }));
      setTarget(line ? { path, line, column, find } : null);
    },
    [ensureOpenTab, updateLayout],
  );

  const focusGroup = useCallback(
    (groupId: string) => {
      updateLayout((l) => focusLayoutGroup(l, groupId));
    },
    [updateLayout],
  );

  const isGroupFocused = useCallback((groupId: string) => layoutRef.current.focusedGroupId === groupId, []);

  const activateInGroup = useCallback(
    (groupId: string, path: string) => {
      updateLayout((l) => openInGroup(l, groupId, path));
    },
    [updateLayout],
  );

  const activate = useCallback(
    (path: string) => {
      updateLayout((l) => {
        const focused = findGroup(l.root, l.focusedGroupId);
        if (focused?.tabs.includes(path)) return openInGroup(l, focused.id, path);
        const holder = allGroups(l.root).find((g) => g.tabs.includes(path));
        return openInGroup(l, holder ? holder.id : l.focusedGroupId, path);
      });
    },
    [updateLayout],
  );

  // Splits groupId in direction with path (moving web: tabs rather than duplicating; Implements: DESK-14).
  const splitTab = useCallback(
    (groupId: string, path: string, direction: SplitDirection) => {
      updateLayout((l) => splitGroup(l, groupId, path, direction, { move: isWebPath(path) }));
    },
    [updateLayout],
  );

  const moveTab = useCallback(
    (fromGroupId: string, path: string, toGroupId: string, toIndex?: number) => {
      updateLayout((l) => moveTabToGroup(l, fromGroupId, path, toGroupId, toIndex));
    },
    [updateLayout],
  );

  const setSplitRatio = useCallback(
    (splitId: string, ratio: number) => {
      updateLayout((l) => setLayoutSplitRatio(l, splitId, ratio));
    },
    [updateLayout],
  );

  openRef.current = open;

  const hasServers = !!language;
  const languageHooks = useMemo<LanguageHooks | undefined>(
    () =>
      hasServers
        ? {
            open: (p, line, column) => openRef.current(p, line, column),
            outside: (loc) => hooks.current?.outside(loc),
            markdown: (md) => hooks.current?.markdown(md) ?? { dom: document.createElement("div"), destroy: () => {} },
          }
        : undefined,
    [hasServers],
  );

  const disposePaths = useCallback(
    (paths: readonly string[]) => {
      if (paths.length === 0) return;
      const closed = new Set(paths);
      for (const path of closed) {
        clearScratchTimer(path);
        if (isWebPath(path)) closePreview(webId(path));
        if (isScratchPath(path)) {
          const ref = scratchRefFromPath(path, dir);
          const curText = states.current.get(path)?.doc.toString();
          // Implements: SCR-08 — auto-prune newly created empty scratches closed without edits.
          if (pristineEmptyRef.current.has(path) && (curText === undefined || curText === "") && ref) {
            void scratches.deleteScratch({ ref }).catch(() => {});
          } else if (curText !== undefined && curText !== saved.current.get(path) && ref) {
            // Flush pending debounced edit before closing (SCR-05).
            lastSavedScratch.current.set(path, curText);
            void scratches.writeScratch({ ref, content: encoder.encode(curText) }).catch(() => {});
          }
          pristineEmptyRef.current.delete(path);
          lastSavedScratch.current.delete(path);
        } else {
          languageSession(dir).close(path);
        }
        states.current.delete(path);
        saved.current.delete(path);
      }
      tabsRef.current = tabsRef.current.filter((t) => !closed.has(t.path));
      setTabs((ts) => ts.filter((t) => !closed.has(t.path)));
    },
    [dir, clearScratchTimer],
  );

  const closeManyInGroup = useCallback(
    (groupId: string, paths: readonly string[]) => {
      const res = closeManyInLayoutGroup(layoutRef.current, groupId, paths);
      layoutRef.current = res.layout;
      activeRef.current = findGroup(res.layout.root, res.layout.focusedGroupId)?.active ?? null;
      setLayoutState(res.layout);
      disposePaths(res.removedPaths);
    },
    [disposePaths],
  );

  const closeInGroup = useCallback((groupId: string, path: string) => closeManyInGroup(groupId, [path]), [closeManyInGroup]);
  const closeMany = useCallback((paths: readonly string[]) => closeManyInGroup(layoutRef.current.focusedGroupId, paths), [closeManyInGroup]);
  const close = useCallback((path: string) => closeInGroup(layoutRef.current.focusedGroupId, path), [closeInGroup]);

  const save = useCallback(
    async (path: string, overwrite = false): Promise<boolean> => {
      const tab = tabsRef.current.find((t) => t.path === path);
      const s = states.current.get(path);
      if (!tab || !s || tab.readOnly) return false;
      const text = s.doc.toString();
      if (isScratchPath(path)) {
        clearScratchTimer(path);
        const ref = scratchRefFromPath(path, dir);
        if (!ref) return false;
        const bytes = encoder.encode(text);
        // Record saved text before RPC so synchronous watch events are recognized as self-echoes (SCR-05).
        lastSavedScratch.current.set(path, text);
        try {
          const res = await scratches.writeScratch({ ref, content: bytes });
          if (!mountedRef.current || dirRef.current !== dir) return false;
          saved.current.set(path, text);
          const now = states.current.get(path)?.doc.toString();
          const version = `${res.entry?.updatedAt?.seconds ?? 0n}:${res.entry?.updatedAt?.nanos ?? 0}`;
          patch(path, {
            version,
            dirty: now !== text,
            disk: undefined,
            conflict: undefined,
            size: Number(res.entry?.sizeBytes ?? bytes.byteLength),
          });
          return true;
        } catch (e) {
          if (!mountedRef.current || dirRef.current !== dir) return false;
          patch(path, { error: message(e) });
          return false;
        }
      }
      const version = overwrite && tab.conflict !== undefined ? tab.conflict : tab.version;
      try {
        const res = await files.writeFile({ workspace: dir, path, text, version });
        saved.current.set(path, text);
        const now = states.current.get(path)?.doc.toString();
        patch(path, { version: res.version, dirty: now !== text, disk: undefined, conflict: undefined, size: encoder.encode(text).length });
        return true;
      } catch (e) {
        if (reason(e) === "FILE_CHANGED") {
          patch(path, { conflict: errorMeta(e, "current_version") });
          return false;
        }
        if (reason(e) === "READ_ONLY") {
          const cur = states.current.get(path);
          if (cur) states.current.set(path, withReadOnly(cur, true));
          patch(path, { readOnly: true });
          return false;
        }
        patch(path, { error: message(e) });
        return false;
      }
    },
    [dir, patch, clearScratchTimer],
  );
  saveRef.current = save;

  const reload = useCallback(async (path: string) => {
    patch(path, { loading: true });
    await load(path);
  }, [load, patch]);

  const check = useCallback(async () => {
    const open = tabsRef.current.filter((t) => !t.loading && !t.error && !t.web && !t.scratch);
    if (open.length === 0) return;
    let versions: Record<string, string>;
    try {
      versions = (await files.statFiles({ workspace: dir, paths: open.map((t) => t.path) })).versions;
    } catch {
      return; // the service is away; the next check will tell
    }
    for (const t of open) {
      const v = versions[t.path] ?? "";
      if (v === t.version || (t.conflict !== undefined && v === t.conflict)) {
        if (t.disk === "deleted" && v !== "") patch(t.path, { disk: undefined }); // back as it was (the tree's Undo)
        continue;
      }
      if (v === "") patch(t.path, { disk: "deleted" });
      else if (!t.dirty) void load(t.path, true);
      else patch(t.path, { disk: "changed" });
    }
  }, [dir, load, patch]);

  const moved = useCallback(
    (from: string, to: string | null) => {
      const affected = tabsRef.current.filter((t) => t.path === from || t.path.startsWith(from + "/"));
      for (const t of affected) {
        if (to === null) {
          patch(t.path, { disk: "deleted" });
          continue;
        }
        const next = to + t.path.slice(from.length);
        languageSession(dir).moved(t.path, next);
        const s = states.current.get(t.path);
        if (s) states.current.set(next, s);
        const sv = saved.current.get(t.path);
        if (sv !== undefined) saved.current.set(next, sv);
        states.current.delete(t.path);
        saved.current.delete(t.path);
        patch(t.path, { path: next, name: nameOf(next) });
        updateLayout((l) => renamePathInAllGroups(l, t.path, next));
      }
    },
    [dir, patch, updateLayout],
  );

  // Updates an open scratch tab after rename, language/type change, transfer, or deletion (Implements: SCR-06, SCR-07, SCR-08).
  const movedScratch = useCallback(
    async (fromPath: string, toPath: string | null) => {
      if (!tabsRef.current.some((t) => t.path === fromPath)) return;
      clearScratchTimer(fromPath);
      if (toPath === null) {
        pristineEmptyRef.current.delete(fromPath);
        lastSavedScratch.current.delete(fromPath);
        states.current.delete(fromPath);
        saved.current.delete(fromPath);
        updateLayout((l) => removePathFromAllGroups(l, fromPath));
        tabsRef.current = tabsRef.current.filter((t) => t.path !== fromPath);
        setTabs((ts) => ts.filter((t) => t.path !== fromPath));
        return;
      }
      const parsed = parseScratchPath(toPath);
      if (!parsed) return;
      const prevState = states.current.get(fromPath);
      const prevSaved = saved.current.get(fromPath);
      const prevLast = lastSavedScratch.current.get(fromPath);
      const wasPristine = pristineEmptyRef.current.has(fromPath);
      const text = prevState?.doc.toString() ?? prevSaved ?? "";
      pristineEmptyRef.current.delete(fromPath);
      if (wasPristine) pristineEmptyRef.current.add(toPath);
      if (prevLast !== undefined) lastSavedScratch.current.set(toPath, prevLast);
      lastSavedScratch.current.delete(fromPath);
      states.current.delete(fromPath);
      saved.current.delete(fromPath);
      // Rebuild EditorState so CodeMirror reloads syntax highlighting for the new extension (SCR-06).
      const rebuilt = await makeState(toPath, text, false);
      if (!mountedRef.current || dirRef.current !== dir) return;
      if (prevSaved !== undefined) saved.current.set(toPath, prevSaved);
      if (prevState) {
        const sel = prevState.selection.main;
        const maxPos = rebuilt.doc.length;
        const clamped = rebuilt.update({ selection: { anchor: Math.min(sel.anchor, maxPos), head: Math.min(sel.head, maxPos) } }).state;
        states.current.set(toPath, clamped);
      }
      setTabs((ts) =>
        ts.map((t) =>
          t.path === fromPath
            ? {
                ...t,
                path: toPath,
                name: parsed.name,
                scratch: {
                  scope: parsed.scope,
                  workspaceId: parsed.scope === ScratchScope.WORKSPACE ? dir : "",
                  name: parsed.name,
                  pristineEmpty: wasPristine,
                },
              }
            : t,
        ),
      );
      updateLayout((l) => renamePathInAllGroups(l, fromPath, toPath));
    },
    [dir, clearScratchTimer, makeState, updateLayout],
  );

  // Syncs open scratch tabs with WatchScratches while suppressing self-triggered reload loops (Implements: SCR-05).
  const handleScratchEvent = useCallback(
    (ev: WatchScratchesResponse) => {
      const entry = ev.entry;
      const ref = entry?.ref;
      if (!entry || !ref) return;
      if (ref.scope === ScratchScope.WORKSPACE && ref.workspaceId && ref.workspaceId !== dirRef.current) return;
      const path = scratchPath(ref.scope, ref.name);
      const tab = tabsRef.current.find((t) => t.path === path);
      if (!tab || tab.loading) return;
      if (ev.type === WatchScratchesResponse_EventType.DELETED) {
        patch(path, { disk: "deleted" });
        return;
      }
      if (ev.type !== WatchScratchesResponse_EventType.UPDATED && ev.type !== WatchScratchesResponse_EventType.CREATED) return;
      void scratches
        .readScratch({ ref })
        .then(async (res) => {
          if (!mountedRef.current || dirRef.current !== dir) return;
          const nextText = decoder.decode(res.content);
          const curDoc = states.current.get(path)?.doc.toString();
          if (nextText === lastSavedScratch.current.get(path) || nextText === curDoc) {
            if (tabsRef.current.find((t) => t.path === path)?.disk) patch(path, { disk: undefined });
            return;
          }
          const latestTab = tabsRef.current.find((t) => t.path === path);
          if (!latestTab) return;
          if (latestTab.dirty || scratchTimers.current.has(path)) {
            patch(path, { disk: "changed" });
            return;
          }
          if (nextText.length > 0) pristineEmptyRef.current.delete(path);
          lastSavedScratch.current.set(path, nextText);
          await makeState(path, nextText, false);
          if (!mountedRef.current || dirRef.current !== dir) return;
          const version = `${res.entry?.updatedAt?.seconds ?? 0n}:${res.entry?.updatedAt?.nanos ?? 0}`;
          patch(path, {
            version,
            size: Number(res.entry?.sizeBytes ?? res.content.byteLength),
            dirty: false,
            disk: undefined,
            error: undefined,
          });
        })
        .catch(() => {});
    },
    [dir, makeState, patch],
  );

  // Captures active editor selection + source file extension for "Create from Selection" (Implements: SCR-04).
  const activeSelection = useCallback((): { text: string; ext: string } | null => {
    const path = activeRef.current;
    if (!path) return null;
    const st = states.current.get(path);
    if (!st) return null;
    const sel = st.selection.main;
    if (sel.empty) return null;
    return { text: st.sliceDoc(sel.from, sel.to), ext: extensionFromPath(path) };
  }, []);

  const openWeb = useCallback(
    (url: string, profile?: string, reach?: PageReach) => {
      const path = webPath(newWebId());
      const tab: Tab = {
        path,
        name: webTabName(url, ""),
        loading: false,
        version: "",
        size: 0,
        binary: false,
        tooLarge: false,
        agentRule: "",
        readOnly: false,
        dirty: false,
        web: { url, title: "", loading: true, back: false, forward: false, ...(profile ? { profile } : {}), ...(reach ? { reach } : {}) },
      };
      tabsRef.current = [...tabsRef.current, tab];
      setTabs((ts) => [...ts, tab]);
      updateLayout((l) => openInGroup(l, l.focusedGroupId, path));
      setTarget(null);
      return path;
    },
    [updateLayout],
  );
  // The agent's watched view (AB-03), shown as a tab it drives.
  const openAgentWeb = useCallback(
    (id: string) => {
      const path = webPath(id);
      if (!tabsRef.current.some((t) => t.path === path)) {
        const tab: Tab = {
          path,
          name: "Blitz",
          loading: false,
          version: "",
          size: 0,
          binary: false,
          tooLarge: false,
          agentRule: "",
          readOnly: false,
          dirty: false,
          web: { url: "about:blank", title: "", loading: true, back: false, forward: false, agent: true },
        };
        tabsRef.current = [...tabsRef.current, tab];
        setTabs((ts) => (ts.some((t) => t.path === path) ? ts : [...ts, tab]));
      }
      updateLayout((l) => openInGroup(l, l.focusedGroupId, path));
      setTarget(null);
    },
    [updateLayout],
  );
  const setWeb = useCallback(
    (path: string, page: Partial<WebPage>) =>
      setTabs((ts) =>
        ts.map((t) => {
          if (t.path !== path || !t.web) return t;
          const web = { ...t.web, ...page };
          return { ...t, web, name: webTabName(web.url, web.title) };
        }),
      ),
    [],
  );

  // A closed (or remounted) workspace's web pages and language documents
  // go with it, rather than running on unseen (across main checkout and worktrees).
  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      for (const timer of scratchTimers.current.values()) clearTimeout(timer);
      scratchTimers.current.clear();
      for (const t of tabsRef.current) if (t.web) closePreview(webId(t.path));
      endLanguageSession(dirRef.current);
      for (const [d, snap] of byDir.current) {
        for (const t of snap.tabs) if (t.web) closePreview(webId(t.path));
        if (d !== dirRef.current) endLanguageSession(d);
      }
      byDir.current.clear();
    };
  }, []);

  // The window says when a web tab's page changes (its address, title, loading).
  useEffect(() => onPreviewState(({ id, ...page }) => setWeb(webPath(id), page)), [setWeb]);

  const refreshMeta = useCallback(async () => {
    const openTabs = tabsRef.current.filter((t) => !t.loading && !t.error && !t.web && !t.scratch);
    for (const tab of openTabs) {
      try {
        const f = await files.readFile({ workspace: dir, path: tab.path });
        if (f.readOnly !== tab.readOnly || f.agentRule !== tab.agentRule) {
          const cur = states.current.get(tab.path);
          if (cur) states.current.set(tab.path, withReadOnly(cur, f.readOnly));
          patch(tab.path, { readOnly: f.readOnly, agentRule: f.agentRule });
        }
      } catch {
        // Removed/unreadable roots are reported via check() below.
      }
    }
    await check();
  }, [check, dir, patch]);

  // The visual editor's Markdown, as the smallest change to the tab's text,
  // so the source's history and the dirty dot follow it.
  const setText = useCallback(
    (path: string, text: string) => {
      if (tabsRef.current.find((t) => t.path === path)?.readOnly) return;
      const s = states.current.get(path);
      if (!s) return;
      const cur = s.doc.toString();
      if (cur === text) return;
      let start = 0;
      let curEnd = cur.length;
      let nextEnd = text.length;
      while (start < curEnd && start < nextEnd && cur.charCodeAt(start) === text.charCodeAt(start)) start++;
      while (curEnd > start && nextEnd > start && cur.charCodeAt(curEnd - 1) === text.charCodeAt(nextEnd - 1)) {
        curEnd--;
        nextEnd--;
      }
      const next = s.update({ changes: { from: start, to: curEnd, insert: text.slice(start, nextEnd) }, userEvent: "input.visual" }).state;
      states.current.set(path, next);
      notifyDoc(path, text);
      const isScratch = isScratchPath(path);
      if (!isScratch) languageSession(dir).change(path, text);
      const dirty = text !== saved.current.get(path);
      if (isScratch) {
        if (pristineEmptyRef.current.has(path)) {
          pristineEmptyRef.current.delete(path);
          const existingTab = tabsRef.current.find((t) => t.path === path);
          if (existingTab?.scratch?.pristineEmpty) {
            patch(path, { scratch: { ...existingTab.scratch, pristineEmpty: false }, dirty });
          }
        }
        if (dirty) scheduleScratchSave(path);
        else clearScratchTimer(path);
      }
      if (tabsRef.current.find((t) => t.path === path)?.dirty !== dirty) patch(path, { dirty });
    },
    [dir, patch, scheduleScratchSave, clearScratchTimer, notifyDoc],
  );

  return useMemo(
    () => ({
      dir,
      tabs,
      active,
      layout,
      target,
      wrap,
      setWrap,
      state: (p: string) => states.current.get(p),
      keepState,
      subscribeDoc,
      clearTarget: () => setTarget(null),
      open,
      openTo,
      openScratch,
      activate,
      focusGroup,
      isGroupFocused,
      activateInGroup,
      splitTab,
      close,
      closeMany,
      closeInGroup,
      closeManyInGroup,
      moveTab,
      setSplitRatio,
      save,
      reload,
      check,
      refreshMeta,
      moved,
      movedScratch,
      handleScratchEvent,
      activeSelection,
      openWeb,
      openAgentWeb,
      setWeb,
      setText,
      language: languageHooks,
      dirtyCount: tabs.filter((t) => t.dirty && !t.scratch).length,
    }),
    [
      dir,
      tabs,
      active,
      layout,
      target,
      wrap,
      keepState,
      subscribeDoc,
      open,
      openTo,
      openScratch,
      activate,
      focusGroup,
      isGroupFocused,
      activateInGroup,
      splitTab,
      close,
      closeMany,
      closeInGroup,
      closeManyInGroup,
      moveTab,
      setSplitRatio,
      save,
      reload,
      check,
      refreshMeta,
      moved,
      movedScratch,
      handleScratchEvent,
      activeSelection,
      openWeb,
      openAgentWeb,
      setWeb,
      setText,
      languageHooks,
    ],
  );
}
