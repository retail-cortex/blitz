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

// Proves REV-01 and REV-04: SpecsPane SpecCommentsPanel surfaces resolved and
// unresolved comments, supports adding requirement-anchored blocking comments,
// resolving/reopening, and attaching comments via review_comment.

import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { SpecRequirement, SpecReviewComment } from "../gen/blitz/v1/workspace_pb";
import type { SpecCommentDraft, SpecCommentSubmit } from "./SpecComments";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let createRoot: typeof import("react-dom/client").createRoot;
let SpecCommentsPanel: typeof import("./SpecComments").SpecCommentsPanel;
let commentCountsByRequirement: typeof import("./SpecComments").commentCountsByRequirement;
let filterSpecComments: typeof import("./SpecComments").filterSpecComments;

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "HTMLTextAreaElement", "HTMLInputElement", "HTMLSelectElement", "Text", "DocumentFragment", "Event", "KeyboardEvent", "MouseEvent", "FocusEvent", "CustomEvent", "getComputedStyle"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ createRoot } = await import("react-dom/client"));
  ({ SpecCommentsPanel, commentCountsByRequirement, filterSpecComments } = await import("./SpecComments"));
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

function makeComment(overrides: Partial<SpecReviewComment>): SpecReviewComment {
  return {
    $typeName: "blitz.v1.SpecReviewComment",
    id: "rev-1",
    spec: "010-inline-review-comments.md",
    requirementId: "REV-01",
    startLine: 19,
    endLine: 19,
    snippet: "VisualEditor inline comments",
    body: "Clarify line range behavior",
    author: "alice",
    blocking: false,
    resolved: false,
    resolution: "",
    resolvedBy: "",
    ...overrides,
  };
}

function makeRequirement(id: string, line: number, text: string): SpecRequirement {
  return {
    $typeName: "blitz.v1.SpecRequirement",
    spec: "010-inline-review-comments.md",
    id,
    text,
    line,
    change: "",
    state: "traced",
    judged: false,
    reason: "",
    stale: false,
    evidence: [],
  };
}

describe("SpecComments helpers & panel (REV-01, REV-04)", () => {
  it("counts unresolved/blocking comments per requirement and sorts blocking first", () => {
    const list = [
      makeComment({ id: "c-resolved", requirementId: "REV-01", resolved: true, blocking: true }),
      makeComment({ id: "c-open", requirementId: "REV-01", resolved: false, blocking: false }),
      makeComment({ id: "c-block", requirementId: "REV-01", resolved: false, blocking: true }),
      makeComment({ id: "c-other", requirementId: "REV-04", resolved: false, blocking: false }),
    ];
    const counts = commentCountsByRequirement(list);
    expect(counts.get("REV-01")).toEqual({ open: 2, blocking: 1 });
    expect(counts.get("REV-04")).toEqual({ open: 1, blocking: 0 });

    expect(filterSpecComments(list, "all").map((c) => c.id)).toEqual(["c-block", "c-open", "c-other", "c-resolved"]);
    expect(filterSpecComments(list, "open").map((c) => c.id)).toEqual(["c-block", "c-open", "c-other"]);
    expect(filterSpecComments(list, "resolved").map((c) => c.id)).toEqual(["c-resolved"]);
  });

  it("renders unresolved and resolved comments, resolves/reopens, adds a comment, and attaches review_comment to chat", () => {
    const comments = [
      makeComment({ id: "rev-block", requirementId: "REV-04", blocking: true, body: "Must block verify" }),
      makeComment({ id: "rev-done", requirementId: "REV-01", resolved: true, resolvedBy: "bob", resolution: "Fixed", body: "Old nit" }),
    ];
    const reqs = [makeRequirement("REV-01", 19, "VisualEditor"), makeRequirement("REV-04", 22, "Verify diagnostics")];
    const added: SpecCommentSubmit[] = [];
    const resolvedCalls: Array<{ id: string; resolved: boolean; resolution: string }> = [];
    let draft: SpecCommentDraft | null = { requirementId: "REV-04", startLine: 22, endLine: 22, snippet: "REV-04: Verify diagnostics" };

    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    const renderPanel = () =>
      act(() =>
        root!.render(
          <SpecCommentsPanel
            workspace="/w"
            specPath=".agents/specs/010-inline-review-comments.md"
            requirements={reqs}
            comments={comments}
            draft={draft}
            onDraft={(d) => {
              draft = d;
              renderPanel();
            }}
            onAdd={(c) => {
              added.push(c);
            }}
            onResolve={(id, res, note) => {
              resolvedCalls.push({ id, resolved: res, resolution: note });
            }}
          />,
        ),
      );
    renderPanel();

    expect(host.textContent).toContain("Must block verify");
    expect(host.textContent).toContain("Blocking");
    expect(host.textContent).toContain("Old nit");
    expect(host.textContent).toContain("Resolved");
    expect(host.textContent).toContain("bob · Fixed");

    // Submit a new blocking comment from the open draft form.
    const textarea = host.querySelector<HTMLTextAreaElement>("textarea")!;
    const checkbox = host.querySelector<HTMLInputElement>('input[type="checkbox"]')!;
    act(() => {
      const setter = Object.getOwnPropertyDescriptor(win.HTMLTextAreaElement.prototype, "value")?.set;
      setter?.call(textarea, "Add CLI error check");
      textarea.dispatchEvent(new Event("input", { bubbles: true }));
      checkbox.click();
    });
    const submitBtn = Array.from(host.querySelectorAll<HTMLButtonElement>(".spec-comment-form button")).find((b) => b.textContent?.includes("Add comment"))!;
    act(() => submitBtn.click());
    expect(added).toHaveLength(1);
    expect(added[0]).toMatchObject({ requirementId: "REV-04", startLine: 22, body: "Add CLI error check", blocking: true });

    // Reopen resolved comment.
    const reopenBtn = Array.from(host.querySelectorAll<HTMLButtonElement>("button")).find((b) => b.textContent?.includes("Reopen"))!;
    act(() => reopenBtn.click());
    expect(resolvedCalls).toContainEqual({ id: "rev-done", resolved: false, resolution: "" });

    // Send unresolved comment to chat as review_comment block.
    const webEvents: CustomEvent[] = [];
    const onWeb = (e: Event) => webEvents.push(e as CustomEvent);
    window.addEventListener("blitz:add-web", onWeb);
    try {
      const chatBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Comment in chat"]')!;
      act(() => chatBtn.click());
      expect(webEvents).toHaveLength(1);
      expect(webEvents[0].detail.block).toMatchObject({
        kind: "review_comment",
        url: ".agents/specs/010-inline-review-comments.md:19-19",
      });
      expect(webEvents[0].detail.block.text).toContain("Must block verify");
    } finally {
      window.removeEventListener("blitz:add-web", onWeb);
    }
  });
});
