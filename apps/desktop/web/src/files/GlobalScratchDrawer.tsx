// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Project-less Global Scratch fallback hosted by App.tsx when no workspace is
// open: handles Cmd/Ctrl+Shift+Alt+N, New Global Scratch File, New Scratch
// Buffer, and opening/editing global scratches (Implements: SCR-01, SCR-02, SCR-05, SCR-06, SCR-08, SCR-10).
import { useCallback, useEffect, useRef, useState } from "react";
import { create } from "@bufbuild/protobuf";
import { mdiNoteTextOutline } from "@mdi/js";
import { Drawer, useSnackbar } from "@blitz/webui";
import { message, reason } from "../errors";
import {
  changeScratchTypeEvent,
  deleteScratchEvent,
  newScratchEvent,
  openScratchEvent,
  type NewScratchDetail,
  type OpenScratchDetail,
} from "../events";
import { ScratchRefSchema, ScratchScope, type ScratchRef } from "../gen/blitz/v1/scratch_pb";
import { t } from "../i18n";
import { EditorPane } from "./EditorPane";
import { extensionFromPath, parseScratchPath, scratchPath, scratchRefFromPath } from "./scratchTabs";
import { BufferOverwriteDialog, ScratchTypePicker } from "./ScratchTypePicker";
import { useEditor, type Tab } from "./useEditor";
import { useScratches } from "./useScratches";

/**
 * Handles Global scratches when no workspace is open (project-less fallback).
 * Only reacts to scratch events that were not already claimed by an active Workspace.
 */
export function GlobalScratchHost({ hasWorkspace }: { hasWorkspace: boolean }) {
  const snack = useSnackbar();
  const editor = useEditor("");
  const editorRef = useRef(editor);
  editorRef.current = editor;
  const scratches = useScratches("", {
    onEvent: (ev) => editorRef.current.handleScratchEvent(ev),
  });

  const [drawerOpen, setDrawerOpen] = useState(false);
  const [picker, setPicker] = useState<{ mode: "new"; defaultExt?: string } | { mode: "change"; ref: ScratchRef; defaultExt?: string } | null>(null);
  const [bufferOverwrite, setBufferOverwrite] = useState(false);
  const [busy, setBusy] = useState(false);

  const openGlobal = useCallback((name: string, pristineEmpty = false) => {
    editorRef.current.openScratch(scratchPath(ScratchScope.GLOBAL, name), { pristineEmpty });
    setDrawerOpen(true);
  }, []);

  const createGlobalBuffer = useCallback(
    async (overwrite = false) => {
      setBusy(true);
      try {
        const entry = await scratches.createBuffer(ScratchScope.GLOBAL, { overwrite });
        setBufferOverwrite(false);
        if (entry.ref) openGlobal(entry.ref.name, !overwrite);
      } catch (e) {
        if (reason(e) === "BUFFER_NON_EMPTY" && !overwrite) setBufferOverwrite(true);
        else snack(message(e), { error: true });
      } finally {
        setBusy(false);
      }
    },
    [scratches, openGlobal, snack],
  );

  useEffect(() => {
    if (hasWorkspace) return;
    const onNew = (e: Event) => {
      if (e.defaultPrevented) return;
      const d = (e as CustomEvent<NewScratchDetail>).detail ?? {};
      e.preventDefault();
      if (d.buffer) void createGlobalBuffer(false);
      else setPicker({ mode: "new" });
    };
    const onOpen = (e: Event) => {
      if (e.defaultPrevented) return;
      const d = (e as CustomEvent<OpenScratchDetail>).detail;
      if (!d) return;
      e.preventDefault();
      openGlobal(d.name, false);
    };
    const onChangeType = () => {
      const activePath = editorRef.current.active;
      const refData = activePath ? scratchRefFromPath(activePath, "") : null;
      if (!activePath || !refData) return;
      setPicker({ mode: "change", ref: create(ScratchRefSchema, refData), defaultExt: extensionFromPath(activePath) });
    };
    const onDelete = () => {
      const activePath = editorRef.current.active;
      const refData = activePath ? scratchRefFromPath(activePath, "") : null;
      if (!activePath || !refData) return;
      void scratches
        .remove(create(ScratchRefSchema, refData))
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
  }, [hasWorkspace, createGlobalBuffer, openGlobal, scratches, snack]);

  useEffect(() => {
    if (drawerOpen && editor.tabs.length === 0) setDrawerOpen(false);
  }, [drawerOpen, editor.tabs.length]);

  const handleSelectExt = async (ext: string) => {
    if (!picker) return;
    const cur = picker;
    setPicker(null);
    if (cur.mode === "new") {
      try {
        const entry = await scratches.create(ScratchScope.GLOBAL, ext, "");
        if (entry.ref) openGlobal(entry.ref.name, true);
      } catch (e) {
        snack(message(e), { error: true });
      }
      return;
    }
    const fromPath = scratchPath(cur.ref.scope, cur.ref.name);
    try {
      const updated = await scratches.changeType(cur.ref, ext);
      if (updated.ref) await editorRef.current.movedScratch(fromPath, scratchPath(updated.ref.scope, updated.ref.name));
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  const handleChangeTabType = (tab: Tab) => {
    const parsed = parseScratchPath(tab.path);
    if (!parsed) return;
    setPicker({
      mode: "change",
      ref: create(ScratchRefSchema, { scope: parsed.scope, workspaceId: "", name: parsed.name }),
      defaultExt: extensionFromPath(tab.name),
    });
  };

  return (
    <>
      {drawerOpen && editor.tabs.length > 0 && (
        <Drawer title={t("desktop.scratches.global")} icon={mdiNoteTextOutline} onClose={() => setDrawerOpen(false)}>
          <div className="global-scratch-editor">
            <EditorPane model={editor} onReveal={() => {}} onChangeScratchType={handleChangeTabType} />
          </div>
        </Drawer>
      )}
      {picker && (
        <ScratchTypePicker
          mode={picker.mode}
          scopeLabel={picker.mode === "new" ? t("desktop.scratches.global") : undefined}
          defaultExt={picker.defaultExt}
          onSelect={(ext) => void handleSelectExt(ext)}
          onClose={() => setPicker(null)}
        />
      )}
      {bufferOverwrite && (
        <BufferOverwriteDialog busy={busy} onConfirm={() => void createGlobalBuffer(true)} onClose={() => setBufferOverwrite(false)} />
      )}
    </>
  );
}
