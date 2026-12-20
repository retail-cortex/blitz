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

// Proves REV-02: /plan review UI parses exit_plan_mode prompts, provides
// Visual | Source inline Markdown editing with wrapping, lets users attach,
// edit, reply to, and remove inline comments in both views, and sends
// structured JSON payloads (including inline edits) back to exit_plan_mode.

import { create } from "@bufbuild/protobuf";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { QuestionSchema } from "../gen/blitz/v1/turn_pb";
import { t } from "../i18n";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let PlanReviewBox: typeof import("./PlanReviewBox").PlanReviewBox;
let extractPlanReview: typeof import("./PlanReviewBox").extractPlanReview;
let selectionLineRange: typeof import("./PlanReviewBox").selectionLineRange;
let QuestionCard: typeof import("./ApprovalCards").QuestionCard;

const reviewFixture = {
  planText: "1. Update proto\n2. Add tests",
  executeOption: "Yes, carry it out",
  executeEditsOption: "Yes, and accept its file edits without asking",
  keepOption: "No, keep planning",
};

function setNativeValue(el: HTMLTextAreaElement | HTMLInputElement, value: string) {
  const proto = el instanceof win.HTMLTextAreaElement ? win.HTMLTextAreaElement.prototype : win.HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
  setter?.call(el, value);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

function findButton(container: ParentNode, text: string): HTMLButtonElement | undefined {
  return Array.from(container.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes(text));
}

async function waitForSelector<T extends Element>(container: ParentNode, selector: string, timeoutMs = 15_000): Promise<T> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const found = container.querySelector<T>(selector);
    if (found) return found;
    await act(async () => {
      await new Promise((r) => setTimeout(r, 20));
    });
  }
  throw new Error(`Timed out waiting for selector: ${selector}`);
}

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of [
    "window",
    "document",
    "navigator",
    "Node",
    "Element",
    "HTMLElement",
    "HTMLButtonElement",
    "HTMLTextAreaElement",
    "HTMLInputElement",
    "Text",
    "DocumentFragment",
    "MutationObserver",
    "ResizeObserver",
    "Range",
    "Selection",
    "Event",
    "KeyboardEvent",
    "MouseEvent",
    "InputEvent",
    "ClipboardEvent",
    "DragEvent",
    "CustomEvent",
    "FocusEvent",
    "DOMParser",
    "getComputedStyle",
  ]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("getSelection", () => win.getSelection());
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ PlanReviewBox, extractPlanReview, selectionLineRange } = await import("./PlanReviewBox"));
  ({ QuestionCard } = await import("./ApprovalCards"));
}, 60_000);

afterAll(async () => {
  await new Promise((r) => setTimeout(r, 100));
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = undefined;
});

