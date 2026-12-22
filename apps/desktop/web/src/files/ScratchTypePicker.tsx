// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Filterable Scratch Type Picker and compact Scratch dialogs: Promote to
// Workspace, non-empty buffer_1.txt overwrite confirmation, and >5 MB attach
// soft warning (Implements: SCR-01, SCR-04, SCR-06, SCR-07, SCR-10, SCR-12).
import { useEffect, useMemo, useRef, useState } from "react";
import { mdiAlertOutline, mdiFileMoveOutline, mdiMagnify, mdiNotePlusOutline } from "@mdi/js";
import { Button, Dialog, Icon, useModal } from "@blitz/webui";
import { formatBytes } from "../bytes";
import { t } from "../i18n";
import { fileIcon } from "./icons";
import { filterScratchLanguages, scratchMaxAttachBytes, type ScratchLanguageOption } from "./scratchTabs";

const validCustomExt = /^[a-z0-9][a-z0-9_+-]*$/;

/**
 * Filterable modal picker listing supported scratch languages/extensions,
 * reusable for "New Scratch File" and "Change Language / Type"
 * (Implements: SCR-01, SCR-04, SCR-06).
 */
export function ScratchTypePicker({
  mode,
  scopeLabel,
  defaultExt = "",
  onSelect,
  onClose,
}: {
  mode: "new" | "change";
  scopeLabel?: string;
  defaultExt?: string;
  onSelect: (ext: string) => void;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const [pick, setPick] = useState(0);
  const box = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const list = useRef<HTMLDivElement>(null);
  useModal(box, onClose);

  const options = useMemo<ScratchLanguageOption[]>(() => {
    const matches = filterScratchLanguages(query, defaultExt);
    const clean = query.trim().replace(/^\.+/, "").toLowerCase();
    if (clean && validCustomExt.test(clean) && !matches.some((m) => m.ext === clean)) {
      return [...matches, { id: clean, name: t("desktop.scratches.custom_ext", { ext: `.${clean}` }), ext: clean }];
    }
    return matches;
  }, [query, defaultExt]);

  useEffect(() => {
    input.current?.focus();
  }, []);

  useEffect(() => {
    setPick(0);
  }, [query]);

  useEffect(() => {
    list.current?.querySelector(".palette-item.on")?.scrollIntoView?.({ block: "nearest" });
  }, [pick]);

  const title =
    mode === "change"
      ? t("desktop.scratches.change_type")
      : scopeLabel
        ? `${t("desktop.scratches.new")} · ${scopeLabel}`
        : t("desktop.scratches.new");

  const choose = (opt: ScratchLanguageOption | undefined) => {
    if (!opt) return;
    onSelect(opt.ext);
  };

  return (
    <div className="scrim palette-scrim" onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div className="scrim-drag drag-region" aria-hidden />
      <div className="palette scratch-type-picker" role="dialog" aria-modal="true" aria-label={title} ref={box}>
        <div className="palette-search">
          <Icon path={mdiMagnify} />
          <input
            ref={input}
            value={query}
            placeholder={t("desktop.scratches.picker_placeholder")}
            aria-label={title}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                e.preventDefault();
                if (options.length) setPick((p) => (p + (e.key === "ArrowDown" ? 1 : options.length - 1)) % options.length);
              } else if (e.key === "Enter") {
                e.preventDefault();
                choose(options[Math.min(pick, Math.max(0, options.length - 1))]);
              }
            }}
          />
          {scopeLabel && <span className="chip static small">{scopeLabel}</span>}
        </div>
        <div className="palette-list" ref={list} role="listbox" aria-label={title}>
          {options.length === 0 && <p className="palette-empty muted">{t("desktop.scratches.picker_none")}</p>}
          {options.map((opt, i) => (
            <button
              key={`${opt.id}:${opt.ext}`}
              type="button"
              role="option"
              aria-selected={i === pick}
              className={`palette-item ${i === pick ? "on" : ""}`}
              onMouseEnter={() => setPick(i)}
              onClick={() => choose(opt)}
            >
              <Icon path={fileIcon(`scratch.${opt.ext}`)} />
              <span className="ellipsis">{opt.name}</span>
              <span className="detail mono muted t-body-sm">.{opt.ext}</span>
            </button>
          ))}
        </div>
        <div className="palette-foot t-body-sm muted">
          <kbd>↑</kbd>
          <kbd>↓</kbd> {t("desktop.keys.choose")} · <kbd>{t("desktop.keys.enter")}</kbd> {t("desktop.keys.run")} · <kbd>{t("desktop.keys.esc")}</kbd> {t("desktop.keys.close")}
        </div>
      </div>
    </div>
  );
}

