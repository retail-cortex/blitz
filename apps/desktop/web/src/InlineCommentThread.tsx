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

// Shared Antigravity-style inline review comment thread card used by PlanReviewBox
// and DiffView (REV-02, DESK-03).

import { useState } from "react";
import { mdiChevronUp, mdiClose, mdiCommentPlusOutline, mdiCommentTextOutline, mdiPencilOutline } from "@mdi/js";
import { Button, Icon, IconButton } from "@blitz/webui";
import { formatLineRange } from "./attachments";
import { t } from "./i18n";

/** One comment item rendered inside InlineCommentThread. */
export interface InlineCommentItem {
  key: string | number;
  startLine: number;
  endLine: number;
  comment: string;
}

/** Props for InlineCommentThread. */
export interface InlineCommentThreadProps {
  items: readonly InlineCommentItem[];
  onReply?: () => void;
  onCollapse: () => void;
  onEdit?: (item: InlineCommentItem, nextComment: string) => void;
  onRemove?: (item: InlineCommentItem) => void;
}

/** Expandable/collapsible inline comment thread rendered directly below an anchored line. */
export function InlineCommentThread({ items, onReply, onCollapse, onEdit, onRemove }: InlineCommentThreadProps) {
  const [editing, setEditing] = useState<{ key: string | number; draft: string } | null>(null);
  if (items.length === 0) return null;
  const first = items[0];

  const commitEdit = (item: InlineCommentItem) => {
    if (!editing || !onEdit) return;
    const trimmed = editing.draft.trim();
    if (!trimmed) return;
    onEdit(item, trimmed);
    setEditing(null);
  };

  return (
    <div className="inline-comment-thread">
      <div className="inline-comment-head">
        <Icon path={mdiCommentTextOutline} size="sm" />
        <code className="mono">{formatLineRange(first.startLine, first.endLine)}</code>
        <span className="spacer" />
        {onReply && <IconButton small icon={mdiCommentPlusOutline} label={t("desktop.review.reply_comment")} onClick={onReply} />}
        <IconButton small icon={mdiChevronUp} label={t("desktop.review.collapse_comments")} onClick={onCollapse} />
      </div>
      {items.map((item) => (
        <div key={item.key} className="inline-comment-entry">
          {editing?.key === item.key ? (
            <div className="stack" style={{ gap: 6 }}>
              <textarea
                className="input diff-comment-input"
                rows={2}
                autoFocus
                value={editing.draft}
                aria-label={t("desktop.review.edit_comment")}
                onChange={(e) => setEditing({ key: item.key, draft: e.target.value })}
                onKeyDown={(e) => {
                  if (e.key === "Escape") {
                    e.preventDefault();
                    setEditing(null);
                  } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                    e.preventDefault();
                    commitEdit(item);
                  }
                }}
              />
              <div className="diff-comment-actions">
                <Button small onClick={() => setEditing(null)}>
                  {t("desktop.cancel")}
                </Button>
                <Button small variant="filled" disabled={!editing.draft.trim()} onClick={() => commitEdit(item)}>
                  {t("desktop.review.save_comment")}
                </Button>
              </div>
            </div>
          ) : (
            <div className="row" style={{ gap: 8, alignItems: "flex-start" }}>
              <span className="t-body-sm spacer inline-comment-body">{item.comment}</span>
              {onEdit && (
                <IconButton
                  small
                  icon={mdiPencilOutline}
                  label={t("desktop.review.edit_comment")}
                  onClick={() => setEditing({ key: item.key, draft: item.comment })}
                />
              )}
              {onRemove && (
                <IconButton small icon={mdiClose} label={t("desktop.review.plan_remove")} onClick={() => onRemove(item)} />
              )}
            </div>
          )}
        </div>
      ))}
    </div>
  );
}
