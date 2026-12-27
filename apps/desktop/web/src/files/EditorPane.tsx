/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { lazy, Suspense, useCallback, useEffect, useMemo, useRef, useState, type CSSProperties, type DragEvent as ReactDragEvent } from "react";
import { openSearchPanel } from "@codemirror/search";
import { mdiAlertCircleOutline, mdiArrowCollapse, mdiArrowExpand, mdiArrowExpandHorizontal, mdiAt, mdiChevronRight, mdiClose, mdiCodeTags, mdiCogOutline, mdiCommentPlusOutline, mdiContentCopy, mdiContentSave, mdiDockBottom, mdiDockLeft, mdiDockRight, mdiDockTop, mdiDownloadOutline, mdiExport, mdiFileExcelBoxOutline, mdiFileMoveOutline, mdiFilePdfBox, mdiFilePowerpointBoxOutline, mdiFileTreeOutline, mdiFileWordBoxOutline, mdiHistory, mdiLoading, mdiLockOutline, mdiMagnify, mdiMessagePlusOutline, mdiViewSplitVertical, mdiWeb, mdiWebPlus, mdiWrap } from "@mdi/js";
import { files } from "../api";
import { formatLineRange, scratchBlock } from "../attachments";
import { canCall, canPreview, printPDF } from "../desktop";
import { canSandboxInstall, findToolForLanguage, phaseLabel } from "../environment/format";
import { useEnvironment } from "../environment/useEnvironment";
import { message } from "../errors";
import { addReviewComment, addToContext, addWeb, changeScratchType, compose, findInFileEvent, openFile, openSettings, openWeb, showHistory, showView } from "../events";
import { ToolStatus } from "../gen/blitz/v1/environment_pb";
import { FindBar } from "./FindBar";
import { EditorView } from "@codemirror/view";
import { formatBytes } from "../bytes";
import { t, tn } from "../i18n";
import { Button, ContextMenu, Dialog, Icon, IconButton, Menu, Segmented, useSnackbar, type MenuEntry } from "@blitz/webui";
import { Preview } from "./Preview";
import { WebPreview } from "./WebPreview";
import { isWebPath } from "./webTabs";
import { ScratchScope } from "../gen/blitz/v1/scratch_pb";
import { isScratchPath, parseScratchPath, scratchMaxAttachBytes, scratchName } from "./scratchTabs";
import { LargeScratchAttachDialog } from "./ScratchTypePicker";
// The visual editor (TipTap) loads with the first Markdown file shown in it.
const VisualEditor = lazy(() => import("./visual/VisualEditor").then((m) => ({ default: m.VisualEditor })));
import type { VisualSpot } from "./visual/VisualEditor";
import { defaultView, previewKind, previewOnly, type View } from "./previewKind";
import type { Cursor } from "../status";
import { ServerState } from "../gen/blitz/v1/language_pb";
import { languageSession, type LanguageStatus } from "./language";
import { goToLine, languageOf, remoteSyncAnnotation, setReadOnly, setWrap } from "./codemirror";
import { countGroupsWithPath, EDITOR_TAB_DRAG_TYPE, parseTabDrag, serializeTabDrag, type SplitDirection } from "./editorGroups";
import { insertMarkdown, insertsIn, readDocDrop, spaced } from "./docDrop";
import { isAbsPath, tabBreadcrumbs, type ExternalRootInfo } from "./roots";
import { dragType } from "./tree";
import { fileIcon } from "./icons";
import type { EditorModel, Tab } from "./useEditor";
import { tabsToClose, type CloseWhich } from "./tabMenu";
import { useEditorZoom } from "./zoom";
import { useAdvanced, useApp } from "../state";
import { exportPath, paperFor, pptxExportPrompt, printablePage } from "./printPage";
import { chartSources, drawChartAsPicture, drawChartForPrint, resolveChartRows } from "../charts/chartEngine";
import { drawAsPicture, drawForPrint, mermaidSources } from "../mermaid";

const emptyRoots: readonly ExternalRootInfo[] = [];

/**
 * The editor beside the conversation (spec_029_files §6): the open files'
 * tabs, the active one's path, notes about it, and CodeMirror. One view
 * shows each tab's own state in turn.
 */
