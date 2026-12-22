// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Orchestrates scratch creation, type picker, rotating buffer overwrite,
// promote-to-workspace, drag-to-promote, attach-to-session, and window scratch
// events for a Workspace (Implements: SCR-01..SCR-13).
import { useCallback, useEffect, useState, type MutableRefObject, type ReactNode } from "react";
import { create } from "@bufbuild/protobuf";
import { scratchBlock } from "../attachments";
import { message, reason } from "../errors";
import {
  addWeb,
  changeScratchTypeEvent,
  deleteScratchEvent,
  newScratchEvent,
  openScratchEvent,
  type NewScratchDetail,
  type OpenScratchDetail,
} from "../events";
import { ScratchRefSchema, ScratchScope, type ScratchEntry, type ScratchRef } from "../gen/blitz/v1/scratch_pb";
import { t } from "../i18n";
import {
  extensionFromPath,
  parseScratchPath,
  scratchMaxAttachBytes,
  scratchPath,
  scratchRefFromPath,
  type ScratchDragPayload,
} from "./scratchTabs";
import { BufferOverwriteDialog, LargeScratchAttachDialog, PromoteScratchDialog, ScratchTypePicker } from "./ScratchTypePicker";
import type { EditorModel, Tab } from "./useEditor";
import { useScratches, type ScratchesModel } from "./useScratches";

type PickerState =
  | { mode: "new"; scope: ScratchScope; initialContent?: string; defaultExt?: string }
  | { mode: "change"; ref: ScratchRef; defaultExt?: string };

/** Controller result connecting useScratches, useEditor, FilesShelf, and EditorPane. */
export interface ScratchController {
  scratches: ScratchesModel;
  openNewPicker: (scope: ScratchScope) => void;
  openChangeTypeForEntry: (entry: ScratchEntry) => void;
  openChangeTypeForTab: (tab: Tab) => void;
  openPromoteForEntry: (entry: ScratchEntry) => void;
  openPromoteForTab: (tab: Tab) => void;
  attachEntry: (entry: ScratchEntry) => void;
  dropPromote: (payload: ScratchDragPayload, targetFolder: string) => Promise<void>;
  dialogs: ReactNode;
}

/**
 * Manages scratch modals, window events, and actions for an open Workspace
 * (Implements: SCR-01..SCR-13).
 */
