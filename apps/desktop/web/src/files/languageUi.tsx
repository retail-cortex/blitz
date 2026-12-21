/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */


// The language extension's Markdown (hover, completion documentation),
// rendered with the chat's renderer into an element of its own.
import { createRoot } from "react-dom/client";
import { Markdown } from "../Markdown";

/** text rendered as Markdown into a new element, and how to let it go. */
export function renderMarkdown(text: string): { dom: HTMLElement; destroy: () => void } {
  const dom = document.createElement("div");
  dom.className = "cm-lsp-markdown";
  const root = createRoot(dom);
  root.render(<Markdown text={text} />);
  return { dom, destroy: () => queueMicrotask(() => root.unmount()) };
}
