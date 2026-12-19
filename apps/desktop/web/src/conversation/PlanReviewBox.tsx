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

// Implements: REV-02 — line-anchored inline comments on /plan review cards,
// encoding structured JSON PlanReviewResponse alongside keep/revise actions
// so the agent revises the plan before CarryOutPrompt execution.

import { Fragment, useMemo, useState } from "react";
import { mdiCommentPlusOutline, mdiCommentTextOutline, mdiPlus } from "@mdi/js";
import { Button, Icon } from "@blitz/webui";
import { formatLineRange } from "../attachments";
import type { Question } from "../gen/blitz/v1/turn_pb";
import { t, tn } from "../i18n";
import { InlineCommentThread } from "../InlineCommentThread";

/** Structured inline comment attached to a /plan proposal (matches tools.PlanInlineComment). */
export interface PlanInlineComment {
  start_line?: number;
  end_line?: number;
  snippet?: string;
  comment: string;
}

/** Structured response sent back to exit_plan_mode (matches tools.PlanReviewResponse). */
export interface PlanReviewPayload {
  action: "execute" | "execute_edits" | "keep" | "revise";
  feedback?: string;
  comments?: PlanInlineComment[];
}

/** Extracted plan Markdown and action labels from an exit_plan_mode prompt. */
export interface ParsedPlanReview {
  planText: string;
  executeOption: string;
  executeEditsOption: string;
  keepOption: string;
}

/** Detects whether q is an exit_plan_mode plan review prompt and extracts its plan Markdown. */
export function extractPlanReview(q: Pick<Question, "question" | "options" | "multiSelect" | "secret">): ParsedPlanReview | null {
  if (q.secret || q.multiSelect || q.options.length !== 3) return null;
  const prefix = `${t("plan.review.title")}\n\n`;
  const suffix = `\n\n${t("plan.review.ask")}`;
  if (!q.question.startsWith(prefix) || !q.question.endsWith(suffix)) return null;
  const planText = q.question.slice(prefix.length, q.question.length - suffix.length).trim();
  if (!planText) return null;
  return {
    planText,
    executeOption: q.options[0],
    executeEditsOption: q.options[1],
    keepOption: q.options[2],
  };
}

/** Encodes a structured plan review response for exit_plan_mode (Implements: REV-02). */
export function encodePlanReview(payload: PlanReviewPayload): string {
  return JSON.stringify(payload);
}

/**
 * Renders a /plan proposal with clickable line gutters for inline review
 * comments directly beneath commented lines, expandable/collapsible via the
 * gutter comment icon, and sends structured keep/revise payloads back to
 * exit_plan_mode (Implements: REV-02).
 */