export function EditorPane({
  model,
  externalRoots = emptyRoots,
  onReveal,
  onCursor,
  expand,
  onChangeScratchType,
  onPromoteScratch,
  readOnlyWorkspace = false,
  groupId,
  groupTabs,
  groupActive,
  groupFocused = true,
  isSplit = false,
  onFocusGroup,
  onActivateTab,
  onCloseTab,
  onCloseManyTabs,
  onSplitTab,
  onMoveTab,
}: {
  model: EditorModel;
  /** Active mounted external roots for breadcrumbs, links, and drops. */
  externalRoots?: readonly ExternalRootInfo[];
  onReveal: (path: string) => void;
  onCursor?: (c: Cursor | undefined) => void;
  /** The editor expanded over the chat, or not (the tab bar's button). */
  expand?: { expanded: boolean; toggle: () => void };
  /** Invoked when the user clicks "Change Language / Type" on a scratch tab (Implements: SCR-06). */
  onChangeScratchType?: (tab: Tab) => void;
  /** Invoked when the user clicks "Promote to Workspace" on a scratch tab (Implements: SCR-07). */
  onPromoteScratch?: (tab: Tab) => void;
  /** True when the active workspace is read-only (disables Promote to Workspace). */
  readOnlyWorkspace?: boolean;
  /** Split editor group identity and scoped tab handlers (Implements: DESK-14). */
  groupId?: string;
  groupTabs?: readonly Tab[];
  groupActive?: string | null;
  groupFocused?: boolean;
  isSplit?: boolean;
  onFocusGroup?: () => void;
  onActivateTab?: (path: string) => void;
  onCloseTab?: (path: string) => void;
  onCloseManyTabs?: (paths: readonly string[]) => void;
  onSplitTab?: (path: string, direction: SplitDirection) => void;
  onMoveTab?: (fromGroupId: string, path: string, toIndex?: number) => void;
}) {
  const paneTabs = groupTabs ?? model.tabs;
  const paneActive = groupActive !== undefined ? groupActive : model.active;
  const sourceId = groupId ?? "default";
  const sourceIdRef = useRef(sourceId);
  sourceIdRef.current = sourceId;
  const focusedRef = useRef(groupFocused);
  focusedRef.current = groupFocused;
  const programmaticFocus = useRef(false);
  const activateTab = (path: string) => (onActivateTab ? onActivateTab(path) : model.activate(path));
  const closeManyTabs = (paths: readonly string[]) => {
    if (paths.length === 1 && onCloseTab) onCloseTab(paths[0]);
    else if (onCloseManyTabs) onCloseManyTabs(paths);
    else model.closeMany(paths);
  };
  const splitAction = (path: string, direction: SplitDirection) =>
    onSplitTab ? onSplitTab(path, direction) : model.splitTab(groupId ?? model.layout.focusedGroupId, path, direction);

  const externalRootsRef = useRef(externalRoots);
  externalRootsRef.current = externalRoots;
  const advanced = useAdvanced(); // the wrap toggle is advanced
  const host = useRef<HTMLDivElement>(null);
  const view = useRef<EditorView | null>(null);
  const shown = useRef<string | null>(null);
  // Tabs waiting on the unsaved-changes question, and the tab menu (FIL-40a).
  const [closing, setClosing] = useState<Tab[] | null>(null);
  const [tabMenu, setTabMenu] = useState<{ x: number; y: number; path: string } | null>(null);
  // Scratch attach state: per-tab read-only sandbox toggle (SCR-13) and >5 MB soft warning dialog (SCR-12).
  const [sandboxROByTab, setSandboxROByTab] = useState<Readonly<Record<string, boolean>>>({});
  const [largeAttach, setLargeAttach] = useState<{ scope: "workspace" | "global"; name: string; text: string; sizeBytes: number; sandboxReadOnly: boolean } | null>(null);
  const tab = paneTabs.find((x) => x.path === paneActive);
  // A web page's tab (EL-100) shows its page, not a file.
  const web = tab?.web ? (tab as Tab & { web: NonNullable<Tab["web"]> }) : undefined;
  const parsedScratch = tab && !web ? parseScratchPath(tab.path) : null;
  const isScratch = Boolean(tab?.scratch || parsedScratch);
  const isGlobalScratch = tab?.scratch ? tab.scratch.scope === ScratchScope.GLOBAL : parsedScratch?.kind === "global";
  const ready = tab && !web && !tab.loading && !tab.error && !tab.binary && !tab.tooLarge;
  // Images and PDFs show as previews; Markdown and SVG can, and Markdown
  // does when it opens (FIL-54). Scratch files always edit in CodeMirror (SCR-06).
  const kind = tab && !web && !isScratch ? previewKind(tab.path) : null;
  const [views, setViews] = useState<ReadonlyMap<string, View>>(new Map());
  const atLine = groupFocused && !!tab && model.target?.path === tab.path && !!model.target.line;
  // A search hit in Markdown shows in the preview, its words marked.
  const found = useMemo(
    () => (atLine && kind === "markdown" && model.target?.find?.length ? { line: model.target.line ?? 0, terms: model.target.find } : undefined),
    [atLine, kind, model.target],
  );
  const shownAs = tab && (found ? "preview" : atLine && kind !== "table" ? "source" : (views.get(tab.path) ?? defaultView(kind, { atLine, empty: tab.size === 0 })));
  // A table too large for the editor, or not UTF-8, still shows as a table.
  const tableOnly = !!tab && kind === "table" && (tab.tooLarge || tab.binary);
  const showPreview = !!tab && !tab.loading && !tab.error && !!kind && (previewOnly(kind, tab.path) || tableOnly || (ready && shownAs === "preview"));
  const setView = (path: string, v: View) => setViews((m) => (m.get(path) === v ? m : new Map(m).set(path, v)));

  // Keep the view a tab opened in (a jump to a line shows its source), and
  // forget closed tabs'.
  useEffect(() => {
    if (tab && ready && kind && !previewOnly(kind, tab.path) && shownAs && views.get(tab.path) !== shownAs) setView(tab.path, shownAs);
  }, [tab, ready, kind, shownAs, views]);
  useEffect(() => {
    if ([...views.keys()].some((p) => !paneTabs.some((x) => x.path === p))) setViews((m) => new Map([...m].filter(([p]) => paneTabs.some((x) => x.path === p))));
  }, [paneTabs, views]);
  // Each Markdown tab's place in Visual: its cursor and scroll (VE-06b).
  const spots = useRef(new Map<string, VisualSpot>());
  // Each tab's scroll position in the source editor (CodeMirror).
  const sourceScrolls = useRef(new Map<string, { top: number; left: number }>());
  useEffect(() => {
    for (const p of spots.current.keys()) if (!paneTabs.some((x) => x.path === p)) spots.current.delete(p);
    for (const p of sourceScrolls.current.keys()) if (!paneTabs.some((x) => x.path === p)) sourceScrolls.current.delete(p);
  }, [paneTabs]);

  // ⌘⇧V / Ctrl+Shift+V: switch between the source and the preview, while
  // the pane is shown and has the focus (or nothing has: a click in the
  // preview); elsewhere, such as the composer, it still pastes plain text.
  const pane = useRef<HTMLElement>(null);
  const canToggle = !!tab && !!kind && !previewOnly(kind, tab.path) && ready;

  // Export as PDF: the preview, printed by the app's web engine, written
  // beside the file; an existing PDF is replaced only when the user says.
  const snack = useSnackbar();
  const { prefs, theme, update } = useApp();
  const [exporting, setExporting] = useState(false);
  // Markdown in advanced mode is edited where it shows (spec_037_visual_editor
  // VE-01): Visual in Preview's place, except while it prints (Export as
  // PDF prints the preview) or shows a search hit. MDX keeps Preview.
  const visual = advanced && kind === "markdown" && !!tab && !/\.mdx$/i.test(tab.path);
  const showVisual = visual && !!ready && showPreview && !found && !exporting;
  // An export that would replace a file waits for the user to say so.
  type Export = { kind: "pdf" | "docx" | "xlsx"; path: string; out: string; version: string };
  const [replacing, setReplacing] = useState<Export | null>(null);
  const runExport = (e: Export) => void (e.kind === "pdf" ? exportPdf(e.path, e.out, e.version) : e.kind === "docx" ? exportDocx(e.path, e.out, e.version) : exportXlsx(e.path, e.out, e.version));
  const exported = (out: string) =>
    snack(t("desktop.files.exported", { name: out.slice(out.lastIndexOf("/") + 1) }), {
      action: { label: t("desktop.files.open_pdf"), run: () => openFile({ dir: model.dir, path: out }) },
    });
  // Export Markdown tables as Excel (.xlsx).
  const exportXlsx = async (path: string, out: string, version: string) => {
    setExporting(true);
    try {
      const markdown = model.state(path)?.doc.toString() ?? "";
      const { data } = await files.renderXlsx({ workspace: model.dir, markdown });
      await files.writeBinaryFile({ workspace: model.dir, path: out, data, version });
      exported(out);
    } catch (e) {
      snack(t("desktop.files.export_xlsx_failed", { error: message(e) }), { error: true });
    } finally {
      setExporting(false);
    }
  };
  // Export as Word (FS-75): the editor's text, written by the service.
  const exportDocx = async (path: string, out: string, version: string) => {
    setExporting(true);
    try {
      const markdown = model.state(path)?.doc.toString() ?? "";
      // Its diagrams & charts drawn here; any that won't draw stays as code.
      const diagrams = [];
      for (const source of new Set(mermaidSources(markdown))) {
        try {
          diagrams.push({ source, ...(await drawAsPicture(source)) });
        } catch {
          // kept as code
        }
      }
      for (const source of new Set(chartSources(markdown))) {
        try {
          const rows = await resolveChartRows(source, model.dir, path, externalRoots);
          diagrams.push({ source, ...(await drawChartAsPicture(source, rows)) });
        } catch {
          // kept as code
        }
      }
      const { data } = await files.renderDocx({ workspace: model.dir, path, markdown, diagrams });
      await files.writeBinaryFile({ workspace: model.dir, path: out, data, version });
      exported(out);
    } catch (e) {
      snack(t("desktop.files.export_docx_failed", { error: message(e) }), { error: true });
    } finally {
      setExporting(false);
    }
  };
  const exportPdf = async (path: string, pdf: string, version: string) => {
    setExporting(true);
    try {
      const markdown = await renderedPreview(pane.current);
      const html = await printablePage({
        markdown,
        docPath: path,
        title: path.slice(path.lastIndexOf("/") + 1),
        userCss: prefs.markdown_css_light,
        read: (p) => files.readPreview({ workspace: model.dir, path: p }),
        externalRoots: externalRootsRef.current,
        workspaceDir: model.dir,
        redraw: theme === "dark" ? drawForPrint : undefined,
        redrawChart:
          theme === "dark"
            ? async (source) => drawChartForPrint(source, await resolveChartRows(source, model.dir, path, externalRootsRef.current))
            : undefined,
      });
      const data = await printPDF(html, paperFor(navigator.language));
      await files.writeBinaryFile({ workspace: model.dir, path: pdf, data, version });
      exported(pdf);
    } catch (e) {
      snack(t("desktop.files.export_failed", { error: message(e) }), { error: true });
    } finally {
      setExporting(false);
    }
  };
  const exportPptx = (active: Tab) => {
    const markdown = model.state(active.path)?.doc.toString() ?? "";
    const prompt = pptxExportPrompt({
      path: active.path,
      dirty: active.dirty,
      markdown,
      theme: theme === "dark" ? "dark" : "light",
      translate: (key, params) => t(key, params),
    });
    showView({ dir: model.dir, view: "chat" });
    compose({ dir: model.dir, text: prompt, run: true, fresh: true });
  };
  const startExport = async (kind: Export["kind"]) => {
    if (!tab || tab.readOnly) return;
    // A PDF prints the preview.
    if (kind === "pdf" && shownAs !== "preview") setView(tab.path, "preview");
    const ext = kind === "pdf" ? ".pdf" : kind === "docx" ? ".docx" : ".xlsx";
    const out = exportPath(tab.path, ext);
    try {
      const { versions } = await files.statFiles({ workspace: model.dir, paths: [out] });
      const e = { kind, path: tab.path, out, version: versions[out] ?? "" };
      if (e.version) setReplacing(e);
      else runExport(e);
    } catch (e) {
      const errKey = kind === "pdf" ? "desktop.files.export_failed" : kind === "docx" ? "desktop.files.export_docx_failed" : "desktop.files.export_xlsx_failed";
      snack(t(errKey, { error: message(e) }), { error: true });
    }
  };
  // Find in file (FIL-72): Cmd/Ctrl+F, the toolbar, or the palette; the
  // preview's find bar, or CodeMirror's in the source.
  const previewText = showPreview && ready && tab ? model.state(tab.path)?.doc.toString() : undefined;
  const findsPreview = showPreview && kind === "markdown" && previewText !== undefined;
  const findsSource = !!ready && !showPreview;
  const [finding, setFinding] = useState(0); // 0: closed; each ask, one more
  useEffect(() => setFinding(0), [tab?.path, showPreview]);
  const startFind = useCallback(() => {
    if (findsPreview) setFinding((n) => n + 1);
    else if (findsSource && view.current) openSearchPanel(view.current);
  }, [findsPreview, findsSource]);
  const findBox = useCallback(() => pane.current?.querySelector<HTMLElement>(".preview-markdown .markdown") ?? null, []);
  useEffect(() => {
    const onFind = (e: Event) => {
      if (!focusedRef.current) return;
      if ((e as CustomEvent<{ dir: string }>).detail.dir === model.dir) startFind();
    };
    const key = (e: KeyboardEvent) => {
      const p = pane.current;
      const focused = !!p && (p.contains(document.activeElement) || (focusedRef.current && document.activeElement === document.body));
      const inSource = !!document.activeElement?.closest(".cm-editor"); // CodeMirror's own keys
      if (focused && !inSource && p.offsetParent !== null && (e.metaKey || e.ctrlKey) && !e.shiftKey && !e.altKey && e.key.toLowerCase() === "f" && (findsPreview || findsSource)) {
        e.preventDefault();
        startFind();
      }
    };
    window.addEventListener(findInFileEvent, onFind);
    window.addEventListener("keydown", key, true);
    return () => {
      window.removeEventListener(findInFileEvent, onFind);
      window.removeEventListener("keydown", key, true);
    };
  }, [model.dir, startFind, findsPreview, findsSource]);

  useEffect(() => {
    if (!canToggle || !tab) return;
    const key = (e: KeyboardEvent) => {
      const p = pane.current;
      const focused = !!p && (p.contains(document.activeElement) || (focusedRef.current && document.activeElement === document.body));
      if (focused && p.offsetParent !== null && (e.metaKey || e.ctrlKey) && e.shiftKey && e.key.toLowerCase() === "v") {
        e.preventDefault();
        setView(tab.path, shownAs === "preview" ? "source" : "preview");
      }
    };
    window.addEventListener("keydown", key, true);
    return () => window.removeEventListener("keydown", key, true);
  }, [canToggle, tab, shownAs]);

  // Where the cursor is, for the status bar, plus active code selection for
  // "Comment in chat" inline review chips (Implements: DESK-03, DSK-120).
  type SelectionRange = { path: string; startLine: number; endLine: number; snippet: string };
  const [selectionRange, setSelectionRange] = useState<SelectionRange | null>(null);
  const [commenting, setCommenting] = useState<SelectionRange | null>(null);
  const [commentText, setCommentText] = useState("");
  useEffect(() => {
    setSelectionRange(null);
    setCommenting(null);
    setCommentText("");
  }, [tab?.path, showPreview]);
  const submitEditorComment = () => {
    if (!commenting || !commentText.trim()) return;
    addReviewComment({ dir: model.dir, ...commenting, comment: commentText.trim() });
    snack(t("desktop.review.added"));
    setCommenting(null);
    setCommentText("");
  };
  const cursorTo = useRef(onCursor);
  cursorTo.current = onCursor;
  const report = (v: EditorView) => {
    const path = shown.current;
    if (!path) {
      setSelectionRange(null);
      if (focusedRef.current) cursorTo.current?.(undefined);
      return;
    }
    const sel = v.state.selection.main;
    const line = v.state.doc.lineAt(sel.head);
    const scratchTab = isScratchPath(path);
    const ls = scratchTab ? undefined : languageSession(model.dir).status(path);
    if (!sel.empty) {
      const startLine = v.state.doc.lineAt(sel.from).number;
      const endLineObj = v.state.doc.lineAt(sel.to);
      const endLine = endLineObj.from === sel.to && endLineObj.number > startLine ? endLineObj.number - 1 : endLineObj.number;
      const snippet = v.state.sliceDoc(sel.from, sel.to);
      setSelectionRange((cur) =>
        cur && cur.path === path && cur.startLine === startLine && cur.endLine === endLine && cur.snippet === snippet
          ? cur
          : { path, startLine, endLine, snippet },
      );
    } else {
      setSelectionRange((cur) => (cur === null ? null : null));
    }
    if (!focusedRef.current) return;
    cursorTo.current?.({
      line: line.number,
      column: sel.head - line.from + 1,
      selected: sel.to - sel.from,
      language: languageOf(scratchTab ? scratchName(path) : path)?.name ?? "",
      errors: ls?.errors,
      warnings: ls?.warnings,
      server: serverNote(ls),
      serverState: ls?.state,
    });
  };

  // One view, made once; every change is kept as its tab's state.
  useEffect(() => {
    const v = new EditorView({
      parent: host.current!,
      dispatchTransactions: (trs, v) => {
        v.update(trs);
        const isRemoteSync = trs.length > 0 && trs.every((tr) => tr.annotation(remoteSyncAnnotation));
        if (shown.current && !isRemoteSync) model.keepState(shown.current, v.state, sourceIdRef.current);
        if (trs.some((tr) => tr.selection || tr.docChanged)) report(v);
      },
    });
    view.current = v;
    return () => {
      v.destroy();
      if (focusedRef.current) cursorTo.current?.(undefined);
    };
    // The model's functions read refs; the view lives as long as the pane.
  }, []);

  // Files dropped (from the tree or the computer) or pictures pasted into
  // a Markdown file (VE-11a): Markdown links at the drop point, the
  // computer's files saved beside the document first.
  useEffect(() => {
    const el = host.current;
    const v = view.current;
    if (!el || !v) return;
    const markdownTab = () => !!shown.current && languageOf(shown.current)?.name === "Markdown";
    const insert = (pos: number, drop: { paths: string[]; files: File[] }) => {
      const doc = shown.current!;
      void insertsIn(model.dir, doc, drop, externalRootsRef.current).then(
        (ins) => {
          if (shown.current !== doc || ins.length === 0) return;
          const at = Math.min(pos, v.state.doc.length);
          const text = spaced(v.state.sliceDoc(at - 1, at), insertMarkdown(ins), v.state.sliceDoc(at, at + 1));
          v.dispatch({ changes: { from: at, insert: text }, selection: { anchor: at + text.length } });
          v.focus();
        },
        (e: unknown) => snack(message(e), { error: true }),
      );
    };
    const takes = (dt: DataTransfer | null) => !!dt && (dt.types.includes("Files") || dt.types.includes(dragType));
    const over = (e: DragEvent) => {
      if (markdownTab() && takes(e.dataTransfer) && !v.state.readOnly) e.preventDefault();
    };
    const drop = (e: DragEvent) => {
      if (!markdownTab() || !e.dataTransfer) return;
      const d = readDocDrop(e.dataTransfer);
      if (!d) return;
      e.preventDefault();
      e.stopPropagation(); // not CodeMirror's own drop
      if (v.state.readOnly) return;
      insert(v.posAtCoords({ x: e.clientX, y: e.clientY }) ?? v.state.selection.main.head, d);
    };
    const paste = (e: ClipboardEvent) => {
      if (!markdownTab()) return;
      const pics = Array.from(e.clipboardData?.files ?? []).filter((f) => f.type.startsWith("image/"));
      if (pics.length === 0) return;
      e.preventDefault();
      e.stopPropagation();
      if (v.state.readOnly) return;
      insert(v.state.selection.main.head, { paths: [], files: pics });
    };
    el.addEventListener("dragover", over, true);
    el.addEventListener("drop", drop, true);
    el.addEventListener("paste", paste, true);
    return () => {
      el.removeEventListener("dragover", over, true);
      el.removeEventListener("drop", drop, true);
      el.removeEventListener("paste", paste, true);
    };
    // As the view: the model's functions and snack read refs.
  }, []);

  // Show the active tab's state (once it has loaded, and again when it's
  // reloaded); focus the editor when the tab changes, not on every render.
  const state = ready ? model.state(tab.path) : undefined;
  useEffect(() => {
    const v = view.current;
    if (!v || !state || !tab) return;
    if (v.state === state) return;
    const switched = shown.current !== tab.path;
    // When the same file is already mounted here and doc text matches, keep local cursor/scroll/history (DESK-14).
    if (!switched && v.state.doc.toString() === state.doc.toString()) return;
    if (switched && shown.current && paneTabs.some((x) => x.path === shown.current)) {
      sourceScrolls.current.set(shown.current, { top: v.scrollDOM.scrollTop, left: v.scrollDOM.scrollLeft });
    }
    v.setState(state);
    shown.current = tab.path;
    setWrap(v, model.wrap);
    if (v.state.readOnly !== tab.readOnly) setReadOnly(v, tab.readOnly);
    if (switched) {
      const saved = sourceScrolls.current.get(tab.path);
      v.scrollDOM.scrollTop = saved?.top ?? 0;
      v.scrollDOM.scrollLeft = saved?.left ?? 0;
      // Guard against stale passive effects stealing focus back after the user focused another split group.
      const stillFocused = groupId && model.isGroupFocused ? model.isGroupFocused(groupId) : focusedRef.current;
      if (stillFocused) {
        programmaticFocus.current = true;
        try {
          v.focus();
        } finally {
          programmaticFocus.current = false;
        }
      }
    }
  }, [state, tab, model.wrap, paneTabs]);

  // Live-sync edits made to the same file in another split group without feedback loops (Implements: DESK-14).
  useEffect(() => {
    if (!tab || !ready) return;
    return model.subscribeDoc(tab.path, (nextDoc, fromSource) => {
      if (fromSource && fromSource === sourceIdRef.current) return;
      const v = view.current;
      if (!v || shown.current !== tab.path) return;
      const cur = v.state.doc.toString();
      if (cur === nextDoc) return;
      let start = 0;
      let curEnd = cur.length;
      let nextEnd = nextDoc.length;
      while (start < curEnd && start < nextEnd && cur.charCodeAt(start) === nextDoc.charCodeAt(start)) start++;
      while (curEnd > start && nextEnd > start && cur.charCodeAt(curEnd - 1) === nextDoc.charCodeAt(nextEnd - 1)) {
        curEnd--;
        nextEnd--;
      }
      v.dispatch({
        changes: { from: start, to: curEnd, insert: nextDoc.slice(start, nextEnd) },
        annotations: remoteSyncAnnotation.of(true),
      });
    });
  }, [model, tab?.path, ready]);

  useEffect(() => {
    const v = view.current;
    if (!v || !tab || shown.current !== tab.path) return;
    if (v.state.readOnly !== tab.readOnly) setReadOnly(v, tab.readOnly);
  }, [tab?.path, tab?.readOnly]);

  useEffect(() => {
    if (!groupFocused) return;
    const v = view.current;
    if (v && ready && !showPreview && shown.current === tab?.path) report(v);
    else cursorTo.current?.(undefined);
    // report reads refs.
  }, [state, ready, showPreview, tab?.path, groupFocused]);

  // The file's problems and its server's state, as they change.
  const [langTick, setLangTick] = useState(0);
  useEffect(() => {
    if (!tab || showPreview || isScratchPath(tab.path)) return;
    return languageSession(model.dir).subscribe(tab.path, () => {
      setLangTick((n) => n + 1);
      const v = view.current;
      if (v && shown.current === tab.path) report(v);
    });
    // report reads refs.
  }, [model.dir, tab?.path, showPreview]);

  // Go to a line when asked (a link, Go to file).
  useEffect(() => {
    if (!groupFocused) return;
    const v = view.current;
    if (!v || !state || model.target?.path !== tab?.path || !model.target?.line || found) return;
    goToLine(v, model.target.line, model.target.column);
    model.clearTarget();
  }, [state, tab?.path, model, found, groupFocused]);

  useEffect(() => {
    if (view.current && state) setWrap(view.current, model.wrap);
  }, [model.wrap, state]);

  // The pane's zoom (zoom.ts): CodeMirror measures its lines again.
  const [zoom, setZoom] = useEditorZoom(pane);
  useEffect(() => view.current?.requestMeasure(), [zoom]);

  // Closing tabs with unsaved changes asks first, for all of them at once.
  // Scratch tabs auto-save on debounce/close (SCR-05, SCR-08), so never prompt UnsavedDialog.
  // Tabs still open in another split group do not discard unsaved work when closed here (DESK-14).
  const closeTabs = (ts: Tab[]) => {
    if (!ts.length) return;
    const needsPrompt = ts.some(
      (x) =>
        x.dirty &&
        !x.scratch &&
        !isScratchPath(x.path) &&
        countGroupsWithPath(model.layout.root, x.path) <= 1,
    );
    if (needsPrompt) setClosing(ts);
    else closeManyTabs(ts.map((x) => x.path));
  };
  const closeTab = (x: Tab) => closeTabs([x]);
  const splitEntries = (path: string): MenuEntry[] => [
    { label: t("desktop.files.split_right"), icon: mdiDockRight, onSelect: () => splitAction(path, "right") },
    { label: t("desktop.files.split_left"), icon: mdiDockLeft, onSelect: () => splitAction(path, "left") },
    { label: t("desktop.files.split_bottom"), icon: mdiDockBottom, onSelect: () => splitAction(path, "bottom") },
    { label: t("desktop.files.split_top"), icon: mdiDockTop, onSelect: () => splitAction(path, "top") },
  ];
  const tabMenuItems = (path: string): MenuEntry[] => {
    const item = (which: CloseWhich, key: string): MenuEntry => {
      const ts = tabsToClose(paneTabs, path, which);
      return { label: t(key), disabled: !ts.length, onSelect: () => closeTabs(ts) };
    };
    const menuTab = paneTabs.find((x) => x.path === path);
    return [
      item("this", "desktop.files.tab.close"),
      item("others", "desktop.files.tab.close_others"),
      item("right", "desktop.files.tab.close_right"),
      "divider",
      item("saved", "desktop.files.tab.close_saved"),
      item("all", "desktop.files.tab.close_all"),
      "divider",
      ...splitEntries(path),
      // A web page or scratch has no git revisions, and isn't in the workspace file tree.
      ...(isWebPath(path)
        ? []
        : isScratchPath(path)
          ? [
              "divider" as const,
              {
                label: t("desktop.scratches.change_type"),
                icon: mdiCodeTags,
                onSelect: () => (menuTab && onChangeScratchType ? onChangeScratchType(menuTab) : changeScratchType({ dir: model.dir })),
              },
              ...(menuTab && onPromoteScratch
                ? [{ label: t("desktop.scratches.promote"), icon: mdiFileMoveOutline, disabled: !model.dir || readOnlyWorkspace, onSelect: () => onPromoteScratch(menuTab) }]
                : []),
            ]
          : [
              "divider" as const,
              { label: t("desktop.files.reveal_in_files"), icon: mdiFileTreeOutline, onSelect: () => onReveal(path) },
              ...(isAbsPath(path) ? [] : [{ label: t("desktop.files.revisions.open"), icon: mdiHistory, onSelect: () => showHistory({ dir: model.dir, path, folder: false }) }]),
            ]),
    ];
  };

  const dispatchAttachScratch = (opts: { scope: "workspace" | "global"; name: string; text: string; sandboxReadOnly: boolean }) => {
    addWeb({ dir: model.dir, block: scratchBlock(opts) });
    snack(t("desktop.scratches.attached", { name: opts.name }));
  };

  const handleAttachActiveScratch = () => {
    if (!tab || !isScratch || !model.dir) return;
    const text = model.state(tab.path)?.doc.toString() ?? "";
    const byteLen = Math.max(tab.size, new TextEncoder().encode(text).byteLength);
    const scope: "workspace" | "global" = isGlobalScratch ? "global" : "workspace";
    const sandboxReadOnly = !isGlobalScratch && Boolean(sandboxROByTab[tab.path]);
    if (byteLen > scratchMaxAttachBytes) {
      setLargeAttach({ scope, name: tab.name, text, sizeBytes: byteLen, sandboxReadOnly });
      return;
    }
    dispatchAttachScratch({ scope, name: tab.name, text, sandboxReadOnly });
  };

  const handleTabBarDragOver = (e: ReactDragEvent) => {
    if (!onMoveTab || !e.dataTransfer?.types.includes(EDITOR_TAB_DRAG_TYPE)) return;
    e.preventDefault();
    e.stopPropagation();
    e.dataTransfer.dropEffect = "move";
  };

  const handleTabBarDrop = (e: ReactDragEvent, toIndex?: number) => {
    if (!onMoveTab) return;
    const payload = parseTabDrag(e.dataTransfer?.getData(EDITOR_TAB_DRAG_TYPE) ?? "");
    if (!payload) return;
    e.preventDefault();
    e.stopPropagation();
    onMoveTab(payload.groupId, payload.path, toIndex);
  };

  return (
    <section
      className={`editor-pane${isSplit && groupFocused ? " focused" : ""}`}
      data-group-id={groupId}
      ref={pane}
      aria-label={t("desktop.files.editor")}
      style={{ "--zoom": zoom / 100 } as CSSProperties}
      data-doc-width={prefs.doc_width}
      onMouseDownCapture={() => onFocusGroup?.()}
      onFocusCapture={() => {
        if (!programmaticFocus.current) onFocusGroup?.();
      }}
    >
      <div className="editor-tabs" role="tablist" onDragOver={handleTabBarDragOver} onDrop={(e) => handleTabBarDrop(e)}>
        {paneTabs.map((x, idx) => {
          const tabScratch = x.scratch ?? parseScratchPath(x.path);
          const tabGlobal = x.scratch ? x.scratch.scope === ScratchScope.GLOBAL : parseScratchPath(x.path)?.kind === "global";
          return (
            <div
              key={x.path}
              role="tab"
              aria-selected={x.path === paneActive}
              className={`editor-tab ${x.path === paneActive ? "active" : ""} ${tabScratch ? "scratch-tab" : ""}`}
              title={x.path}
              draggable={Boolean(groupId)}
              onDragStart={(e) => {
                if (!groupId || !e.dataTransfer) return;
                e.dataTransfer.effectAllowed = "move";
                e.dataTransfer.setData(EDITOR_TAB_DRAG_TYPE, serializeTabDrag({ groupId, path: x.path }));
              }}
              onDragOver={handleTabBarDragOver}
              onDrop={(e) => handleTabBarDrop(e, idx)}
              onClick={() => activateTab(x.path)}
              onAuxClick={(e) => e.button === 1 && closeTab(x)}
              onContextMenu={(e) => {
                e.preventDefault();
                setTabMenu({ x: e.clientX, y: e.clientY, path: x.path });
              }}
            >
              <Icon path={x.web ? mdiWeb : fileIcon(x.name)} size="sm" />
              <span className="ellipsis">{x.name}</span>
              {tabScratch && <span className="scratch-tab-badge">{t("desktop.scratches.badge")}</span>}
              {tabScratch && tabGlobal && <span className="scratch-tab-badge global">{t("desktop.scratches.badge_global")}</span>}
              {x.dirty && !tabScratch && <span className="dirty-dot" aria-label={t("desktop.files.unsaved")} />}
              <IconButton
                icon={mdiClose}
                label={t("desktop.files.close_tab", { name: x.name })}
                small
                onClick={(e) => {
                  e.stopPropagation();
                  closeTab(x);
                }}
              />
            </div>
          );
        })}
        <span className="spacer" />
        {tab && (
          <Menu
            trigger={(props) => <IconButton {...props} icon={mdiViewSplitVertical} label={t("desktop.files.split")} small />}
            placement="down end"
            items={splitEntries(tab.path)}
          />
        )}
        {canPreview() && <IconButton icon={mdiWebPlus} label={t("desktop.web.open")} small onClick={() => openWeb({ dir: model.dir, url: "" })} />}
        {expand && (
          <IconButton
            icon={expand.expanded ? mdiArrowCollapse : mdiArrowExpand}
            label={t(expand.expanded ? "desktop.files.shrink" : "desktop.files.expand")}
            small
            selected={expand.expanded}
            onClick={expand.toggle}
          />
        )}
        {zoom !== 100 && (
          <button type="button" className="zoom-badge t-label" title={t("desktop.files.zoom_reset")} onClick={() => (setZoom(100), view.current?.focus())}>
            {t("desktop.files.zoom", { percent: zoom })}
          </button>
        )}
        {tab && /\.(md|markdown|mdx)$/i.test(tab.path) && (
          <IconButton
            icon={mdiArrowExpandHorizontal}
            label={t(prefs.doc_width === "full" ? "desktop.files.doc_width_readable" : "desktop.files.doc_width_full")}
            small
            selected={prefs.doc_width === "full"}
            onClick={() => update((p) => ({ ...p, doc_width: p.doc_width === "full" ? "readable" : "full" }))}
          />
        )}
        {advanced && <IconButton icon={mdiWrap} label={t("desktop.files.wrap")} small selected={model.wrap} onClick={() => model.setWrap(!model.wrap)} />}
      </div>
      {web && <WebPreview key={web.path} tab={web} model={model} />}
      {tab && !web && (
        <div className="editor-head">
          {isScratch ? (
            <nav className="crumbs ellipsis" aria-label={t("desktop.scratches.title")}>
              <span className="crumb">
                <span>{t("desktop.scratches.title")}</span>
              </span>
              <span className="crumb">
                <Icon path={mdiChevronRight} size="sm" />
                <span>{isGlobalScratch ? t("desktop.scratches.global") : t("desktop.scratches.workspace")}</span>
              </span>
              <span className="crumb">
                <Icon path={mdiChevronRight} size="sm" />
                <span>{tab.name}</span>
              </span>
            </nav>
          ) : (
            <nav className="crumbs ellipsis" aria-label={t("desktop.files.path")}>
              {tabBreadcrumbs(tab.path, externalRoots).map((crumb, i) => (
                <span key={crumb.path} className="crumb">
                  {i > 0 && <Icon path={mdiChevronRight} size="sm" />}
                  <button className="link-button" title={crumb.title} onClick={() => onReveal(crumb.path)}>
                    {crumb.label}
                  </button>
                </span>
              ))}
            </nav>
          )}
          {tab.readOnly && (
            <span className="chip static small" title={t("desktop.files.external_read_only.detail")}>
              <Icon path={mdiLockOutline} size="sm" /> {t("desktop.files.external_read_only")}
            </span>
          )}
          {tab.agentRule && !(tab.readOnly && tab.agentRule === "read_only") && (
            <span className="chip static small" title={t(`desktop.files.rule.${tab.agentRule}.detail`)}>
              <Icon path={mdiLockOutline} size="sm" /> {t(`desktop.files.rule.${tab.agentRule}`)}
            </span>
          )}
          {canToggle && (
            <Segmented<View>
              small
              label={t("desktop.files.view_as")}
              value={shownAs ?? "source"}
              onChange={(v) => setView(tab.path, v)}
              options={
                // The view a file opens in comes first: Markdown's preview.
                kind === "markdown"
                  ? [
                      { value: "preview", label: visual ? t("desktop.files.visual") : t("desktop.files.preview") },
                      { value: "source", label: t("desktop.files.source") },
                    ]
                  : [
                      { value: "source", label: t("desktop.files.source") },
                      { value: "preview", label: t("desktop.files.preview") },
                    ]
              }
            />
          )}
          {(findsPreview || findsSource) && <IconButton icon={mdiMagnify} label={t("desktop.files.find")} small selected={finding > 0} onClick={startFind} />}
          {kind === "markdown" && ready && (
            <Menu
              trigger={(props) => <IconButton {...props} icon={mdiExport} label={t("desktop.files.export")} small disabled={exporting || tab.readOnly} />}
              placement="down end"
              items={[
                // Printing a PDF needs the app's web engine.
                ...(canCall("PrintPDF") ? [{ label: t("desktop.files.export_pdf"), icon: mdiFilePdfBox, onSelect: () => void startExport("pdf") }] : []),
                { label: t("desktop.files.export_docx"), icon: mdiFileWordBoxOutline, onSelect: () => void startExport("docx") },
                { label: t("desktop.files.export_xlsx"), icon: mdiFileExcelBoxOutline, onSelect: () => void startExport("xlsx") },
                { label: t("desktop.files.export_pptx"), icon: mdiFilePowerpointBoxOutline, onSelect: () => exportPptx(tab) },
              ]}
            />
          )}
          {isScratch ? (
            <>
              <Button
                small
                variant="text"
                icon={mdiCodeTags}
                onClick={() => (onChangeScratchType ? onChangeScratchType(tab) : changeScratchType({ dir: model.dir }))}
              >
                {t("desktop.scratches.change_type_short")}
              </Button>
              {onPromoteScratch && (
                <Button small variant="text" icon={mdiFileMoveOutline} disabled={!model.dir || readOnlyWorkspace} onClick={() => onPromoteScratch(tab)}>
                  {t("desktop.scratches.promote_short")}
                </Button>
              )}
              {model.dir && (
                <>
                  <label
                    className={`scratch-sandbox-toggle t-label-sm ${isGlobalScratch ? "disabled" : ""}`}
                    title={isGlobalScratch ? t("desktop.scratches.sandbox_ro_global_disabled") : t("desktop.scratches.sandbox_ro_hint")}
                  >
                    <input
                      type="checkbox"
                      disabled={isGlobalScratch}
                      checked={!isGlobalScratch && Boolean(sandboxROByTab[tab.path])}
                      onChange={(e) => setSandboxROByTab((m) => ({ ...m, [tab.path]: e.target.checked }))}
                    />
                    <span>{t("desktop.scratches.sandbox_ro")}</span>
                  </label>
                  <Button small variant="tonal" icon={mdiAt} disabled={!ready} onClick={handleAttachActiveScratch}>
                    {t("desktop.scratches.attach")}
                  </Button>
                </>
              )}
            </>
          ) : (
            <>
              {tab.agentRule !== "blocked" && (
                <>
                  {selectionRange && selectionRange.path === tab.path && !showPreview && (
                    <Button
                      small
                      variant="tonal"
                      icon={mdiCommentPlusOutline}
                      onClick={() => {
                        setCommenting(selectionRange);
                        setCommentText("");
                      }}
                    >
                      {t("desktop.review.comment_in_chat")}
                    </Button>
                  )}
                  <IconButton icon={mdiAt} label={t("desktop.files.add_to_context")} small onClick={() => addToContext({ dir: model.dir, path: tab.path })} />
                  <IconButton icon={mdiMessagePlusOutline} label={t("desktop.files.new_chat_about")} small onClick={() => addToContext({ dir: model.dir, path: tab.path, fresh: true })} />
                </>
              )}
              <Button small variant={tab.dirty ? "tonal" : "text"} icon={mdiContentSave} disabled={!ready || !tab.dirty || tab.readOnly} onClick={() => model.save(tab.path)}>
                {t("desktop.files.save")}
              </Button>
            </>
          )}
        </div>
      )}
      {tab && !web && <Bars tab={tab} model={model} langTick={langTick} />}
      {tab && !web && commenting && commenting.path === tab.path && (
        <div className="diff-comment-box editor-comment-box">
          <div className="diff-comment-head">
            <Icon path={mdiCommentPlusOutline} size="sm" />
            <code className="mono ellipsis">
              {commenting.path} ({formatLineRange(commenting.startLine, commenting.endLine)})
            </code>
          </div>
          <textarea
            className="input diff-comment-input"
            rows={2}
            autoFocus
            value={commentText}
            aria-label={t("desktop.review.add_comment")}
            placeholder={t("desktop.review.placeholder")}
            onChange={(e) => setCommentText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                setCommenting(null);
                setCommentText("");
              } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                submitEditorComment();
              }
            }}
          />
          <div className="diff-comment-actions">
            <Button
              small
              onClick={() => {
                setCommenting(null);
                setCommentText("");
              }}
            >
              {t("desktop.cancel")}
            </Button>
            <Button small variant="filled" disabled={!commentText.trim()} onClick={submitEditorComment}>
              {t("desktop.review.submit")}
            </Button>
          </div>
        </div>
      )}
      {finding > 0 && findsPreview && <FindBar box={findBox} text={previewText ?? ""} focus={finding} onClose={() => setFinding(0)} />}
      <div className="editor-body" hidden={!!web}>
        <div className="editor-host" ref={host} hidden={!ready || showPreview} />
        {tab?.loading && <p className="editor-note muted">{t("desktop.checking")}</p>}
        {tab?.error && <p className="editor-note error-text">{tab.error}</p>}
        {showVisual && tab && previewText !== undefined && (
          <div className="preview preview-markdown visual-host">
            <Suspense fallback={null}>
              <VisualEditor
                key={tab.path}
                dir={model.dir}
                path={tab.path}
                readOnly={tab.readOnly}
                externalRoots={externalRoots}
                spot={spots.current.get(tab.path)}
                onSpot={(at) => spots.current.set(tab.path, at)}
                text={previewText}
                onChange={(md) => model.setText(tab.path, md)}
                onSave={() => void model.save(tab.path)}
                language={model.language}
              />
            </Suspense>
          </div>
        )}
        {showPreview && !showVisual && tab && <Preview dir={model.dir} path={tab.path} kind={kind} text={previewText} line={atLine ? model.target?.line : undefined} find={found} onFound={model.clearTarget} externalRoots={externalRoots} dirtySource={tab.dirty} onEdited={() => void model.reload(tab.path)} />}
        {!showPreview && tab?.binary && <p className="editor-note muted">{t("desktop.files.binary", { size: formatBytes(tab.size) })}</p>}
        {!showPreview && tab?.tooLarge && <p className="editor-note muted">{t("desktop.files.too_large", { size: formatBytes(tab.size) })}</p>}
      </div>
      {tabMenu && <ContextMenu x={tabMenu.x} y={tabMenu.y} items={tabMenuItems(tabMenu.path)} onClose={() => setTabMenu(null)} />}
      {closing && (
        <UnsavedDialog
          names={closing.filter((x) => x.dirty).map((x) => x.name)}
          onSave={async () => {
            // Saves each unsaved tab, then closes the ones that saved and
            // those that had nothing to save; a failed save stays open.
            const ok = await Promise.all(closing.map((x) => (x.dirty ? model.save(x.path) : true)));
            closeManyTabs(closing.filter((_, i) => ok[i]).map((x) => x.path));
            setClosing(null);
          }}
          onDiscard={() => {
            closeManyTabs(closing.map((x) => x.path));
            setClosing(null);
          }}
          onCancel={() => setClosing(null)}
        />
      )}
      {replacing && (
        <Dialog
          title={t("desktop.files.replace_pdf", { name: replacing.out.slice(replacing.out.lastIndexOf("/") + 1) })}
          icon={replacing.kind === "pdf" ? mdiFilePdfBox : replacing.kind === "docx" ? mdiFileWordBoxOutline : mdiFileExcelBoxOutline}
          onClose={() => setReplacing(null)}
          footer={
            <>
              <Button onClick={() => setReplacing(null)}>{t("desktop.cancel")}</Button>
              <Button
                variant="filled"
                onClick={() => {
                  const r = replacing;
                  setReplacing(null);
                  runExport(r);
                }}
              >
                {t("desktop.files.replace")}
              </Button>
            </>
          }
        >
          <p>{t(replacing.kind === "pdf" ? "desktop.files.replace_pdf_body" : replacing.kind === "docx" ? "desktop.files.replace_docx_body" : "desktop.files.replace_xlsx_body")}</p>
        </Dialog>
      )}
      {largeAttach && (
        <LargeScratchAttachDialog
          name={largeAttach.name}
          sizeBytes={largeAttach.sizeBytes}
          onConfirm={() => {
            const payload = largeAttach;
            setLargeAttach(null);
            dispatchAttachScratch(payload);
          }}
          onClose={() => setLargeAttach(null)}
        />
      )}
    </section>
  );
}

