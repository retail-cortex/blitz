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

import { Fragment, useState } from "react";
import { mdiClose, mdiCommentPlusOutline, mdiPlus } from "@mdi/js";
import { Button, Icon, IconButton } from "@blitz/webui";
import { formatLineRange } from "../attachments";
import type { Question } from "../gen/blitz/v1/turn_pb";
import { t, tn } from "../i18n";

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
 * comments and sends structured keep/revise payloads back to exit_plan_mode
 * (Implements: REV-02).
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
  const [activeLine, setActiveLine] = useState<number | null>(null);
  const [note, setNote] = useState("");
  const [comments, setComments] = useState<PlanInlineComment[]>([]);

  const addComment = () => {
    const trimmed = note.trim();
    if (activeLine === null || !trimmed) return;
    const snippet = lines[activeLine - 1] ?? "";
    setComments((cur) => [...cur, { start_line: activeLine, end_line: activeLine, snippet, comment: trimmed }]);
    setActiveLine(null);
    setNote("");
  };

  const removeComment = (idx: number) => setComments((cur) => cur.filter((_, i) => i !== idx));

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
          const isOpen = activeLine === lineNum;
          const hasComment = comments.some((c) => c.start_line === lineNum);
          return (
            <Fragment key={lineNum}>
              <div className={`dl ctx ${isOpen || hasComment ? "selected" : ""}`}>
                <button
                  type="button"
                  className="dl-comment-btn"
                  aria-label={t("desktop.review.add_comment_line", { line: lineNum })}
                  title={t("desktop.review.add_comment")}
                  onClick={() => {
                    setActiveLine(lineNum);
                    setNote("");
                  }}
                >
                  <Icon path={mdiPlus} size="sm" />
                </button>
                <span className="dl-ln selectable" onClick={() => setActiveLine(lineNum)}>
                  {lineNum}
                </span>
                <span className="dl-code">{line || " "}</span>
              </div>
              {isOpen && (
                <div className="diff-comment-box">
                  <div className="diff-comment-head">
                    <Icon path={mdiCommentPlusOutline} size="sm" />
                    <code className="mono">{formatLineRange(lineNum, lineNum)}</code>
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
                        setActiveLine(null);
                        setNote("");
                      } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
                        e.preventDefault();
                        addComment();
                      }
                    }}
                  />
                  <div className="diff-comment-actions">
                    <Button small onClick={() => setActiveLine(null)}>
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

      {comments.length > 0 && (
        <div className="stack plan-review-comments" style={{ gap: 6 }}>
          <span className="t-label muted">{tn("desktop.review.plan_comments_count", comments.length)}</span>
          {comments.map((c, idx) => (
            <div key={`${c.start_line ?? 0}-${idx}`} className="row spec-comment-item" style={{ gap: 8 }}>
              {c.start_line && <code className="mono">{formatLineRange(c.start_line, c.end_line ?? c.start_line)}</code>}
              <span className="t-body-sm spacer">{c.comment}</span>
              <IconButton small icon={mdiClose} label={t("desktop.review.plan_remove")} onClick={() => removeComment(idx)} />
            </div>
          ))}
          <div className="row wrap" style={{ gap: 8 }}>
            <Button variant="filled" onClick={() => sendStructured("revise")}>
              {t("desktop.review.plan_revise")}
            </Button>
            <Button variant="tonal" onClick={() => sendStructured("keep")}>
              {t("desktop.review.plan_keep_comments")}
            </Button>
          </div>
        </div>
      )}

      {comments.length === 0 && (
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
