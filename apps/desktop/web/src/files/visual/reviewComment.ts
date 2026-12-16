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

// Implements: REV-01 — selection-to-line-range and requirement ID mapping for
// inline review comments in VisualEditor.tsx.

import type { Editor } from "@tiptap/core";
import type { Parsed } from "./markdown";
import { sourceAttr } from "./schema";

/** Payload produced when a user submits an inline review comment from VisualEditor. */
export interface VisualReviewComment {
  path: string;
  startLine: number;
  endLine: number;
  snippet: string;
  comment: string;
  requirementId?: string;
  blocking?: boolean;
}

/** Resolved anchor for an inline review comment inside VisualEditor. */
export interface VisualSelectionTarget {
  startLine: number;
  endLine: number;
  snippet: string;
  requirementId: string;
  from: number;
}

// Prefixes that look like requirement IDs (UTF-8, ISO-8601, RFC-9110) but aren't.
const nonRequirementPrefixes = new Set(["UTF", "ISO", "RFC", "SHA", "MD", "AES", "RSA", "HTTP", "TLS", "SSL", "CVE", "ECMA", "IEEE", "PEP"]);

const requirementIdPattern = /\b([A-Z][A-Z0-9]*(?:-[A-Z0-9]+)*-\d{2,4}[a-z]?)\b/g;

/** Extracts the first spec requirement ID (e.g. "REV-01") from text, or "". */
export function extractRequirementId(text: string): string {
  for (const m of text.matchAll(requirementIdPattern)) {
    const id = m[1];
    const prefix = id.split("-", 1)[0];
    if (!nonRequirementPrefixes.has(prefix)) return id;
  }
  return "";
}

function countNewlines(s: string): number {
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    if (s.charCodeAt(i) === 10) n++;
  }
  return n;
}

/**
 * Finds the 1-based start and end line numbers for snippet inside fullText,
 * optionally starting the search at offset.
 */
export function lineRangeForSnippet(fullText: string, snippet: string, searchFrom = 0): { startLine: number; endLine: number } {
  const needle = snippet.trim();
  if (!needle) {
    const line = countNewlines(fullText.slice(0, Math.max(0, searchFrom))) + 1;
    return { startLine: line, endLine: line };
  }
  const idx = fullText.indexOf(needle, Math.max(0, searchFrom));
  if (idx >= 0) {
    const startLine = countNewlines(fullText.slice(0, idx)) + 1;
    const endLine = startLine + countNewlines(needle);
    return { startLine, endLine };
  }
  // Try matching the first non-empty line of the snippet (handles markdown formatting differences).
  const firstLine = needle.split("\n").map((l) => l.trim()).find(Boolean) ?? "";
  if (firstLine) {
    const lineIdx = fullText.indexOf(firstLine, Math.max(0, searchFrom));
    if (lineIdx >= 0) {
      const startLine = countNewlines(fullText.slice(0, lineIdx)) + 1;
      const endLine = startLine + countNewlines(needle);
      return { startLine, endLine };
    }
  }
  const fallback = countNewlines(fullText.slice(0, Math.max(0, searchFrom))) + 1;
  return { startLine: fallback, endLine: fallback + countNewlines(needle) };
}

/**
 * Maps the current TipTap selection or enclosing block to a 1-based source
 * line range, snippet, and detected spec requirement ID (Implements: REV-01).
 */
export function selectionTargetAt(editor: Editor, text: string, parsed: Parsed | null): VisualSelectionTarget {
  const { selection, doc } = editor.state;
  const { from, to } = selection;
  const snippet = (selection.empty ? selection.$from.parent.textContent : doc.textBetween(from, to, "\n", "\n")).trim();

  // Walk top-level blocks in parsed.sources to locate the block's character offset in text.
  let blockStartLine = 1;
  let blockEndLine = 1;
  let matchedBlock = false;
  if (parsed && selection.$from.depth >= 1) {
    const fromTopIdx = selection.$from.index(0);
    const toTopIdx = selection.$to.depth >= 1 ? selection.$to.index(0) : fromTopIdx;
    let line = 1;
    let blockSource = "";
    doc.forEach((child, _offset, index) => {
      const id = child.attrs[sourceAttr] as string | null;
      const src = id ? parsed.sources.get(id) : undefined;
      if (src) line += countNewlines(src.before);
      const childStart = line;
      const span = src ? countNewlines(src.source) : countNewlines(child.textContent);
      const childEnd = childStart + span;
      if (index === fromTopIdx) {
        blockStartLine = childStart;
        blockEndLine = childEnd;
        blockSource = src?.source ?? "";
        matchedBlock = true;
      }
      if (index === toTopIdx && matchedBlock) {
        blockEndLine = Math.max(blockEndLine, childEnd);
      }
      line = childEnd;
    });

    // Refine inside a multi-line block (such as a requirements list) when snippet matches a sub-range.
    if (matchedBlock && blockSource && snippet) {
      const sub = lineRangeForSnippet(blockSource, snippet, 0);
      if (blockSource.includes(snippet) || blockSource.includes(snippet.split("\n")[0]?.trim() ?? "")) {
        return {
          startLine: blockStartLine + sub.startLine - 1,
          endLine: blockStartLine + sub.endLine - 1,
          snippet,
          requirementId: extractRequirementId(snippet),
          from,
        };
      }
    }
  }

  if (matchedBlock && from === to) {
    return {
      startLine: blockStartLine,
      endLine: blockEndLine,
      snippet,
      requirementId: extractRequirementId(snippet),
      from,
    };
  }

  const range = lineRangeForSnippet(text, snippet);
  return {
    startLine: range.startLine,
    endLine: range.endLine,
    snippet,
    requirementId: extractRequirementId(snippet),
    from,
  };
}
