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

// Proves REV-02: /plan review UI parses exit_plan_mode prompts, lets users
// attach line-anchored inline comments, and sends structured JSON payloads
// alongside keep/revise actions before CarryOutPrompt execution.

import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let PlanReviewBox: typeof import("./PlanReviewBox").PlanReviewBox;
let extractPlanReview: typeof import("./PlanReviewBox").extractPlanReview;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "HTMLTextAreaElement", "HTMLInputElement", "Text", "DocumentFragment", "Event", "KeyboardEvent", "MouseEvent", "FocusEvent", "getComputedStyle"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ PlanReviewBox, extractPlanReview } = await import("./PlanReviewBox"));
}, 60_000);

afterAll(() => {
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

  it("collects line-anchored inline comments and emits structured revise/keep JSON", () => {
    const answers: string[] = [];
    const review = {
      planText: "1. Update proto\n2. Add tests",
      executeOption: "Yes, carry it out",
      executeEditsOption: "Yes, and accept its file edits without asking",
      keepOption: "No, keep planning",
    };

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    act(() => root!.render(<PlanReviewBox review={review} feedback="Keep diffs small" onAnswer={(a) => answers.push(a)} />));

    const line2Btn = host.querySelector<HTMLButtonElement>('button[aria-label="Comment on line 2"]')!;
    act(() => line2Btn.click());

    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(win.HTMLTextAreaElement.prototype, "value")?.set;
      setter?.call(textarea, "Include race detector");
      textarea.dispatchEvent(new Event("input", { bubbles: true }));
    });
    const addBtn = Array.from(host.querySelectorAll<HTMLButtonElement>(".diff-comment-box button")).find((b) => b.textContent?.includes("Add comment"))!;
    act(() => addBtn.click());

    // Raw execute button should be replaced by Revise/Keep with comments actions,
    // and the comment renders inline beneath line 2 (not in a separate bottom list).
    expect(host.textContent).not.toContain("Yes, carry it out");
    const inlineThread = host.querySelector(".plan-review-lines .inline-comment-thread");
    expect(inlineThread).not.toBeNull();
    expect(inlineThread!.textContent).toContain("Include race detector");
    expect(host.querySelector(".plan-review-comments")).toBeNull();

    // Gutter button switched from "+" to expandable/collapsible comment icon.
    const toggleBtn = host.querySelector<HTMLButtonElement>('button.dl-comment-btn.has-comments')!;
    expect(toggleBtn).not.toBeNull();
    expect(toggleBtn.getAttribute("aria-expanded")).toBe("true");
    act(() => toggleBtn.click());
    expect(toggleBtn.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector(".plan-review-lines .inline-comment-thread")).toBeNull();
    act(() => toggleBtn.click());
    expect(toggleBtn.getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector(".plan-review-lines .inline-comment-thread")).not.toBeNull();

    const reviseBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Revise with comments"))!;
    act(() => reviseBtn.click());

    expect(answers).toHaveLength(1);
    expect(JSON.parse(answers[0])).toEqual({
      action: "revise",
      feedback: "Keep diffs small",
      comments: [{ start_line: 2, end_line: 2, snippet: "2. Add tests", comment: "Include race detector" }],
    });

    const keepBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Keep planning with comments"))!;
    act(() => keepBtn.click());
    expect(JSON.parse(answers[1])).toEqual({
      action: "keep",
      feedback: "Keep diffs small",
      comments: [{ start_line: 2, end_line: 2, snippet: "2. Add tests", comment: "Include race detector" }],
    });
  });
});
