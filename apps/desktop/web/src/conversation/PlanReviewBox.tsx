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

// Implements: REV-02 — Visual | Source inline Markdown editing and anchored
// inline review comments on /plan review cards, encoding structured JSON
// PlanReviewResponse alongside execute/keep/revise actions so the agent
// executes inline edits or revises the plan before CarryOutPrompt execution.

import { create } from "@bufbuild/protobuf";
import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { mdiCommentPlusOutline, mdiCommentTextOutline, mdiRestore } from "@mdi/js";
import { Button, Icon } from "@blitz/webui";
import { compactQuote, formatLineRange } from "../attachments";
import type { VisualReviewComment } from "../files/visual/reviewComment";
import type { Question } from "../gen/blitz/v1/turn_pb";
import { SpecReviewCommentSchema, type SpecReviewComment } from "../gen/blitz/v1/workspace_pb";
import { t, tn } from "../i18n";
import { InlineCommentThread } from "../InlineCommentThread";
import { MarkdownField, type MarkdownView } from "../studio/MarkdownField";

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
  plan?: string;
}

/** Extracted plan Markdown and action labels from an exit_plan_mode prompt. */
export interface ParsedPlanReview {
  planText: string;
  executeOption: string;
  executeEditsOption: string;
  keepOption: string;
}

interface StoredPlanComment extends PlanInlineComment {
  id: string;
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

function countNewlines(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    if (s.charCodeAt(i) === 10) n++;
  }
  return n;
}

/** Maps a character selection range inside text to 1-based inclusive start and end line numbers. */
export function selectionLineRange(text: string, selectionStart: number, selectionEnd: number): { start: number; end: number } {
  const totalLines = Math.max(1, countNewlines(text) + 1);
  const startOffset = Math.max(0, Math.min(selectionStart, text.length));
  const endOffset = Math.max(startOffset, Math.min(selectionEnd, text.length));
  const start = Math.min(totalLines, countNewlines(text.slice(0, startOffset)) + 1);
  const adjustedEnd = endOffset > startOffset && text.charCodeAt(endOffset - 1) === 10 ? endOffset - 1 : endOffset;
  const end = Math.max(start, Math.min(totalLines, countNewlines(text.slice(0, adjustedEnd)) + 1));
  return { start, end };
}

function snippetForRange(text: string, range: { start: number; end: number }): string {
  const lines = text.split("\n");
  return lines.slice(Math.max(0, range.start - 1), Math.max(range.start, range.end)).join("\n");
}

function toPayloadComments(list: readonly StoredPlanComment[]): PlanInlineComment[] {
  return list.map(({ start_line, end_line, snippet, comment }) => ({
    ...(start_line !== undefined ? { start_line } : {}),
    ...(end_line !== undefined ? { end_line } : {}),
    ...(snippet !== undefined ? { snippet } : {}),
    comment,
  }));
}

/** Props for PlanReviewBox. */
export interface PlanReviewBoxProps {
  review: ParsedPlanReview;
  feedback: string;
  onAnswer: (answer: string) => void;
  /** Workspace directory for relative links and images in Visual mode. */
  dir?: string;
  /** Initial Visual | Source view (defaults to "visual"). */
  defaultView?: MarkdownView;
  /**
   * Registers a callback invoked when the enclosing QuestionCard feedback form
   * is submitted; returns true when PlanReviewBox handled submission with
   * pending inline edits or comments.
   */
  submitFeedbackRef?: RefObject<((feedback: string) => boolean) | null>;
}

/**
 * Renders a /plan proposal with Blitz's Visual | Source Markdown editor so
 * users can read wrapped Markdown, edit the plan inline, attach/reply/remove
 * inline comments in either view, and send structured execute/keep/revise
 * payloads back to exit_plan_mode (Implements: REV-02).
 */
