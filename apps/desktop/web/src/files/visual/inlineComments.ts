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

// Implements: REV-01, REV-04 — Antigravity-style inline review comment
// decorations inside VisualEditor using ProseMirror Decorations (purely visual
// overlays that leave Markdown serialization untouched).

import type { Node as PMNode } from "@tiptap/pm/model";
import { Plugin, PluginKey } from "@tiptap/pm/state";
import { Decoration, DecorationSet } from "@tiptap/pm/view";
import { mdiChevronUp, mdiCommentPlusOutline, mdiCommentTextOutline, mdiMessageArrowRightOutline, mdiRestore, mdiCheckCircleOutline, mdiTrashCanOutline } from "@mdi/js";
import { compactQuote, formatLineRange } from "../../attachments";
import type { SpecReviewComment } from "../../gen/blitz/v1/workspace_pb";
import { t } from "../../i18n";
import type { Parsed } from "./markdown";
import { sourceAttr } from "./schema";

/** ProseMirror plugin key for inline review comment decorations. */
export const inlineCommentsKey = new PluginKey("visualInlineComments");

/** Mutable state read by the ProseMirror inline-comments decoration plugin. */
export interface InlineCommentsState {
  comments: readonly SpecReviewComment[];
  parsed: Parsed | null;
  expanded: ReadonlyMap<string, boolean>;
  onToggle: (anchorKey: string, currentlyExpanded: boolean) => void;
  onResolve?: (id: string, resolved: boolean, resolution: string) => Promise<void> | void;
  onAttach?: (comment: SpecReviewComment) => void;
  onReply?: (pos: number, anchorLine: number, requirementId: string, snippet: string) => void;
  onDelete?: (id: string) => void;
}

function countNewlines(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    if (s.charCodeAt(i) === 10) n++;
  }
  return n;
}

function svgIcon(pathData: string): SVGSVGElement {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("width", "15");
  svg.setAttribute("height", "15");
  svg.setAttribute("aria-hidden", "true");
  const p = document.createElementNS(ns, "path");
  p.setAttribute("fill", "currentColor");
  p.setAttribute("d", pathData);
  svg.appendChild(p);
  return svg;
}

interface BlockSpan {
  pos: number;
  node: PMNode;
  startLine: number;
  endLine: number;
  text: string;
}

function collectBlockSpans(doc: PMNode, parsed: Parsed | null): BlockSpan[] {
  const blocks: BlockSpan[] = [];
  let line = 1;
  doc.forEach((child, offset) => {
    const id = child.attrs[sourceAttr] as string | null;
    const src = id && parsed ? parsed.sources.get(id) : undefined;
    if (src) line += countNewlines(src.before);
    const startLine = line;
    const span = src ? countNewlines(src.source) : countNewlines(child.textContent);
    const endLine = startLine + span;

    // For lists (e.g. spec requirements `- REQ-01: ...`), anchor per list item
    // so each requirement gets its own inline comment icon and card.
    const isList = child.type.name === "bulletList" || child.type.name === "orderedList" || child.type.name === "taskList";
    if (isList && child.childCount > 1) {
      let itemLine = startLine;
      child.forEach((item, relOffset) => {
        const itemText = item.textContent;
        const itemPos = offset + 1 + relOffset;
        let itemStart = itemLine;
        let itemEnd = itemLine;
        if (src?.source) {
          const firstLine = itemText.trim().split("\n")[0]?.trim() ?? "";
          if (firstLine) {
            const idx = src.source.indexOf(firstLine);
            if (idx >= 0) {
              itemStart = startLine + countNewlines(src.source.slice(0, idx));
              itemEnd = itemStart + countNewlines(itemText);
            }
          }
        }
        blocks.push({ pos: itemPos, node: item, startLine: itemStart, endLine: itemEnd, text: itemText });
        itemLine = itemEnd + 1;
      });
    } else {
      blocks.push({ pos: offset, node: child, startLine, endLine, text: child.textContent });
    }
    line = endLine;
  });
  return blocks;
}

function matchBlock(blocks: readonly BlockSpan[], c: SpecReviewComment): BlockSpan | null {
  if (blocks.length === 0) return null;
  if (c.startLine > 0) {
    for (const b of blocks) {
      if (c.startLine >= b.startLine && c.startLine <= b.endLine) return b;
    }
  }
  if (c.requirementId) {
    for (const b of blocks) {
      if (b.text.includes(c.requirementId)) return b;
    }
  }
  if (c.snippet) {
    const first = c.snippet.trim().split("\n")[0]?.trim() ?? "";
    if (first.length >= 6) {
      for (const b of blocks) {
        if (b.text.includes(first)) return b;
      }
    }
  }
  return null;
}