/**
 * The preview's rendered document in pane, once it has settled: shown
 * (the pane may just have switched to it) and no longer changing, as
 * Mermaid diagrams finish drawing. Gives up waiting after 4 seconds.
 */
async function renderedPreview(pane: HTMLElement | null): Promise<HTMLElement> {
  let last = -1;
  for (let i = 0; i < 40; i++) {
    const el = pane?.querySelector<HTMLElement>(".preview-markdown .markdown");
    if (el) {
      const size = el.innerHTML.length;
      if (size === last) return el;
      last = size;
    }
    await new Promise((r) => setTimeout(r, 100));
  }
  const el = pane?.querySelector<HTMLElement>(".preview-markdown .markdown");
  if (!el) throw new Error(t("desktop.files.no_preview"));
  return el;
}

// Notes about the file: a refused save, changes on disk, and missing language server banner (Implements: ENV-06).
function Bars({ tab, model, langTick }: { tab: Tab; model: EditorModel; langTick: number }) {
  const fileBar =
    tab.conflict !== undefined ? (
      <div className="editor-bar warn" role="alert">
        <Icon path={mdiAlertCircleOutline} size="sm" />
        <span className="spacer">{tab.conflict ? t("desktop.files.conflict") : t("desktop.files.conflict_deleted")}</span>
        {!tab.readOnly && (
          <Button small onClick={() => model.save(tab.path, true)}>
            {t("desktop.files.overwrite")}
          </Button>
        )}
        <Button small onClick={() => model.reload(tab.path)}>
          {t("desktop.files.reload")}
        </Button>
      </div>
    ) : tab.disk ? (
      <div className="editor-bar warn" role="status">
        <Icon path={mdiAlertCircleOutline} size="sm" />
        <span className="spacer">{t(tab.disk === "deleted" ? "desktop.files.deleted_on_disk" : "desktop.files.changed_on_disk")}</span>
        {tab.disk === "changed" && (
          <Button small onClick={() => model.reload(tab.path)}>
            {t("desktop.files.reload")}
          </Button>
        )}
      </div>
    ) : null;

  return (
    <>
      {fileBar}
      <EditorLspBar tab={tab} dir={model.dir} langTick={langTick} />
    </>
  );
}

