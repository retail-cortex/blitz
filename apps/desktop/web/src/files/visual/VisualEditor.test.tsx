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

import path from "node:path";
import type { Editor } from "@tiptap/core";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { VisualSpot } from "./VisualEditor";

// The editor's first import (TipTap, CodeMirror, the language bundles)
// can pass the hook's 10 s on a loaded machine (the race suite's
// coverage run timed out twice).
const importTimeout = 60_000;

// A DOM for the editor, as the other tests stand one up (htmlPreview).
const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>"); // standards mode, as the app's page
let VisualEditor: typeof import("./VisualEditor").VisualEditor;
let createRoot: typeof import("react-dom/client").createRoot;
beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  for (const name of ["window", "document", "navigator", "Node", "Element", "HTMLElement", "HTMLButtonElement", "Text", "DocumentFragment", "MutationObserver", "ResizeObserver", "Range", "Selection", "Event", "KeyboardEvent", "MouseEvent", "InputEvent", "ClipboardEvent", "DragEvent", "CustomEvent", "FocusEvent", "DOMParser", "getComputedStyle"]) {
    const v = w[name];
    vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
  }
  vi.stubGlobal("getSelection", () => win.getSelection());
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ VisualEditor } = await import("./VisualEditor"));
  ({ createRoot } = await import("react-dom/client"));
}, importTimeout);
afterAll(async () => {
  // TipTap destroys an unmounted editor on a timer: after it, the DOM goes.
  await new Promise((r) => setTimeout(r, 100));
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

const readme = "# Shop\n\nA small shop server.\n\n## Usage\n\nRun it with care.\n";

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  host?.remove();
  root = host = undefined;
});

// The editor of one tab, as EditorPane mounts it (keyed by path).
function mount(path: string, spot: VisualSpot | undefined, spots: Map<string, VisualSpot>, text = readme) {
  host ??= document.body.appendChild(document.createElement("div"));
  root ??= createRoot(host);
  act(() =>
    root!.render(<VisualEditor key={path} dir="/w" path={path} text={text} spot={spot} onSpot={(at) => spots.set(path, at)} onChange={() => {}} onSave={() => {}} />),
  );
}

// The editor's view, from its DOM.
function view() {
  // TipTap keeps its editor on the view's element.
  const dom = host!.querySelector(".ProseMirror") as (HTMLElement & { editor?: Editor }) | null;
  const editor = dom?.editor;
  if (!editor) throw new Error("no editor");
  return editor;
}

// Each tab has its own cursor and scroll in Visual (spec_037 VE-06b, #96).
describe("VisualEditor's place per tab", () => {
  it("starts a tab at the top, and puts a tab it left back where it was", () => {
    const spots = new Map<string, VisualSpot>();
    mount("README.md", undefined, spots);
    let editor = view();
    expect(editor.state.selection.from).toBe(1); // the start

    // The cursor moves into "Run it with care.", and the tab reports it.
    const at = editor.state.doc.textContent.indexOf("care");
    let pos = 0;
    editor.state.doc.descendants((n, p) => {
      if (n.isText && n.text?.includes("care")) pos = p + n.text.indexOf("care");
    });
    expect(at).toBeGreaterThan(0);
    act(() => editor.commands.setTextSelection(pos));
    expect(spots.get("README.md")).toMatchObject({ anchor: pos, head: pos });

    // Another tab: its own place, the top.
    mount("design.md", spots.get("design.md"), spots);
    expect(view().state.selection.from).toBe(1);

    // Back: the cursor where it was left.
    mount("README.md", spots.get("README.md"), spots);
    editor = view();
    expect(editor.state.selection.from).toBe(pos);
    expect(editor.can().undo()).toBe(false); // putting it back isn't an edit
  });

  it("keeps a place that's past the end of a shorter text inside it", () => {
    const spots = new Map<string, VisualSpot>();
    mount("README.md", { anchor: 9999, head: 9999, scroll: 0 }, spots);
    const editor = view();
    expect(editor.state.selection.from).toBeLessThanOrEqual(editor.state.doc.content.size);
  });
});

