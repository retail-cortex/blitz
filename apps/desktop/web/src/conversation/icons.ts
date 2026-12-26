/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import {
  mdiClipboardCheckOutline,
  mdiCommentTextOutline,
  mdiConsole,
  mdiConsoleLine,
  mdiCrosshairsGps,
  mdiDatabaseOutline,
  mdiFileDocumentOutline,
  mdiFileEditOutline,
  mdiFileExcelBoxOutline,
  mdiFileMusicOutline,
  mdiFilePdfBox,
  mdiFilePowerpointBoxOutline,
  mdiFileVideoOutline,
  mdiFileWordBoxOutline,
  mdiFormatListChecks,
  mdiFormatQuoteClose,
  mdiHelpCircleOutline,
  mdiImageOutline,
  mdiMagnify,
  mdiNoteTextOutline,
  mdiRecordCircleOutline,
  mdiRobotOutline,
  mdiSourcePull,
  mdiTableSearch,
  mdiVolumeHigh,
  mdiWeb,
  mdiWrenchOutline,
} from "@mdi/js";

/** A web or context chip's icon: PR, issue, citation, review comment, picked element, scratch, console, database, query, or web page (Implements: DESK-08, DSK-116, DESK-03, DSK-120, DESK-09, DSK-122, DESK-11, DSK-125, SCR-12). */
export const webIcon = (kind: string) =>
  kind === "scratch" || kind === "global_scratch"
    ? mdiNoteTextOutline
    : kind === "pull_request"
      ? mdiSourcePull
      : kind === "issue"
        ? mdiRecordCircleOutline
        : kind === "citation"
          ? mdiFormatQuoteClose
          : kind === "review_comment"
            ? mdiCommentTextOutline
            : kind === "web_element"
              ? mdiCrosshairsGps
              : kind === "console"
                ? mdiConsoleLine
                : kind === "database"
                  ? mdiDatabaseOutline
                  : kind === "data_query"
                    ? mdiTableSearch
                    : mdiWeb;

/** An attachment's icon by its kind. */
export function kindIcon(kind: string): string {
  return { document: mdiFilePdfBox, text: mdiFileDocumentOutline, audio: mdiFileMusicOutline, video: mdiFileVideoOutline }[kind] ?? mdiImageOutline;
}

/** A sent attachment's kind, by its name (a sent prompt keeps only names). */
export function kindOfName(name: string): string {
  if (/\.pdf$/i.test(name)) return "document";
  if (/\.(mp3|wav|aac|flac|ogg|oga|opus|m4a|weba)$/i.test(name)) return "audio";
  if (/\.(mp4|m4v|mov|mpe?g|webm|avi|wmv|flv|3gp)$/i.test(name)) return "video";
  if (/\.(png|jpe?g|gif|webp|bmp|heic|heif)$/i.test(name)) return "image";
  return "text";
}

/** Icon for a tool call row based on the tool's name. */
export function toolIcon(name: string): string {
  if (name === "export_pdf") return mdiFilePdfBox;
  if (name === "export_docx") return mdiFileWordBoxOutline;
  if (name === "export_xlsx") return mdiFileExcelBoxOutline;
  if (name === "export_pptx" || name === "export_html_slides") return mdiFilePowerpointBoxOutline;
  if (name === "inspect_table") return mdiTableSearch;
  if (name === "generate_audio") return mdiVolumeHigh;
  if (name === "generate_image") return mdiImageOutline;
  if (name === "view_media") return mdiFileVideoOutline;
  if (/^(read_file|list_files|view_image|view_document)$/.test(name)) return mdiFileDocumentOutline;
  if (/^(glob|grep|list_or_search_skills)$/.test(name)) return mdiMagnify;
  if (/(create|replace|delete|edit|patch|notebook)/.test(name)) return mdiFileEditOutline;
  if (/shell|process/.test(name)) return mdiConsole;
  if (/^web_/.test(name)) return mdiWeb;
  if (/agent/.test(name)) return mdiRobotOutline;
  if (name === "todo") return mdiFormatListChecks;
  if (name === "ask_user_question") return mdiHelpCircleOutline;
  if (/plan_mode/.test(name)) return mdiClipboardCheckOutline;
  return mdiWrenchOutline;
}