/**
 * Dismissible inline banner shown in EditorPane when the active file's language
 * server (or matching workspace tool) is missing, offering one-click ~/.blitz
 * installation, command copy, and Settings access; auto-hides when READY
 * (Implements: ENV-06).
 */
function EditorLspBar({ tab, dir, langTick }: { tab: Tab; dir: string; langTick: number }) {
  const snack = useSnackbar();
  const env = useEnvironment(dir);
  const [dismissedKeys, setDismissedKeys] = useState<ReadonlySet<string>>(() => new Set());

  if (!dir || isScratchPath(tab.path)) return null;

  // Read current LSP state on every langTick update.
  void langTick;
  const ls = languageSession(dir).status(tab.path);
  const fileLang = ls?.language || languageOf(tab.path)?.name || "";
  const tool = findToolForLanguage(env.tools, fileLang);
  const progress = tool ? env.installing[tool.id] : undefined;

  if (ls?.state === ServerState.READY && !progress) return null;

  const isMissingLsp = ls?.state === ServerState.MISSING;
  const isMissingTool =
    ls?.state !== ServerState.READY &&
    ls?.state !== ServerState.STARTING &&
    ls?.state !== ServerState.UNTRUSTED &&
    tool?.status === ToolStatus.MISSING;

  if (!progress && !isMissingLsp && !isMissingTool) return null;

  const dismissKey = `${dir}\0${tool?.id || ls?.language || fileLang}`;
  if (!progress && dismissedKeys.has(dismissKey)) return null;

  const serverName = tool?.displayName || tool?.id || ls?.language || fileLang;
  const langName = ls?.language || tool?.language || fileLang;
  const installCmd = tool?.installCommand || ls?.install || "";
  const showInstall = !!tool && canSandboxInstall(tool) && !env.unsupported;

  const handleInstall = async () => {
    if (!tool) return;
    try {
      const res = await env.installTool(tool.id, tool.pinnedVersion || undefined);
      if (res) snack(t("desktop.env.installed_toast", { tool: serverName }));
    } catch (e) {
      snack(t("desktop.env.install_failed", { tool: serverName, error: message(e) }), { error: true });
    }
  };

  const handleCopy = async () => {
    const ok = await env.copyCommand(installCmd);
    if (ok) snack(t("desktop.env.copied_command"));
  };

  const handleDismiss = () => {
    setDismissedKeys((cur) => new Set(cur).add(dismissKey));
  };

  const summary = progress
    ? `${serverName} · ${phaseLabel(progress)}`
    : [
        t("desktop.env.banner.missing", { tool: serverName, language: langName }),
        tool?.missingPrerequisite ? t("desktop.env.missing_prerequisite", { tool: tool.missingPrerequisite }) : "",
      ]
        .filter(Boolean)
        .join(" · ");

  return (
    <div className="editor-bar editor-lsp-bar warn" role="status" aria-live="polite">
      <Icon path={progress ? mdiLoading : mdiAlertCircleOutline} size="sm" spin={!!progress} />
      <span className="spacer ellipsis" title={summary}>
        {summary}
      </span>
      <span className="editor-lsp-actions">
        {showInstall && (
          <Button
            small
            variant="tonal"
            icon={progress ? mdiLoading : mdiDownloadOutline}
            iconSpin={!!progress}
            disabled={!!progress}
            onClick={() => void handleInstall()}
          >
            {progress ? phaseLabel(progress) : t("desktop.env.banner.install")}
          </Button>
        )}
        {installCmd && (
          <Button small icon={mdiContentCopy} title={installCmd} onClick={() => void handleCopy()}>
            {t("desktop.env.copy_command")}
          </Button>
        )}
        <Button small icon={mdiCogOutline} onClick={() => openSettings({ section: "language-servers", scope: dir })}>
          {t("desktop.env.banner.settings")}
        </Button>
        <IconButton small icon={mdiClose} label={t("desktop.env.dismiss")} onClick={handleDismiss} />
      </span>
    </div>
  );
}