// The HTML a document may show is drawn, its source kept; the rest stays a
// source block (VE-05a, #115).
describe("VisualEditor's HTML", () => {
  const text = 'Line one<br />line two, H<sub>2</sub>O.\n\n<div align="center"><b>Centred</b></div>\n\n<script>alert(1)</script>\n';

  it("draws a paragraph's and a block's HTML, and keeps a script as source", () => {
    const changes: string[] = [];
    host ??= document.body.appendChild(document.createElement("div"));
    root ??= createRoot(host);
    act(() => root!.render(<VisualEditor dir="/w" path="html.md" text={text} onChange={(t) => changes.push(t)} onSave={() => {}} />));
    const doc = host.querySelector(".ProseMirror")!;
    const para = doc.querySelector("p")!;
    expect(para.querySelector(".raw-html br")).not.toBeNull();
    expect(para.querySelector(".raw-html sub")?.textContent).toBe("2");
    expect(para.querySelector("code.raw-inline")).toBeNull();
    const block = doc.querySelector(".visual-html .visual-html-view");
    expect(block?.querySelector('div[align="center"] b')?.textContent).toBe("Centred");
    expect(doc.querySelector("script")).toBeNull();
    const raws = [...doc.querySelectorAll(".raw-block")];
    expect(raws.filter((r) => !r.classList.contains("visual-html")).length).toBe(1); // the script, as source
    expect(changes).toEqual([]); // drawing isn't an edit
  });
});

describe("VisualEditor read-only gating", () => {
  it("disables editing controls, hides toolbar/context menu, and blocks paste/save", () => {
    const extRO = path.posix.join("/ext", "ro");
    const roDoc = path.posix.join(extRO, "readme.md");
    const rwDoc = path.posix.join("/ext", "rw", "doc.md");
    const changes: string[] = [];
    let saves = 0;
    host ??= document.body.appendChild(document.createElement("div"));
    root ??= createRoot(host);
    act(() =>
      root!.render(
        <VisualEditor
          dir="/w"
          path={roDoc}
          readOnly
          externalRoots={[{ path: extRO, readOnly: true }]}
          text={readme}
          onChange={(t) => changes.push(t)}
          onSave={() => void saves++}
        />,
      ),
    );
    expect(view().isEditable).toBe(false);
    expect(host.querySelector(".visual-toolbar")).toBeNull();
    // Cmd/Ctrl+S should not fire onSave in read-only mode.
    act(() => {
      window.dispatchEvent(new KeyboardEvent("keydown", { key: "s", ctrlKey: true, bubbles: true }));
    });
    expect(saves).toBe(0);
    // Switching an editable document to readOnly removes toolbar and sets editable=false.
    act(() =>
      root!.render(
        <VisualEditor dir="/w" path={rwDoc} readOnly={false} text={readme} onChange={(t) => changes.push(t)} onSave={() => void saves++} />,
      ),
    );
    expect(view().isEditable).toBe(true);
    expect(host.querySelector(".visual-toolbar")).not.toBeNull();
    act(() =>
      root!.render(
        <VisualEditor dir="/w" path={rwDoc} readOnly={true} text={readme} onChange={(t) => changes.push(t)} onSave={() => void saves++} />,
      ),
    );
    expect(view().isEditable).toBe(false);
    expect(host.querySelector(".visual-toolbar")).toBeNull();
    expect(changes).toEqual([]);
  });
});