export function PlanReviewBox({
  review,
  feedback,
  onAnswer,
}: {
  review: ParsedPlanReview;
  feedback: string;
  onAnswer: (answer: string) => void;
}) {
  const lines = review.planText.split("\n");
  const [composerRange, setComposerRange] = useState<{ start: number; end: number } | null>(null);
  const [note, setNote] = useState("");
  const [comments, setComments] = useState<PlanInlineComment[]>([]);
  const [expandedLines, setExpandedLines] = useState<Set<number>>(() => new Set());

  const commentsByAnchor = useMemo(() => {
    const map = new Map<number, Array<{ item: PlanInlineComment; idx: number }>>();
    comments.forEach((item, idx) => {
      const anchor = item.end_line ?? item.start_line ?? 1;
      const list = map.get(anchor) ?? [];
      list.push({ item, idx });
      map.set(anchor, list);
    });
    return map;
  }, [comments]);

  const openComposer = (lineNum: number, shiftKey = false) => {
    setComposerRange((cur) => {
      if (shiftKey && cur) {
        return { start: Math.min(cur.start, lineNum), end: Math.max(cur.start, lineNum) };
      }
      return { start: lineNum, end: lineNum };
    });
    setNote("");
  };

  const toggleExpanded = (lineNum: number) => {
    setExpandedLines((cur) => {
      const next = new Set(cur);
      if (next.has(lineNum)) next.delete(lineNum);
      else next.add(lineNum);
      return next;
    });
  };

  const addComment = () => {
    const trimmed = note.trim();
    if (!composerRange || !trimmed) return;
    const { start, end } = composerRange;
    const snippet = lines.slice(start - 1, end).join("\n");
    setComments((cur) => [...cur, { start_line: start, end_line: end, snippet, comment: trimmed }]);
    setExpandedLines((cur) => new Set(cur).add(end));
    setComposerRange(null);
    setNote("");
  };

  const sendStructured = (action: "revise" | "keep") => {
    const trimmedFeedback = feedback.trim();
    onAnswer(
      encodePlanReview({
        action,
        ...(trimmedFeedback ? { feedback: trimmedFeedback } : {}),
        comments,
      }),
    );
  };

  return (
    <div className="stack plan-review-box" style={{ gap: 8 }}>
      <p className="t-label muted">{t("plan.review.title")}</p>
      <pre className="diff-lines plan-review-lines">
        {lines.map((line, idx) => {
          const lineNum = idx + 1;
          const isComposingHere = composerRange?.end === lineNum;
          const inComposerRange = Boolean(composerRange && lineNum >= composerRange.start && lineNum <= composerRange.end);
          const anchored = commentsByAnchor.get(lineNum) ?? [];
          const hasAnchored = anchored.length > 0;
          const inCommentRange = comments.some(
            (c) => lineNum >= (c.start_line ?? 0) && lineNum <= (c.end_line ?? c.start_line ?? 0),
          );
          const isExpanded = expandedLines.has(lineNum);

          return (
            <Fragment key={lineNum}>
              <div className={`dl ctx ${inComposerRange ? "selected" : ""} ${inCommentRange ? "has-comment" : ""}`}>
                <button
                  type="button"
                  className={`dl-comment-btn${hasAnchored ? " has-comments" : ""}`}
                  aria-expanded={hasAnchored ? isExpanded : undefined}
                  aria-label={
                    hasAnchored
                      ? t("desktop.review.toggle_comments", { count: anchored.length })
                      : t("desktop.review.add_comment_line", { line: lineNum })
                  }
                  title={
                    hasAnchored
                      ? t("desktop.review.toggle_comments", { count: anchored.length })
                      : t("desktop.review.add_comment")
                  }
                  onClick={(e) => (hasAnchored ? toggleExpanded(lineNum) : openComposer(lineNum, e.shiftKey))}
                >
                  <Icon path={hasAnchored ? mdiCommentTextOutline : mdiPlus} size="sm" />
                  {anchored.length > 1 && <span className="dl-comment-count">{anchored.length}</span>}
                </button>
                <span className="dl-ln selectable" onClick={(e) => openComposer(lineNum, e.shiftKey)}>
                  {lineNum}
                </span>
                <span className="dl-code">{line || " "}</span>
              </div>

              {hasAnchored && isExpanded && (
                <InlineCommentThread
                  items={anchored.map(({ item, idx: cIdx }) => ({
                    key: cIdx,
                    startLine: item.start_line ?? lineNum,
                    endLine: item.end_line ?? item.start_line ?? lineNum,
                    comment: item.comment,
                  }))}
                  onReply={() => openComposer(lineNum)}
                  onCollapse={() => toggleExpanded(lineNum)}
                  onEdit={(item, nextText) =>
                    setComments((cur) => cur.map((c, i) => (i === item.key ? { ...c, comment: nextText } : c)))
                  }
                  onRemove={(item) => setComments((cur) => cur.filter((_, i) => i !== item.key))}
                />
              )}

              {isComposingHere && composerRange && (
                <div className="diff-comment-box">
                  <div className="diff-comment-head">
                    <Icon path={mdiCommentPlusOutline} size="sm" />
                    <code className="mono">{formatLineRange(composerRange.start, composerRange.end)}</code>
                  </div>
                  <textarea
                    className="input diff-comment-input"
                    rows={2}
                    autoFocus
                    value={note}
                    aria-label={t("desktop.review.add_comment")}
                    placeholder={t("desktop.review.placeholder")}
                    onChange={(e) => setNote(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === "Escape") {
                        e.preventDefault();
                        setComposerRange(null);
                        setNote("");
                      } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                        e.preventDefault();
                        addComment();
                      }
                    }}
                  />
                  <div className="diff-comment-actions">
                    <Button small onClick={() => setComposerRange(null)}>
                      {t("desktop.cancel")}
                    </Button>
                    <Button small variant="filled" disabled={!note.trim()} onClick={addComment}>
                      {t("desktop.review.submit")}
                    </Button>
                  </div>
                </div>
              )}
            </Fragment>
          );
        })}
      </pre>

      {comments.length > 0 ? (
        <div className="row wrap plan-review-footer" style={{ gap: 8 }}>
          <span className="t-label muted spacer">{tn("desktop.review.plan_comments_count", comments.length)}</span>
          <Button variant="filled" onClick={() => sendStructured("revise")}>
            {t("desktop.review.plan_revise")}
          </Button>
          <Button variant="tonal" onClick={() => sendStructured("keep")}>
            {t("desktop.review.plan_keep_comments")}
          </Button>
        </div>
      ) : (
        <div className="row wrap answer-options">
          <Button variant="filled" onClick={() => onAnswer(review.executeOption)}>
            {review.executeOption}
          </Button>
          <Button variant="tonal" onClick={() => onAnswer(review.executeEditsOption)}>
            {review.executeEditsOption}
          </Button>
          <Button variant="tonal" onClick={() => onAnswer(review.keepOption)}>
            {review.keepOption}
          </Button>
        </div>
      )}
    </div>
  );
}