describe("PlanReviewBox (REV-02)", () => {
  it("extracts plan text only from exit_plan_mode questions", () => {
    const q = {
      question: `${t("plan.review.title")}\n\n1. Update proto\n2. Add tests\n\n${t("plan.review.ask")}`,
      options: [t("plan.review.execute"), t("plan.review.execute_edits"), t("plan.review.keep")],
      multiSelect: false,
      secret: false,
    };
    expect(extractPlanReview(q)).toEqual({
      planText: "1. Update proto\n2. Add tests",
      executeOption: q.options[0],
      executeEditsOption: q.options[1],
      keepOption: q.options[2],
    });
    expect(extractPlanReview({ question: "Pick a DB?", options: ["PG", "SQLite"], multiSelect: false, secret: false })).toBeNull();
  });

  it.each([
    { name: "cursor at start", start: 0, end: 0, want: { start: 1, end: 1 } },
    { name: "cursor on line 2", start: 16, end: 16, want: { start: 2, end: 2 } },
    { name: "full line 1 with trailing newline", start: 0, end: 16, want: { start: 1, end: 1 } },
    { name: "selection spanning lines 1-2", start: 3, end: 22, want: { start: 1, end: 2 } },
  ])("maps textarea selection to 1-based line range ($name)", ({ start, end, want }) => {
    expect(selectionLineRange("1. Update proto\n2. Add tests", start, end)).toEqual(want);
  });

  it("toggles between Visual and wrapped Source views, shows Edited/Reset, and emits edited plan on approval", async () => {
    const answers: string[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<PlanReviewBox review={reviewFixture} feedback="" dir="/w" onAnswer={(a) => answers.push(a)} />));

    // Defaults to Visual mode and resolves the lazy TipTap editor.
    await waitForSelector(host, ".ProseMirror");
    expect(host.querySelector(".plan-review-edited")).toBeNull();

    // Approving an unedited plan sends the plain option string for backwards compatibility.
    act(() => findButton(host!, reviewFixture.executeOption)!.click());
    expect(answers).toEqual([reviewFixture.executeOption]);

    // Switch to Source mode.
    act(() => findButton(host!, t("desktop.files.source"))!.click());
    const sourceTa = host.querySelector<HTMLTextAreaElement>("textarea.plan-review-source");
    expect(sourceTa).not.toBeNull();
    expect(sourceTa!.value).toBe(reviewFixture.planText);

    // Edit the plan inline -> Edited badge and Reset button appear.
    const editedPlan = "1. Update proto\n2. Add race-checked tests\n3. Run preflight";
    act(() => setNativeValue(sourceTa!, editedPlan));
    expect(host.querySelector(".plan-review-edited")?.textContent).toBe(t("desktop.review.plan_edited"));
    const resetBtn = findButton(host!, t("desktop.review.plan_reset"));
    expect(resetBtn).not.toBeNull();

    // Clicking Reset restores the original plan and clears Edited state.
    act(() => resetBtn!.click());
    expect(sourceTa!.value).toBe(reviewFixture.planText);
    expect(host.querySelector(".plan-review-edited")).toBeNull();

    // Re-edit and approve with both execute and execute_edits actions.
    act(() => setNativeValue(sourceTa!, editedPlan));
    act(() => findButton(host!, reviewFixture.executeOption)!.click());
    act(() => findButton(host!, reviewFixture.executeEditsOption)!.click());

    expect(JSON.parse(answers[1])).toEqual({ action: "execute", plan: editedPlan });
    expect(JSON.parse(answers[2])).toEqual({ action: "execute_edits", plan: editedPlan });

    // Toggle back to Visual mode cleanly.
    act(() => findButton(host!, t("desktop.files.visual"))!.click());
    const prose = await waitForSelector(host, ".ProseMirror");
    expect(prose.textContent).toContain("Add race-checked tests");
  }, 30_000);

  it("supports adding, collapsing, editing, replying to, and removing inline comments in Source mode alongside plan edits", () => {
    const answers: string[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() =>
      root!.render(
        <PlanReviewBox review={reviewFixture} feedback="Keep diffs small" defaultView="source" onAnswer={(a) => answers.push(a)} />,
      ),
    );

    const sourceTa = host.querySelector<HTMLTextAreaElement>("textarea.plan-review-source")!;
    const editedPlan = "1. Update proto\n2. Add unit tests";
    act(() => setNativeValue(sourceTa, editedPlan));

    // Anchor selection to line 2 ("2. Add unit tests").
    const line2Start = editedPlan.indexOf("2.");
    sourceTa.selectionStart = line2Start;
    sourceTa.selectionEnd = editedPlan.length;

    act(() => findButton(host!, t("desktop.review.plan_comment_selection"))!.click());
    const commentBox = host.querySelector(".diff-comment-box")!;
    expect(commentBox).not.toBeNull();
    const noteTa = commentBox.querySelector<HTMLTextAreaElement>("textarea")!;
    act(() => setNativeValue(noteTa, "Include race detector"));
    act(() => findButton(commentBox, t("desktop.review.submit"))!.click());

    // Execute buttons are replaced by Revise/Keep with comments; thread renders below editor.
    expect(host.textContent).not.toContain(reviewFixture.executeOption);
    expect(host.querySelector(".plan-review-comments .inline-comment-thread")?.textContent).toContain("Include race detector");

    // Collapse and re-expand the thread.
    const collapseBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Collapse comments"]')!;
    act(() => collapseBtn.click());
    expect(host.querySelector(".plan-review-comments .inline-comment-thread")).toBeNull();
    const expandBtn = host.querySelector<HTMLButtonElement>(".plan-review-collapsed-thread")!;
    expect(expandBtn.getAttribute("aria-expanded")).toBe("false");
    act(() => expandBtn.click());
    expect(host.querySelector(".plan-review-comments .inline-comment-thread")).not.toBeNull();

    // Edit the comment inline.
    const editBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Edit comment"]')!;
    act(() => editBtn.click());
    const editTa = host.querySelector<HTMLTextAreaElement>('textarea[aria-label="Edit comment"]')!;
    act(() => setNativeValue(editTa, "Include -race coverage"));
    act(() => findButton(host!, t("desktop.review.save_comment"))!.click());
    expect(host.querySelector(".plan-review-comments .inline-comment-thread")?.textContent).toContain("Include -race coverage");

    // Add a reply to the same line, then remove the original comment.
    const replyBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Add reply"]')!;
    act(() => replyBtn.click());
    const replyBox = host.querySelector(".diff-comment-box")!;
    act(() => setNativeValue(replyBox.querySelector<HTMLTextAreaElement>("textarea")!, "Also verify edge cases"));
    act(() => findButton(replyBox, t("desktop.review.submit"))!.click());
    expect(host.querySelectorAll(".plan-review-comments .inline-comment-entry")).toHaveLength(2);

    const removeBtns = host.querySelectorAll<HTMLButtonElement>('button[aria-label="Remove comment"]');
    act(() => removeBtns[0].click());
    expect(host.querySelectorAll(".plan-review-comments .inline-comment-entry")).toHaveLength(1);

    // Emit structured revise and keep payloads including both remaining comment and edited plan.
    act(() => findButton(host!, t("desktop.review.plan_revise"))!.click());
    act(() => findButton(host!, t("desktop.review.plan_keep_comments"))!.click());

    expect(JSON.parse(answers[0])).toEqual({
      action: "revise",
      feedback: "Keep diffs small",
      comments: [{ start_line: 2, end_line: 2, snippet: "2. Add unit tests", comment: "Also verify edge cases" }],
      plan: editedPlan,
    });
    expect(JSON.parse(answers[1])).toEqual({
      action: "keep",
      feedback: "Keep diffs small",
      comments: [{ start_line: 2, end_line: 2, snippet: "2. Add unit tests", comment: "Also verify edge cases" }],
      plan: editedPlan,
    });
  });

  it("supports adding, viewing, replying to, and deleting inline comments in Visual mode", async () => {
    const answers: string[] = [];
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<PlanReviewBox review={reviewFixture} feedback="" dir="/w" onAnswer={(a) => answers.push(a)} />));

    await waitForSelector(host, ".ProseMirror");

    // Add an inline comment directly from the visible "Comment on selection" button in Visual mode.
    const visualCommentBtn = findButton(host!, t("desktop.review.plan_comment_selection"))!;
    expect(visualCommentBtn).not.toBeUndefined();
    act(() => visualCommentBtn.click());

    const popoverTa = document.body.querySelector<HTMLTextAreaElement>(".visual-comment textarea")!;
    act(() => setNativeValue(popoverTa, "Check backwards compatibility"));
    act(() => findButton(document.body.querySelector(".visual-comment")!, t("desktop.review.submit"))!.click());

    const visualThread = await waitForSelector(host, ".visual-inline-thread");
    expect(visualThread.textContent).toContain("Check backwards compatibility");
    expect(host.textContent).not.toContain(reviewFixture.executeOption);

    // Reply inside the Visual inline thread.
    const replyBtn = visualThread.querySelector<HTMLButtonElement>('button[aria-label="Add reply"]')!;
    act(() => replyBtn.click());
    const replyTa = document.body.querySelector<HTMLTextAreaElement>(".visual-comment textarea")!;
    act(() => setNativeValue(replyTa, "Add migration note"));
    act(() => findButton(document.body.querySelector(".visual-comment")!, t("desktop.review.submit"))!.click());

    expect(host.querySelectorAll(".visual-inline-thread .inline-comment-entry")).toHaveLength(2);

    // Delete the first comment via VisualEditor's onDeleteComment button.
    const delBtns = host.querySelectorAll<HTMLButtonElement>('.visual-inline-thread button[aria-label="Remove comment"]');
    expect(delBtns).toHaveLength(2);
    act(() => delBtns[0].click());
    expect(host.querySelectorAll(".visual-inline-thread .inline-comment-entry")).toHaveLength(1);
    expect(host.textContent).not.toContain("Check backwards compatibility");
    expect(host.textContent).toContain("Add migration note");

    // Revise with remaining comment.
    act(() => findButton(host!, t("desktop.review.plan_revise"))!.click());
    expect(JSON.parse(answers[0])).toEqual({
      action: "revise",
      comments: [
        expect.objectContaining({
          start_line: 2,
          end_line: 2,
          snippet: "Add tests",
          comment: "Add migration note",
        }),
      ],
    });
  }, 30_000);

  it("preserves pending inline edits and comments when submitting QuestionCard's feedback form", () => {
    const answers: string[] = [];
    const q = create(QuestionSchema, {
      question: `${t("plan.review.title")}\n\n${reviewFixture.planText}\n\n${t("plan.review.ask")}`,
      options: [reviewFixture.executeOption, reviewFixture.executeEditsOption, reviewFixture.keepOption],
      multiSelect: false,
      secret: false,
    });

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<QuestionCard q={q} dir="/w" onAnswer={(a) => answers.push(a)} />));

    // Submitting feedback with no edits or comments sends plain text as before.
    const feedbackInput = host.querySelector<HTMLInputElement>("form input.input")!;
    const form = host.querySelector<HTMLFormElement>("form")!;
    act(() => setNativeValue(feedbackInput, "Plain feedback"));
    act(() => form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })));
    expect(answers[0]).toBe("Plain feedback");

    // Switch to Source, edit the plan, and attach an inline comment.
    act(() => findButton(host!, t("desktop.files.source"))!.click());
    const sourceTa = host.querySelector<HTMLTextAreaElement>("textarea.plan-review-source")!;
    const editedPlan = "1. Update proto v2\n2. Add tests";
    act(() => setNativeValue(sourceTa, editedPlan));

    // Submit bottom feedback form with edited plan (and no comments yet).
    act(() => setNativeValue(feedbackInput, "Build on my edit"));
    act(() => form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })));
    expect(JSON.parse(answers[1])).toEqual({
      action: "revise",
      feedback: "Build on my edit",
      plan: editedPlan,
    });

    // Attach an inline comment and submit bottom feedback form again.
    sourceTa.selectionStart = 0;
    sourceTa.selectionEnd = 18;
    act(() => findButton(host!, t("desktop.review.plan_comment_selection"))!.click());
    const commentBox = host.querySelector(".diff-comment-box")!;
    act(() => setNativeValue(commentBox.querySelector<HTMLTextAreaElement>("textarea")!, "Keep wire format stable"));
    act(() => findButton(commentBox, t("desktop.review.submit"))!.click());

    act(() => setNativeValue(feedbackInput, "Please address comment and edit"));
    act(() => form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true })));
    expect(JSON.parse(answers[2])).toEqual({
      action: "revise",
      feedback: "Please address comment and edit",
      comments: [{ start_line: 1, end_line: 1, snippet: "1. Update proto v2", comment: "Keep wire format stable" }],
      plan: editedPlan,
    });
  });
});