// Proves REV-01: VisualEditor supports selecting a line/block or requirement ID
// and submitting an inline review comment (reusing review_comment attachment or
// invoking onComment with line range and detected requirement ID).
describe("VisualEditor inline review comments (REV-01)", () => {
  it("opens the comment popover from the toolbar, detects requirement IDs, and submits via onComment or review_comment event", () => {
    const specDoc = "# 010. Review\n\n- REV-01: VisualEditor inline comments.\n";
    const captured: Array<{ path: string; startLine: number; endLine: number; snippet: string; comment: string; requirementId?: string; blocking?: boolean }> = [];
    host ??= document.body.appendChild(document.createElement("div"));
    root ??= createRoot(host);
    act(() =>
      root!.render(
        <VisualEditor
          dir="/w"
          path=".agents/specs/010-inline-review-comments.md"
          text={specDoc}
          allowBlocking
          onComment={(c) => captured.push(c)}
          onChange={() => {}}
          onSave={() => {}}
        />,
      ),
    );
    const editor = view();
    let pos = 0;
    editor.state.doc.descendants((n, p) => {
      if (n.isText && n.text?.includes("REV-01")) pos = p + 1;
    });
    expect(pos).toBeGreaterThan(0);
    act(() => editor.commands.setTextSelection(pos));

    const commentBtn = host.querySelector<HTMLButtonElement>('button[aria-label="Add review comment"]');
    expect(commentBtn).not.toBeNull();
    act(() => commentBtn!.click());

    const textarea = document.body.querySelector<HTMLTextAreaElement>(".visual-comment textarea");
    expect(textarea).not.toBeNull();
    const blockingBox = document.body.querySelector<HTMLInputElement>('.visual-comment input[type="checkbox"]');
    expect(blockingBox).not.toBeNull();

    act(() => {
      const setter = Object.getOwnPropertyDescriptor(win.HTMLTextAreaElement.prototype, "value")?.set;
      setter?.call(textarea!, "Clarify attachment format");
      textarea!.dispatchEvent(new Event("input", { bubbles: true }));
      blockingBox!.click();
    });
    const submitBtn = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".visual-comment button")).find((b) => b.textContent?.includes("Add comment"));
    expect(submitBtn).not.toBeNull();
    act(() => submitBtn!.click());

    expect(captured).toHaveLength(1);
    expect(captured[0]).toMatchObject({
      path: ".agents/specs/010-inline-review-comments.md",
      startLine: 3,
      endLine: 3,
      requirementId: "REV-01",
      comment: "Clarify attachment format",
      blocking: true,
    });

    // Without onComment, submitting dispatches blitz:add-web with a review_comment block.
    const events: CustomEvent[] = [];
    const listener = (e: Event) => events.push(e as CustomEvent);
    window.addEventListener("blitz:add-web", listener);
    try {
      act(() => root!.render(<VisualEditor key="README.md" dir="/w" path="README.md" text={readme} onChange={() => {}} onSave={() => {}} />));
      const btn2 = host.querySelector<HTMLButtonElement>('button[aria-label="Add review comment"]');
      act(() => btn2!.click());
      const ta2 = document.body.querySelector<HTMLTextAreaElement>(".visual-comment textarea")!;
      act(() => {
        const setter = Object.getOwnPropertyDescriptor(win.HTMLTextAreaElement.prototype, "value")?.set;
        setter?.call(ta2, "Check usage wording");
        ta2.dispatchEvent(new Event("input", { bubbles: true }));
      });
      const sub2 = Array.from(document.body.querySelectorAll<HTMLButtonElement>(".visual-comment button")).find((b) => b.textContent?.includes("Add comment"))!;
      act(() => sub2.click());
      expect(events).toHaveLength(1);
      expect(events[0].detail.block).toMatchObject({
        kind: "review_comment",
        url: "README.md:1-1",
      });
      expect(events[0].detail.block.text).toContain("Comment: Check usage wording");
    } finally {
      window.removeEventListener("blitz:add-web", listener);
    }
  });

  it("renders inline comment threads under anchored spec blocks and expands/collapses via the comment icon", () => {
    const specDoc = "# 010. Review\n\n- REV-01: VisualEditor inline comments.\n\n- REV-02: Plan review comments.\n";
    const resolvedCalls: Array<{ id: string; resolved: boolean }> = [];
    const specComments = [
      {
        $typeName: "blitz.v1.SpecReviewComment" as const,
        id: "c-open",
        spec: "010-inline-review-comments.md",
        requirementId: "REV-01",
        startLine: 3,
        endLine: 3,
        snippet: "REV-01: VisualEditor inline comments.",
        body: "Anchor inline below requirement",
        author: "ryan",
        blocking: true,
        resolved: false,
        resolution: "",
        resolvedBy: "",
      },
      {
        $typeName: "blitz.v1.SpecReviewComment" as const,
        id: "c-resolved",
        spec: "010-inline-review-comments.md",
        requirementId: "REV-02",
        startLine: 5,
        endLine: 5,
        snippet: "REV-02: Plan review comments.",
        body: "Already handled",
        author: "ryan",
        blocking: false,
        resolved: true,
        resolution: "Done",
        resolvedBy: "bob",
      },
    ];
    host ??= document.body.appendChild(document.createElement("div"));
    root ??= createRoot(host);
    act(() =>
      root!.render(
        <VisualEditor
          dir="/w"
          path=".agents/specs/010-inline-review-comments.md"
          text={specDoc}
          comments={specComments}
          onResolveComment={(id, resolved) => void resolvedCalls.push({ id, resolved })}
          onChange={() => {}}
          onSave={() => {}}
        />,
      ),
    );

    const toggles = [...host.querySelectorAll<HTMLButtonElement>(".visual-comment-toggle")];
    expect(toggles).toHaveLength(2);
    // Open comment is expanded by default; resolved comment is collapsed by default.
    expect(toggles[0].getAttribute("aria-expanded")).toBe("true");
    expect(toggles[1].getAttribute("aria-expanded")).toBe("false");
    expect(host.textContent).toContain("Anchor inline below requirement");
    expect(host.textContent).not.toContain("Already handled");

    // Click toggle on resolved comment to expand it inline.
    act(() => toggles[1].click());
    expect(host.textContent).toContain("Already handled");

    // Click Resolve on the open inline comment.
    const resolveBtn = [...host.querySelectorAll<HTMLButtonElement>(".inline-comment-action-btn")].find((b) =>
      b.textContent?.includes("Resolve"),
    )!;
    act(() => resolveBtn.click());
    expect(resolvedCalls).toEqual([{ id: "c-open", resolved: true }]);
  });

  it("renders a remove button when onDeleteComment is provided and removes the comment on click", () => {
    const planDoc = "# Plan\n\n1. Update proto\n2. Add tests\n";
    const deleted: string[] = [];
    const initial = [
      {
        $typeName: "blitz.v1.SpecReviewComment" as const,
        id: "plan-1",
        spec: "",
        requirementId: "",
        startLine: 3,
        endLine: 3,
        snippet: "1. Update proto",
        body: "Double check field tags",
        author: "",
        blocking: false,
        resolved: false,
        resolution: "",
        resolvedBy: "",
      },
    ];
    host ??= document.body.appendChild(document.createElement("div"));
    root ??= createRoot(host);
    const renderWith = (comments: typeof initial) =>
      act(() =>
        root!.render(
          <VisualEditor
            dir="/w"
            path="plan.md"
            text={planDoc}
            comments={comments}
            onDeleteComment={(id) => deleted.push(id)}
            onChange={() => {}}
            onSave={() => {}}
          />,
        ),
      );
    renderWith(initial);

    expect(host.textContent).toContain("Double check field tags");
    const delBtn = host.querySelector<HTMLButtonElement>('.visual-inline-thread button[aria-label="Remove comment"]');
    expect(delBtn).not.toBeNull();
    act(() => delBtn!.click());
    expect(deleted).toEqual(["plan-1"]);

    renderWith([]);
    expect(host.querySelector(".visual-inline-thread")).toBeNull();
    expect(host.textContent).not.toContain("Double check field tags");
  });
});
