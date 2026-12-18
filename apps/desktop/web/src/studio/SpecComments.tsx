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

// Implements: REV-01, REV-04 — persisted spec review comments panel in
// SpecsPane.tsx showing resolved and unresolved comments, blocking badges,
// inline composer, resolve/reopen actions, and reuse of the review_comment
// attachment model.

import { useMemo, useState } from "react";
import {
  mdiAlertCircleOutline,
  mdiCheckCircleOutline,
  mdiChevronDown,
  mdiChevronUp,
  mdiCommentPlusOutline,
  mdiCommentTextMultipleOutline,
  mdiMessageArrowRightOutline,
  mdiRestore,
} from "@mdi/js";
import { Button, Icon, IconButton, Segmented } from "@blitz/webui";
import { compactQuote, formatLineRange } from "../attachments";
import { addReviewComment } from "../events";
import type { SpecRequirement, SpecReviewComment } from "../gen/blitz/v1/workspace_pb";
import { t } from "../i18n";

/** Draft target for adding a new inline spec review comment. */
export interface SpecCommentDraft {
  requirementId: string;
  startLine: number;
  endLine: number;
  snippet: string;
}

/** Input emitted when the user submits a new spec review comment. */
export interface SpecCommentSubmit extends SpecCommentDraft {
  body: string;
  blocking: boolean;
}

/** Resolution filter applied to the spec review comments list. */
export type CommentFilter = "all" | "open" | "resolved";

/** Computes per-requirement unresolved and blocking comment counts. */
export function commentCountsByRequirement(comments: readonly SpecReviewComment[]): Map<string, { open: number; blocking: number }> {
  const counts = new Map<string, { open: number; blocking: number }>();
  for (const c of comments) {
    if (c.resolved || !c.requirementId) continue;
    const cur = counts.get(c.requirementId) ?? { open: 0, blocking: 0 };
    cur.open += 1;
    if (c.blocking) cur.blocking += 1;
    counts.set(c.requirementId, cur);
  }
  return counts;
}

/** Filters comments by resolution state, keeping unresolved blocking comments first. */
export function filterSpecComments(comments: readonly SpecReviewComment[], filter: CommentFilter): SpecReviewComment[] {
  const list = comments.filter((c) => (filter === "open" ? !c.resolved : filter === "resolved" ? c.resolved : true));
  return [...list].sort((a, b) => {
    if (a.resolved !== b.resolved) return a.resolved ? 1 : -1;
    if (a.blocking !== b.blocking) return a.blocking ? -1 : 1;
    return 0;
  });
}

/**
 * Surfaces resolved and unresolved spec review comments from .agents/.ledger/,
 * lets users add requirement- or line-anchored comments, resolve/reopen them,
 * and attach any comment to chat as a review_comment chip (Implements: REV-01, REV-04).
 */
