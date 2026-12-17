/**
 * Copyright 2026 Retail Cortex
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Implements: REV-01 — inline review comment popover for VisualEditor.tsx.

import { useState } from "react";
import type { Editor } from "@tiptap/core";
import { mdiCommentPlusOutline } from "@mdi/js";
import { Button, Icon } from "@blitz/webui";
import { compactQuote, formatLineRange } from "../../attachments";
import { t } from "../../i18n";
import type { VisualSelectionTarget } from "./reviewComment";

/** Props for VisualCommentForm, the inline comment composer inside VisualEditor. */
export interface VisualCommentPopoverProps {
  editor: Editor;
  path: string;
  target: VisualSelectionTarget;
  allowBlocking?: boolean;
  onCancel: () => void;
  onSubmit: (note: string, blocking: boolean) => void;
}

/** Inline review comment editor box shown inside VisualEditor's popover. */
export function VisualCommentForm({ editor, path, target, allowBlocking = false, onCancel, onSubmit }: VisualCommentPopoverProps) {
  const [note, setNote] = useState("");
  const [blocking, setBlocking] = useState(false);

  const close = () => {
    onCancel();
    editor.commands.focus();
  };

  const submit = () => {
    const trimmed = note.trim();
    if (!trimmed) return;
    onSubmit(trimmed, blocking);
    editor.commands.focus();
  };

  return (
    <div className="diff-comment-box visual-comment-box">
      <div className="diff-comment-head">
        <Icon path={mdiCommentPlusOutline} size="sm" />
        <code className="mono ellipsis">
          {path} ({formatLineRange(target.startLine, target.endLine)})
        </code>
        {target.requirementId && <span className="chip static">{target.requirementId}</span>}
      </div>
      {target.snippet && <p className="t-body-sm muted ellipsis">{compactQuote(target.snippet, 96)}</p>}
      <textarea
        className="input diff-comment-input"
        rows={3}
        autoFocus
        value={note}
        aria-label={t("desktop.review.add_comment")}
        placeholder={t("desktop.review.placeholder")}
        onChange={(e) => setNote(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Escape") {
            e.preventDefault();
            e.stopPropagation();
            close();
          } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
            e.preventDefault();
            e.stopPropagation();
            submit();
          }
        }}
      />
      {allowBlocking && (
        <label className="row check t-body-sm" style={{ gap: 6 }}>
          <input type="checkbox" checked={blocking} onChange={(e) => setBlocking(e.target.checked)} />
          <span>{t("desktop.review.blocking")}</span>
        </label>
      )}
      <div className="diff-comment-actions">
        <Button small onClick={close}>
          {t("desktop.cancel")}
        </Button>
        <Button small variant="filled" disabled={!note.trim()} onClick={submit}>
          {t("desktop.review.submit")}
        </Button>
      </div>
    </div>
  );
}