/**
 * Compact dialog prompting for a workspace-relative target path to move or copy
 * a scratch file into the Git repository (Implements: SCR-07).
 */
export function PromoteScratchDialog({
  initialPath,
  busy = false,
  onPromote,
  onClose,
}: {
  initialPath: string;
  busy?: boolean;
  onPromote: (targetRelativePath: string, copyOnly: boolean) => void;
  onClose: () => void;
}) {
  const [targetPath, setTargetPath] = useState(initialPath);
  const [copyOnly, setCopyOnly] = useState(false);
  const trimmed = targetPath.trim();

  const submit = () => {
    if (!trimmed || busy) return;
    onPromote(trimmed, copyOnly);
  };

  return (
    <Dialog
      title={t("desktop.scratches.promote_title")}
      icon={mdiFileMoveOutline}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t("desktop.cancel")}
          </Button>
          <Button variant="filled" disabled={!trimmed || busy} onClick={submit}>
            {copyOnly ? t("desktop.scratches.promote_copy") : t("desktop.scratches.promote_move")}
          </Button>
        </>
      }
    >
      <div className="stack" style={{ gap: 10 }}>
        <p className="muted t-body-sm">{t("desktop.scratches.promote_body")}</p>
        <input
          className="input mono"
          autoFocus
          value={targetPath}
          aria-label={t("desktop.scratches.promote_path_label")}
          placeholder={t("desktop.scratches.promote_path_placeholder")}
          onChange={(e) => setTargetPath(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              submit();
            }
          }}
        />
        <label className="row t-body-sm" style={{ gap: 8, cursor: "pointer" }}>
          <input type="checkbox" checked={copyOnly} onChange={(e) => setCopyOnly(e.target.checked)} />
          <span>{t("desktop.scratches.promote_keep_original")}</span>
        </label>
      </div>
    </Dialog>
  );
}

/**
 * Confirmation dialog shown when rotating back to buffer_1.txt and it contains
 * non-empty content (Implements: SCR-10).
 */
export function BufferOverwriteDialog({
  bufferName = "buffer_1.txt",
  busy = false,
  onConfirm,
  onClose,
}: {
  bufferName?: string;
  busy?: boolean;
  onConfirm: () => void;
  onClose: () => void;
}) {
  return (
    <Dialog
      title={t("desktop.scratches.buffer_overwrite_title")}
      icon={mdiNotePlusOutline}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose} disabled={busy}>
            {t("desktop.cancel")}
          </Button>
          <Button variant="filled" danger disabled={busy} onClick={onConfirm}>
            {t("desktop.scratches.buffer_overwrite_confirm")}
          </Button>
        </>
      }
    >
      <p>{t("desktop.scratches.buffer_overwrite_body", { name: bufferName })}</p>
    </Dialog>
  );
}

/**
 * Soft confirmation warning shown when attaching a scratch file larger than
 * the 5 MB soft limit to a chat session (Implements: SCR-12).
 */
export function LargeScratchAttachDialog({
  name,
  sizeBytes,
  limitBytes = scratchMaxAttachBytes,
  onConfirm,
  onClose,
}: {
  name: string;
  sizeBytes: number;
  limitBytes?: number;
  onConfirm: () => void;
  onClose: () => void;
}) {
  return (
    <Dialog
      title={t("desktop.scratches.large_attach_title")}
      icon={mdiAlertOutline}
      onClose={onClose}
      footer={
        <>
          <Button onClick={onClose}>{t("desktop.cancel")}</Button>
          <Button variant="filled" onClick={onConfirm}>
            {t("desktop.scratches.large_attach_confirm")}
          </Button>
        </>
      }
    >
      <p>{t("desktop.scratches.large_attach_body", { name, size: formatBytes(sizeBytes), limit: formatBytes(limitBytes) })}</p>
    </Dialog>
  );
}