function buildToggleWidget(
  anchorKey: string,
  count: number,
  hasOpen: boolean,
  hasBlocking: boolean,
  isExpanded: boolean,
  onToggle: (anchorKey: string, cur: boolean) => void,
): HTMLElement {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.contentEditable = "false";
  btn.className = `visual-comment-toggle${hasBlocking ? " is-blocking" : hasOpen ? " is-open" : " is-resolved"}`;
  btn.setAttribute("aria-expanded", String(isExpanded));
  btn.setAttribute("aria-label", t("desktop.review.toggle_comments", { count }));
  btn.title = t("desktop.review.toggle_comments", { count });
  btn.appendChild(svgIcon(mdiCommentTextOutline));
  if (count > 1) {
    const badge = document.createElement("span");
    badge.className = "visual-comment-count";
    badge.textContent = String(count);
    btn.appendChild(badge);
  }
  btn.addEventListener("mousedown", (e) => {
    e.preventDefault();
    e.stopPropagation();
  });
  btn.addEventListener("click", (e) => {
    e.preventDefault();
    e.stopPropagation();
    onToggle(anchorKey, isExpanded);
  });
  return btn;
}

function buildCommentEntry(c: SpecReviewComment, state: InlineCommentsState): HTMLElement {
  const row = document.createElement("div");
  row.className = `inline-comment-entry${c.resolved ? " is-resolved" : ""}${c.blocking && !c.resolved ? " is-blocking" : ""}`;

  const meta = document.createElement("div");
  meta.className = "inline-comment-meta";
  if (c.blocking && !c.resolved) {
    const b = document.createElement("span");
    b.className = "inline-comment-badge is-blocking";
    b.textContent = t("desktop.review.blocking_badge");
    meta.appendChild(b);
  } else if (c.resolved) {
    const r = document.createElement("span");
    r.className = "inline-comment-badge is-resolved";
    r.textContent = t("desktop.review.resolved_badge");
    meta.appendChild(r);
  }
  if (c.author) {
    const auth = document.createElement("span");
    auth.className = "t-body-sm muted";
    auth.textContent = c.author;
    meta.appendChild(auth);
  }
  const mSpacer = document.createElement("span");
  mSpacer.className = "spacer";
  meta.appendChild(mSpacer);

  if (state.onAttach) {
    const chatBtn = document.createElement("button");
    chatBtn.type = "button";
    chatBtn.className = "inline-comment-icon-btn";
    chatBtn.title = t("desktop.review.comment_in_chat");
    chatBtn.setAttribute("aria-label", t("desktop.review.comment_in_chat"));
    chatBtn.appendChild(svgIcon(mdiMessageArrowRightOutline));
    chatBtn.addEventListener("click", (e) => {
      e.preventDefault();
      state.onAttach?.(c);
    });
    meta.appendChild(chatBtn);
  }

  if (state.onResolve) {
    const resBtn = document.createElement("button");
    resBtn.type = "button";
    resBtn.className = "inline-comment-action-btn";
    resBtn.appendChild(svgIcon(c.resolved ? mdiRestore : mdiCheckCircleOutline));
    const lbl = document.createElement("span");
    lbl.textContent = c.resolved ? t("desktop.review.reopen") : t("desktop.review.resolve");
    resBtn.appendChild(lbl);
    resBtn.addEventListener("click", (e) => {
      e.preventDefault();
      void state.onResolve?.(c.id, !c.resolved, "");
    });
    meta.appendChild(resBtn);
  }

  if (state.onDelete) {
    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "inline-comment-icon-btn";
    delBtn.title = t("desktop.review.plan_remove");
    delBtn.setAttribute("aria-label", t("desktop.review.plan_remove"));
    delBtn.appendChild(svgIcon(mdiTrashCanOutline));
    delBtn.addEventListener("click", (e) => {
      e.preventDefault();
      state.onDelete?.(c.id);
    });
    meta.appendChild(delBtn);
  }
  row.appendChild(meta);

  if (c.snippet) {
    const snip = document.createElement("div");
    snip.className = "t-body-sm muted ellipsis";
    snip.textContent = compactQuote(c.snippet, 100);
    row.appendChild(snip);
  }

  const body = document.createElement("p");
  body.className = "t-body-sm inline-comment-body";
  body.textContent = c.body;
  row.appendChild(body);

  if (c.resolved && (c.resolution || c.resolvedBy)) {
    const note = document.createElement("p");
    note.className = "t-body-sm muted";
    note.textContent = [c.resolvedBy, c.resolution].filter(Boolean).join(" · ");
    row.appendChild(note);
  }
  return row;
}