export function SpecCommentsPanel({
  workspace,
  specPath,
  requirements,
  comments,
  draft,
  busy,
  defaultCollapsed = false,
  onDraft,
  onAdd,
  onResolve,
  onAttachNotice,
}: {
  workspace: string;
  specPath: string;
  requirements: SpecRequirement[];
  comments: SpecReviewComment[];
  draft: SpecCommentDraft | null;
  busy?: boolean;
  defaultCollapsed?: boolean;
  onDraft: (d: SpecCommentDraft | null) => void;
  onAdd: (c: SpecCommentSubmit) => Promise<void> | void;
  onResolve: (id: string, resolved: boolean, resolution: string) => Promise<void> | void;
  onAttachNotice?: () => void;
}) {
  const [filter, setFilter] = useState<CommentFilter>("all");
  const [collapsed, setCollapsed] = useState(defaultCollapsed);
  const [body, setBody] = useState("");
  const [blocking, setBlocking] = useState(false);
  const [resolvingId, setResolvingId] = useState<string | null>(null);
  const [resolutionText, setResolutionText] = useState("");
  const showList = !collapsed || !!draft;

  const openCount = useMemo(() => comments.filter((c) => !c.resolved).length, [comments]);
  const blockingCount = useMemo(() => comments.filter((c) => !c.resolved && c.blocking).length, [comments]);
  const resolvedCount = comments.length - openCount;
  const visible = useMemo(() => filterSpecComments(comments, filter), [comments, filter]);

  const submitDraft = async () => {
    const trimmed = body.trim();
    if (!draft || !trimmed || busy) return;
    await onAdd({ ...draft, body: trimmed, blocking });
    setBody("");
    setBlocking(false);
    onDraft(null);
  };

  const attachToChat = (c: SpecReviewComment) => {
    const snippetParts = [c.requirementId ? `[${c.requirementId}]` : "", c.snippet].filter(Boolean);
    addReviewComment({
      dir: workspace,
      path: specPath,
      startLine: c.startLine || 1,
      endLine: c.endLine || c.startLine || 1,
      snippet: snippetParts.join(" "),
      comment: c.body,
    });
    onAttachNotice?.();
  };

  return (
    <div className="card outlined stack spec-comments" style={{ gap: 8 }}>
      <div className="row wrap" style={{ gap: 8 }}>
        <span className="row t-title-sm spacer" style={{ gap: 6 }}>
          <Icon path={mdiCommentTextMultipleOutline} size="sm" />
          {t("desktop.review.spec_comments")}
          {openCount > 0 && <span className={`chip static ${blockingCount > 0 ? "error-text" : ""}`}>{openCount}</span>}
        </span>
        <Segmented<CommentFilter>
          small
          label={t("desktop.review.spec_comments")}
          value={filter}
          options={[
            { value: "all", label: `${t("desktop.review.filter_all")} (${comments.length})` },
            { value: "open", label: `${t("desktop.review.filter_open")} (${openCount})` },
            { value: "resolved", label: `${t("desktop.review.filter_resolved")} (${resolvedCount})` },
          ]}
          onChange={setFilter}
        />
        <Button
          small
          icon={mdiCommentPlusOutline}
          disabled={busy}
          onClick={() => onDraft({ requirementId: "", startLine: 0, endLine: 0, snippet: "" })}
        >
          {t("desktop.review.submit")}
        </Button>
        {comments.length > 0 && (
          <IconButton
            small
            icon={showList ? mdiChevronUp : mdiChevronDown}
            label={t("desktop.review.toggle_comments", { count: comments.length })}
            onClick={() => setCollapsed((v) => !v)}
          />
        )}
      </div>

      {draft && (
        <div className="diff-comment-box spec-comment-form">
          <div className="row wrap" style={{ gap: 8 }}>
            <label className="row t-body-sm" style={{ gap: 6 }}>
              <span className="muted">{t("desktop.review.requirement_label")}</span>
              <select
                className="input"
                aria-label={t("desktop.review.requirement_label")}
                value={draft.requirementId}
                onChange={(e) => {
                  const reqId = e.target.value;
                  const match = requirements.find((r) => r.id === reqId);
                  onDraft({
                    requirementId: reqId,
                    startLine: match?.line ?? draft.startLine,
                    endLine: match?.line ?? draft.endLine,
                    snippet: match ? `${match.id}: ${match.text}` : draft.snippet,
                  });
                }}
              >
                <option value="">{t("desktop.review.requirement_general")}</option>
                {requirements.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.id}
                  </option>
                ))}
              </select>
            </label>
            {draft.startLine > 0 && <code className="mono">{formatLineRange(draft.startLine, draft.endLine || draft.startLine)}</code>}
          </div>
          {draft.snippet && <p className="t-body-sm muted ellipsis">{compactQuote(draft.snippet, 120)}</p>}
          <textarea
            className="input diff-comment-input"
            rows={2}
            autoFocus
            value={body}
            aria-label={t("desktop.review.add_comment")}
            placeholder={t("desktop.review.placeholder")}
            onChange={(e) => setBody(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") {
                e.preventDefault();
                onDraft(null);
                setBody("");
              } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                e.preventDefault();
                void submitDraft();
              }
            }}
          />
          <label className="row check t-body-sm" style={{ gap: 6 }}>
            <input type="checkbox" checked={blocking} onChange={(e) => setBlocking(e.target.checked)} />
            <span>{t("desktop.review.blocking")}</span>
          </label>
          <div className="diff-comment-actions">
            <Button
              small
              onClick={() => {
                onDraft(null);
                setBody("");
              }}
            >
              {t("desktop.cancel")}
            </Button>
            <Button small variant="filled" disabled={busy || !body.trim()} onClick={() => void submitDraft()}>
              {t("desktop.review.submit")}
            </Button>
          </div>
        </div>
      )}

      {showList &&
        (visible.length === 0 ? (
          <p className="t-body-sm muted">{t("desktop.review.spec_comments_none")}</p>
        ) : (
          <div className="stack" style={{ gap: 6 }}>
          {visible.map((c) => (
            <div key={c.id} className={`spec-comment-item ${c.resolved ? "is-resolved" : ""} ${c.blocking && !c.resolved ? "is-blocking" : ""}`}>
              <div className="row wrap" style={{ gap: 6 }}>
                {c.requirementId && <strong>{c.requirementId}</strong>}
                {c.startLine > 0 && <code className="mono">{formatLineRange(c.startLine, c.endLine || c.startLine)}</code>}
                {c.blocking && !c.resolved && (
                  <span className="row t-body-sm error-text" style={{ gap: 3 }}>
                    <Icon path={mdiAlertCircleOutline} size="sm" />
                    {t("desktop.review.blocking_badge")}
                  </span>
                )}
                {c.resolved && (
                  <span className="row t-body-sm ok-text" style={{ gap: 3 }}>
                    <Icon path={mdiCheckCircleOutline} size="sm" />
                    {t("desktop.review.resolved_badge")}
                  </span>
                )}
                {c.author && <span className="t-body-sm muted">· {c.author}</span>}
                <span className="spacer" />
                <IconButton small icon={mdiMessageArrowRightOutline} label={t("desktop.review.comment_in_chat")} onClick={() => attachToChat(c)} />
                {c.resolved ? (
                  <Button small icon={mdiRestore} disabled={busy} onClick={() => void onResolve(c.id, false, "")}>
                    {t("desktop.review.reopen")}
                  </Button>
                ) : resolvingId === c.id ? null : (
                  <Button
                    small
                    icon={mdiCheckCircleOutline}
                    disabled={busy}
                    onClick={() => {
                      setResolvingId(c.id);
                      setResolutionText("");
                    }}
                  >
                    {t("desktop.review.resolve")}
                  </Button>
                )}
              </div>
              {c.snippet && <p className="t-body-sm muted ellipsis">{compactQuote(c.snippet, 120)}</p>}
              <p className="t-body-sm">{c.body}</p>
              {c.resolved && (c.resolution || c.resolvedBy) && (
                <p className="t-body-sm muted">
                  {[c.resolvedBy, c.resolution].filter(Boolean).join(" · ")}
                </p>
              )}
              {resolvingId === c.id && !c.resolved && (
                <div className="row wrap" style={{ gap: 6 }}>
                  <input
                    className="input spacer"
                    autoFocus
                    value={resolutionText}
                    placeholder={t("desktop.review.resolution_placeholder")}
                    onChange={(e) => setResolutionText(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Escape") setResolvingId(null);
                      if (e.key === "Enter") {
                        const text = resolutionText.trim();
                        setResolvingId(null);
                        void onResolve(c.id, true, text);
                      }
                    }}
                  />
                  <Button small onClick={() => setResolvingId(null)}>
                    {t("desktop.cancel")}
                  </Button>
                  <Button
                    small
                    variant="filled"
                    disabled={busy}
                    onClick={() => {
                      const text = resolutionText.trim();
                      setResolvingId(null);
                      void onResolve(c.id, true, text);
                    }}
                  >
                    {t("desktop.review.resolve")}
                  </Button>
                </div>
              )}
            </div>
          ))}
          </div>
        ))}
    </div>
  );
}
