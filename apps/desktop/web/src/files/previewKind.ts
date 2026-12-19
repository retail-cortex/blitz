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

// What the editor can show other than as text: Markdown and HTML
// rendered, images and PDFs, and sound to play.

/**
 * How a file previews: markdown, html and svg are text with a rendered view
 * beside the source; image, pdf and audio show only as a preview (audio as
 * a player); null has none.
 */
export type PreviewKind = "markdown" | "html" | "svg" | "image" | "pdf" | "docx" | "audio" | "video" | "table" | null;

/** The preview a file has, by its name. */
export function previewKind(path: string): PreviewKind {
  const ext = path.slice(path.lastIndexOf(".") + 1).toLowerCase();
  if (path.lastIndexOf(".") <= path.lastIndexOf("/")) return null;
  if (["md", "markdown", "mdx"].includes(ext)) return "markdown";
  if (["html", "htm", "xhtml"].includes(ext)) return "html";
  if (ext === "svg") return "svg";
  if (["csv", "tsv", "tab", "xlsx", "parquet", "jsonl", "ndjson"].includes(ext)) return "table";
  if (["png", "jpg", "jpeg", "gif", "webp", "bmp", "ico"].includes(ext)) return "image";
  if (ext === "pdf") return "pdf";
  if (ext === "docx") return "docx";
  if (["wav", "mp3", "m4a", "aac", "ogg", "oga", "opus", "flac", "weba"].includes(ext)) return "audio";
  if (["mp4", "m4v", "mov", "webm", "avi", "wmv", "flv", "mpeg", "mpg", "3gp"].includes(ext)) return "video";
  return null;
}

/** Whether a kind shows only as a preview (it has no text to edit). */
export const previewOnly = (k: PreviewKind, path?: string) =>
  k === "image" || k === "pdf" || k === "docx" || k === "audio" || k === "video" || (k === "table" && !!path && /\.(xlsx|parquet)$/i.test(path));

/** Whether the window's web view plays a video file (MP4, QuickTime, WebM); others open in the system's player. */
export const playsVideo = (path: string) => /\.(mp4|m4v|mov|webm)$/i.test(path);

/** How a file with a preview shows: as its text, or rendered. */
export type View = "source" | "preview";

/**
 * How a file shows when it opens: Markdown and HTML rendered, unless it opened at a
 * line (a search hit, a link to one) or is empty (a new file, to write);
 * a table as a table (at a line, that row's page); an SVG as its source;
 * images and PDFs only as previews.
 */
export function defaultView(k: PreviewKind, opened: { atLine: boolean; empty: boolean }): View {
  if (previewOnly(k)) return "preview";
  if (k === "table") return opened.empty ? "source" : "preview"; // a table opens at a line's row
  return (k === "markdown" || k === "html") && !opened.atLine && !opened.empty ? "preview" : "source";
}