export function useScratchController({
  dir,
  effectiveDir,
  visible,
  editorRef,
  onShowEditor,
  onOpenFile,
  onFilesChanged,
  snack,
}: {
  dir: string;
  effectiveDir: string;
  visible: boolean;
  editorRef: MutableRefObject<EditorModel>;
  onShowEditor: () => void;
  onOpenFile: (path: string) => void;
  onFilesChanged: () => void;
  snack: (text: string, opts?: { error?: boolean }) => void;
}): ScratchController {
  const scratches = useScratches(effectiveDir, {
    onEvent: (ev) => editorRef.current.handleScratchEvent(ev),
  });

  const [picker, setPicker] = useState<PickerState | null>(null);
  const [promoteTarget, setPromoteTarget] = useState<{ ref: ScratchRef; name: string } | null>(null);
  const [bufferOverwrite, setBufferOverwrite] = useState<{ scope: ScratchScope; initialContent?: string } | null>(null);
  const [largeAttach, setLargeAttach] = useState<{ scope: "workspace" | "global"; name: string; sizeBytes: number } | null>(null);
  const [busy, setBusy] = useState(false);

  const openScratchTab = useCallback(
    (scope: ScratchScope, name: string, pristineEmpty = false) => {
      editorRef.current.openScratch(scratchPath(scope, name), { pristineEmpty });
      onShowEditor();
    },
    [editorRef, onShowEditor],
  );

  const runCreateBuffer = useCallback(
    async (scope: ScratchScope, initialContent = "", overwrite = false) => {
      setBusy(true);
      try {
        const entry = await scratches.createBuffer(scope, { initialContent, overwrite });
        setBufferOverwrite(null);
        if (entry.ref) {
          openScratchTab(entry.ref.scope, entry.ref.name, !initialContent && !overwrite);
        }
      } catch (e) {
        if (reason(e) === "BUFFER_NON_EMPTY" && !overwrite) {
          setBufferOverwrite({ scope, initialContent });
        } else {
          snack(message(e), { error: true });
        }
      } finally {
        setBusy(false);
      }
    },
    [scratches, openScratchTab, snack],
  );

  const openNewPicker = useCallback(
    (scope: ScratchScope) => {
      const sel = editorRef.current.activeSelection();
      setPicker({
        mode: "new",
        scope,
        initialContent: sel?.text,
        defaultExt: sel?.ext,
      });
    },
    [editorRef],
  );

  const openChangeTypeForEntry = useCallback((entry: ScratchEntry) => {
    if (!entry.ref) return;
    setPicker({
      mode: "change",
      ref: entry.ref,
      defaultExt: entry.extension || extensionFromPath(entry.ref.name),
    });
  }, []);

  const openChangeTypeForTab = useCallback(
    (tab: Tab) => {
      const refData = scratchRefFromPath(tab.path, effectiveDir);
      if (!refData) return;
      setPicker({
        mode: "change",
        ref: create(ScratchRefSchema, refData),
        defaultExt: extensionFromPath(tab.name),
      });
    },
    [effectiveDir],
  );

  const openPromoteForEntry = useCallback((entry: ScratchEntry) => {
    if (!entry.ref) return;
    setPromoteTarget({ ref: entry.ref, name: entry.ref.name });
  }, []);

  const openPromoteForTab = useCallback(
    (tab: Tab) => {
      const refData = scratchRefFromPath(tab.path, effectiveDir);
      if (!refData) return;
      setPromoteTarget({ ref: create(ScratchRefSchema, refData), name: tab.name });
    },
    [effectiveDir],
  );

  const dispatchAttach = useCallback(
    (scope: "workspace" | "global", name: string) => {
      addWeb({ dir: effectiveDir, block: scratchBlock({ scope, name }) });
      snack(t("desktop.scratches.attached", { name }));
    },
    [effectiveDir, snack],
  );

  const attachEntry = useCallback(
    (entry: ScratchEntry) => {
      if (!entry.ref) return;
      const scope: "workspace" | "global" = entry.ref.scope === ScratchScope.GLOBAL ? "global" : "workspace";
      const sizeBytes = Number(entry.sizeBytes);
      if (sizeBytes > scratchMaxAttachBytes) {
        setLargeAttach({ scope, name: entry.ref.name, sizeBytes });
        return;
      }
      dispatchAttach(scope, entry.ref.name);
    },
    [dispatchAttach],
  );

  const executePromote = useCallback(
    async (ref: ScratchRef, targetRelativePath: string, copyOnly: boolean) => {
      setBusy(true);
      try {
        const promotedPath = await scratches.promote(ref, targetRelativePath, copyOnly);
        setPromoteTarget(null);
        if (!copyOnly) {
          await editorRef.current.movedScratch(scratchPath(ref.scope, ref.name), null);
        }
        onFilesChanged();
        onOpenFile(promotedPath);
        snack(t("desktop.scratches.promoted", { path: promotedPath }));
      } catch (e) {
        snack(message(e), { error: true });
      } finally {
        setBusy(false);
      }
    },
    [scratches, editorRef, onFilesChanged, onOpenFile, snack],
  );

  const dropPromote = useCallback(
    async (payload: ScratchDragPayload, targetFolder: string) => {
      const ref = create(ScratchRefSchema, {
        scope: payload.scope,
        workspaceId: payload.scope === ScratchScope.WORKSPACE ? (payload.workspaceId || effectiveDir) : "",
        name: payload.name,
      });
      const targetRelativePath = targetFolder ? `${targetFolder}/${payload.name}` : payload.name;
      await executePromote(ref, targetRelativePath, false);
    },
    [effectiveDir, executePromote],
  );

  // Listen to window-level scratch commands from MenuBar, CommandPalette, and global shortcuts.
  useEffect(() => {
    const matchesTarget = (targetDir?: string) => {
      if (targetDir) return targetDir === dir || targetDir === effectiveDir;
      return visible;
    };

    const onNew = (e: Event) => {
      const d = (e as CustomEvent<NewScratchDetail>).detail ?? {};
      if (!matchesTarget(d.dir)) return;
      e.preventDefault();
      const scope = d.scope === "global" ? ScratchScope.GLOBAL : ScratchScope.WORKSPACE;
      if (d.buffer) {
        const sel = editorRef.current.activeSelection();
        void runCreateBuffer(scope, sel?.text ?? "", false);
      } else {
        openNewPicker(scope);
      }
    };

    const onOpen = (e: Event) => {
      const d = (e as CustomEvent<OpenScratchDetail>).detail;
      if (!d || !matchesTarget(d.dir)) return;
      e.preventDefault();
      const scope = d.scope === "global" ? ScratchScope.GLOBAL : ScratchScope.WORKSPACE;
      openScratchTab(scope, d.name, false);
    };

    const onChangeType = (e: Event) => {
      const d = (e as CustomEvent<{ dir?: string }>).detail ?? {};
      if (!matchesTarget(d.dir)) return;
      const activePath = editorRef.current.active;
      const activeTab = editorRef.current.tabs.find((x) => x.path === activePath);
      if (!activeTab || !parseScratchPath(activeTab.path)) {
        snack(t("desktop.scratches.no_active_scratch"));
        return;
      }
      openChangeTypeForTab(activeTab);
    };

    const onDelete = (e: Event) => {
      const d = (e as CustomEvent<{ dir?: string }>).detail ?? {};
      if (!matchesTarget(d.dir)) return;
      const activePath = editorRef.current.active;
      const refData = activePath ? scratchRefFromPath(activePath, effectiveDir) : null;
      if (!activePath || !refData) {
        snack(t("desktop.scratches.no_active_scratch"));
        return;
      }
      const ref = create(ScratchRefSchema, refData);
      void scratches
        .remove(ref)
        .then(() => editorRef.current.movedScratch(activePath, null))
        .catch((err) => snack(message(err), { error: true }));
    };

    window.addEventListener(newScratchEvent, onNew);
    window.addEventListener(openScratchEvent, onOpen);
    window.addEventListener(changeScratchTypeEvent, onChangeType);
    window.addEventListener(deleteScratchEvent, onDelete);
    return () => {
      window.removeEventListener(newScratchEvent, onNew);
      window.removeEventListener(openScratchEvent, onOpen);
      window.removeEventListener(changeScratchTypeEvent, onChangeType);
      window.removeEventListener(deleteScratchEvent, onDelete);
    };
  }, [dir, effectiveDir, visible, editorRef, openNewPicker, openScratchTab, openChangeTypeForTab, runCreateBuffer, scratches, snack]);

  const handlePickExtension = async (ext: string) => {
    if (!picker) return;
    const current = picker;
    setPicker(null);
    if (current.mode === "new") {
      try {
        const entry = await scratches.create(current.scope, ext, current.initialContent ?? "");
        if (entry.ref) {
          openScratchTab(entry.ref.scope, entry.ref.name, !current.initialContent);
        }
      } catch (e) {
        snack(message(e), { error: true });
      }
      return;
    }
    const fromPath = scratchPath(current.ref.scope, current.ref.name);
    try {
      const updated = await scratches.changeType(current.ref, ext);
      if (updated.ref) {
        await editorRef.current.movedScratch(fromPath, scratchPath(updated.ref.scope, updated.ref.name));
      }
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const dialogs: ReactNode = (
    <>
      {picker && (
        <ScratchTypePicker
          mode={picker.mode}
          scopeLabel={
            picker.mode === "new"
              ? picker.scope === ScratchScope.GLOBAL
                ? t("desktop.scratches.global")
                : t("desktop.scratches.workspace")
              : undefined
          }
          defaultExt={picker.defaultExt}
          onSelect={(ext) => void handlePickExtension(ext)}
          onClose={() => setPicker(null)}
        />
      )}
      {promoteTarget && (
        <PromoteScratchDialog
          initialPath={promoteTarget.name}
          busy={busy}
          onPromote={(targetPath, copyOnly) => void executePromote(promoteTarget.ref, targetPath, copyOnly)}
          onClose={() => setPromoteTarget(null)}
        />
      )}
      {bufferOverwrite && (
        <BufferOverwriteDialog
          busy={busy}
          onConfirm={() => void runCreateBuffer(bufferOverwrite.scope, bufferOverwrite.initialContent ?? "", true)}
          onClose={() => setBufferOverwrite(null)}
        />
      )}
      {largeAttach && (
        <LargeScratchAttachDialog
          name={largeAttach.name}
          sizeBytes={largeAttach.sizeBytes}
          onConfirm={() => {
            const item = largeAttach;
            setLargeAttach(null);
            dispatchAttach(item.scope, item.name);
          }}
          onClose={() => setLargeAttach(null)}
        />
      )}
    </>
  );

  return {
    scratches,
    openNewPicker,
    openChangeTypeForEntry,
    openChangeTypeForTab,
    openPromoteForEntry,
    openPromoteForTab,
    attachEntry,
    dropPromote,
    dialogs,
  };
}