export function PlanReviewBox({
  review,
  feedback,
  onAnswer,
  dir = "",
  defaultView = "visual",
  submitFeedbackRef,
}: PlanReviewBoxProps) {
  const [planDraft, setPlanDraft] = useState(review.planText);
  const [view, setView] = useState<MarkdownView>(defaultView);
  const [composerRange, setComposerRange] = useState<{ start: number; end: number } | null>(null);
  const [note, setNote] = useState("");
  const [comments, setComments] = useState<StoredPlanComment[]>([]);
  const [collapsedAnchors, setCollapsedAnchors] = useState<Set<number>>(() => new Set());
  const sourceRef = useRef<HTMLTextAreaElement | null>(null);
  const visualCommentRef = useRef<(() => void) | null>(null);
  const nextId = useRef(1);
  const prevPlan = useRef(review.planText);

  useEffect(() => {
    if (prevPlan.current !== review.planText) {
      prevPlan.current = review.planText;
      setPlanDraft(review.planText);
      setComments([]);
      setComposerRange(null);
      setNote("");
      setCollapsedAnchors(new Set());
    }
  }, [review.planText]);

  const isEdited = planDraft.trim() !== review.planText.trim();

  const visualComments: SpecReviewComment[] = useMemo(
    () =>
      comments.map((c) =>
        create(SpecReviewCommentSchema, {
          id: c.id,
          startLine: c.start_line ?? 1,
          endLine: c.end_line ?? c.start_line ?? 1,
          snippet: c.snippet ?? "",
          body: c.comment,
        }),
      ),
    [comments],
  );

  const sourceCommentGroups = useMemo(() => {
    const byAnchor = new Map<number, StoredPlanComment[]>();
    for (const c of comments) {
      const anchor = c.end_line ?? c.start_line ?? 1;
      const list = byAnchor.get(anchor) ?? [];
      list.push(c);
      byAnchor.set(anchor, list);
    }
    return [...byAnchor.entries()].sort(([a], [b]) => a - b);
  }, [comments]);

  const appendComment = (item: PlanInlineComment) => {
    const id = `plan-c-${nextId.current++}`;
    const anchor = item.end_line ?? item.start_line ?? 1;
    setComments((cur) => [...cur, { ...item, id }]);
    setCollapsedAnchors((cur) => {
      if (!cur.has(anchor)) return cur;
      const next = new Set(cur);
      next.delete(anchor);
      return next;
    });
  };

  const handleVisualComment = (c: VisualReviewComment) => {
    appendComment({
      start_line: c.startLine,
      end_line: c.endLine,
      snippet: c.snippet,
      comment: c.comment,
    });
  };

  const removeComment = (id: string) => {
    setComments((cur) => cur.filter((c) => c.id !== id));
  };

  const openSourceComposer = () => {
    const el = sourceRef.current;
    const selStart = el?.selectionStart ?? 0;
    const selEnd = el?.selectionEnd ?? selStart;
    setComposerRange(selectionLineRange(planDraft, selStart, selEnd));
    setNote("");
  };

  const addSourceComment = () => {
    const trimmed = note.trim();
    if (!composerRange || !trimmed) return;
    const { start, end } = composerRange;
    appendComment({
      start_line: start,
      end_line: end,
      snippet: snippetForRange(planDraft, composerRange),
      comment: trimmed,
    });
    setComposerRange(null);
    setNote("");
  };

  const toggleAnchor = (anchor: number) => {
    setCollapsedAnchors((cur) => {
      const next = new Set(cur);
      if (next.has(anchor)) next.delete(anchor);
      else next.add(anchor);
      return next;
    });
  };

  const sendStructured = (action: "revise" | "keep", feedbackOverride?: string) => {
    const trimmedFeedback = (feedbackOverride ?? feedback).trim();
    const payloadComments = toPayloadComments(comments);
    onAnswer(
      encodePlanReview({
        action,
        ...(trimmedFeedback ? { feedback: trimmedFeedback } : {}),
        ...(payloadComments.length > 0 ? { comments: payloadComments } : {}),
        ...(isEdited ? { plan: planDraft } : {}),
      }),
    );
  };

  const sendOption = (action: "execute" | "execute_edits" | "keep", plainOption: string) => {
    if (isEdited) {
      onAnswer(encodePlanReview({ action, plan: planDraft }));
      return;
    }
    onAnswer(plainOption);
  };

  useEffect(() => {
    if (!submitFeedbackRef) return;
    submitFeedbackRef.current = (submittedFeedback: string) => {
      if (comments.length === 0 && !isEdited) return false;
      sendStructured("revise", submittedFeedback);
      return true;
    };
    return () => {
      submitFeedbackRef.current = null;
    };
  });

  const composerSnippet = composerRange ? snippetForRange(planDraft, composerRange).trim() : "";

  return (
    <div className="stack plan-review-box" style={{ gap: 8 }}>
      <MarkdownField
        label={t("plan.review.title")}
        value={planDraft}
        onValue={setPlanDraft}
        dir={dir}
        path="plan.md"
        workspace=""
        height={320}
        rows={12}
        view={view}
        onViewChange={(next) => {
          setView(next);
          if (next === "visual") setComposerRange(null);
        }}
        textareaRef={sourceRef}
        textareaClassName="plan-review-source"
        visualFallback={<pre className="plan-review-fallback">{planDraft}</pre>}
        onComment={handleVisualComment}
        comments={visualComments}
        onDeleteComment={removeComment}
        commentTriggerRef={visualCommentRef}
        headerTools={
          isEdited ? (
            <>
              <span className="chip static plan-review-edited">{t("desktop.review.plan_edited")}</span>
              <Button small icon={mdiRestore} onClick={() => setPlanDraft(review.planText)}>
                {t("desktop.review.plan_reset")}
              </Button>
            </>
          ) : undefined
        }
        tools={
          <Button
            small
            icon={mdiCommentPlusOutline}
            onMouseDown={(e) => {
              if (view === "visual") e.preventDefault();
            }}
            onClick={() => (view === "visual" ? visualCommentRef.current?.() : openSourceComposer())}
          >
            {t("desktop.review.plan_comment_selection")}
          </Button>
        }
      />

      {view === "source" && composerRange && (
        <div className="diff-comment-box">
          <div className="diff-comment-head">
            <Icon path={mdiCommentPlusOutline} size="sm" />
            <code className="mono">{formatLineRange(composerRange.start, composerRange.end)}</code>
          </div>
          {composerSnippet && <p className="t-body-sm muted ellipsis">{compactQuote(composerSnippet, 96)}</p>}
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
                addSourceComment();
              }
            }}
          />
          <div className="diff-comment-actions">
            <Button small onClick={() => setComposerRange(null)}>
              {t("desktop.cancel")}
            </Button>
            <Button small variant="filled" disabled={!note.trim()} onClick={addSourceComment}>
              {t("desktop.review.submit")}
            </Button>
          </div>
        </div>
      )}

      {view === "source" && sourceCommentGroups.length > 0 && (
        <div className="plan-review-comments">
          {sourceCommentGroups.map(([anchor, group]) => {
            const collapsed = collapsedAnchors.has(anchor);
            const first = group[0];
            if (collapsed) {
              return (
                <button
                  key={anchor}
                  type="button"
                  className="plan-review-collapsed-thread"
                  aria-expanded={false}
                  aria-label={t("desktop.review.toggle_comments", { count: group.length })}
                  onClick={() => toggleAnchor(anchor)}
                >
                  <Icon path={mdiCommentTextOutline} size="sm" />
                  <code className="mono">{formatLineRange(first.start_line ?? anchor, first.end_line ?? anchor)}</code>
                  <span>{tn("desktop.review.plan_comments_count", group.length)}</span>
                </button>
              );
            }
            return (
              <InlineCommentThread
                key={anchor}
                items={group.map((item) => ({
                  key: item.id,
                  startLine: item.start_line ?? anchor,
                  endLine: item.end_line ?? item.start_line ?? anchor,
                  comment: item.comment,
                }))}
                onReply={() => {
                  setComposerRange({ start: first.start_line ?? anchor, end: anchor });
                  setNote("");
                }}
                onCollapse={() => toggleAnchor(anchor)}
                onEdit={(item, nextText) =>
                  setComments((cur) => cur.map((c) => (c.id === item.key ? { ...c, comment: nextText } : c)))
                }
                onRemove={(item) => removeComment(String(item.key))}
              />
            );
          })}
        </div>
      )}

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
          <Button variant="filled" onClick={() => sendOption("execute", review.executeOption)}>
            {review.executeOption}
          </Button>
          <Button variant="tonal" onClick={() => sendOption("execute_edits", review.executeEditsOption)}>
            {review.executeEditsOption}
          </Button>
          <Button variant="tonal" onClick={() => sendOption("keep", review.keepOption)}>
            {review.keepOption}
          </Button>
        </div>
      )}
    </div>
  );
}