/** Asks what to do with unsaved changes. */
export function UnsavedDialog({ names, count, onSave, onDiscard, onCancel }: { names: string[]; count?: number; onSave?: () => void; onDiscard: () => void; onCancel: () => void }) {
  return (
    <Dialog
      title={t("desktop.files.unsaved_title")}
      icon={mdiAlertCircleOutline}
      onClose={onCancel}
      footer={
        <>
          <Button onClick={onCancel}>{t("desktop.cancel")}</Button>
          <Button danger onClick={onDiscard}>
            {t("desktop.files.discard")}
          </Button>
          {onSave && (
            <Button variant="filled" onClick={onSave}>
              {t("desktop.files.save")}
            </Button>
          )}
        </>
      }
    >
      <p>{count ? tn("desktop.files.unsaved_workspace", count, { name: names.join(", ") }) : t("desktop.files.unsaved_body", { names: names.join(", ") })}</p>
    </Dialog>
  );
}

/** Why a file has no language server's help, for the status bar ("" when it has). */
function serverNote(ls: LanguageStatus | undefined): string {
  switch (ls?.state) {
    case ServerState.MISSING:
      return t("desktop.files.server_missing", { install: ls.install || ls.detail });
    case ServerState.FAILED:
      return t("desktop.files.server_failed", { error: ls.detail });
    case ServerState.UNTRUSTED:
      return t("desktop.files.server_untrusted");
  }
  return "";
}