function buildThreadWidget(
  block: BlockSpan,
  anchorKey: string,
  comments: readonly SpecReviewComment[],
  state: InlineCommentsState,
): HTMLElement {
  const card = document.createElement("div");
  card.contentEditable = "false";
  card.className = "inline-comment-thread visual-inline-thread";
  const stop = (e: Event) => e.stopPropagation();
  for (const evt of ["mousedown", "click", "keydown", "keypress", "keyup"]) {
    card.addEventListener(evt, stop);
  }

  const head = document.createElement("div");
  head.className = "inline-comment-head";
  head.appendChild(svgIcon(mdiCommentTextOutline));

  const first = comments[0];
  const loc = document.createElement("code");
  loc.className = "mono";
  loc.textContent = [
    first.requirementId,
    first.startLine > 0 ? formatLineRange(first.startLine, first.endLine || first.startLine) : formatLineRange(block.startLine, block.endLine),
  ]
    .filter(Boolean)
    .join(" · ");
  head.appendChild(loc);

  const spacer = document.createElement("span");
  spacer.className = "spacer";
  head.appendChild(spacer);

  if (state.onReply) {
    const replyBtn = document.createElement("button");
    replyBtn.type = "button";
    replyBtn.className = "inline-comment-icon-btn";
    replyBtn.title = t("desktop.review.reply_comment");
    replyBtn.setAttribute("aria-label", t("desktop.review.reply_comment"));
    replyBtn.appendChild(svgIcon(mdiCommentPlusOutline));
    replyBtn.addEventListener("click", (e) => {
      e.preventDefault();
      state.onReply?.(block.pos + 1, block.startLine, first.requirementId || "", block.text);
    });
    head.appendChild(replyBtn);
  }

  const collapseBtn = document.createElement("button");
  collapseBtn.type = "button";
  collapseBtn.className = "inline-comment-icon-btn";
  collapseBtn.title = t("desktop.review.collapse_comments");
  collapseBtn.setAttribute("aria-label", t("desktop.review.collapse_comments"));
  collapseBtn.appendChild(svgIcon(mdiChevronUp));
  collapseBtn.addEventListener("click", (e) => {
    e.preventDefault();
    state.onToggle(anchorKey, true);
  });
  head.appendChild(collapseBtn);
  card.appendChild(head);

  for (const c of comments) {
    card.appendChild(buildCommentEntry(c, state));
  }
  return card;
}

/** Creates a ProseMirror plugin rendering inline spec review comments directly inside VisualEditor. */
export function inlineCommentsPlugin(stateRef: { current: InlineCommentsState }): Plugin {
  return new Plugin({
    key: inlineCommentsKey,
    props: {
      decorations(editorState) {
        const st = stateRef.current;
        if (!st.comments || st.comments.length === 0) return DecorationSet.empty;

        const blocks = collectBlockSpans(editorState.doc, st.parsed);
        const byBlock = new Map<number, { block: BlockSpan; comments: SpecReviewComment[] }>();
        for (const c of st.comments) {
          const block = matchBlock(blocks, c);
          if (!block) continue;
          const entry = byBlock.get(block.pos) ?? { block, comments: [] };
          entry.comments.push(c);
          byBlock.set(block.pos, entry);
        }
        if (byBlock.size === 0) return DecorationSet.empty;

        const decorations: Decoration[] = [];
        for (const { block, comments } of byBlock.values()) {
          const hasOpen = comments.some((c) => !c.resolved);
          const hasBlocking = comments.some((c) => !c.resolved && c.blocking);
          const anchorKey = `${block.startLine}:${comments.map((c) => c.id).join(",")}`;
          const isExpanded = st.expanded.get(anchorKey) ?? hasOpen;

          decorations.push(
            Decoration.node(block.pos, block.pos + block.node.nodeSize, {
              class: `has-inline-comment${hasBlocking ? " is-blocking" : hasOpen ? "" : " is-resolved"}`,
            }),
          );

          // For listItem / taskItem, place the toggle button inside its first child paragraph
          // and the thread card inside the listItem (after its content) for valid HTML <ul>/<li> structure.
          const isItem = block.node.type.name === "listItem" || block.node.type.name === "taskItem";
          const firstChild = isItem && block.node.childCount > 0 ? block.node.child(0) : null;
          const togglePos = firstChild
            ? Math.max(block.pos + 2, block.pos + 1 + firstChild.nodeSize - 1)
            : Math.max(block.pos + 1, block.pos + block.node.nodeSize - 1);
          const threadPos = isItem ? block.pos + block.node.nodeSize - 1 : block.pos + block.node.nodeSize;
          decorations.push(
            Decoration.widget(
              togglePos,
              () => buildToggleWidget(anchorKey, comments.length, hasOpen, hasBlocking, isExpanded, st.onToggle),
              { side: 1, key: `toggle-${anchorKey}-${comments.length}-${isExpanded}` },
            ),
          );

          if (isExpanded) {
            decorations.push(
              Decoration.widget(
                threadPos,
                () => buildThreadWidget(block, anchorKey, comments, st),
                { side: isItem ? 1 : -1, key: `thread-${anchorKey}-${comments.map((c) => `${c.id}:${c.resolved}:${c.body}`).join("|")}` },
              ),
            );
          }
        }
        return DecorationSet.create(editorState.doc, decorations);
      },
    },
  });
}
