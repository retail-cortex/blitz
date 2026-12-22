// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

// Scratch tab paths, language catalog, and drag/size constants for Scratch Pad
// & Typed Scratch Files (Implements: SCR-01, SCR-02, SCR-04, SCR-06, SCR-07, SCR-12, SCR-13).
import { ScratchScope, type ScratchRef } from "../gen/blitz/v1/scratch_pb";

/** Logical scope string used in synthetic tab paths and events. */
export type ScratchScopeKind = "workspace" | "global";

/** Parsed identity of a synthetic scratch tab path. */
export interface ParsedScratchPath {
  scope: ScratchScope;
  kind: ScratchScopeKind;
  name: string;
}

/** One language entry shown in the Scratch Type Picker (Implements: SCR-01, SCR-06). */
export interface ScratchLanguageOption {
  id: string;
  name: string;
  ext: string;
  aliases?: readonly string[];
}

/** Default soft attachment warning threshold (5 MiB, Implements: SCR-12). */
export const scratchMaxAttachBytes = 5 * 1024 * 1024;

/** Debounce delay in ms for scratch auto-save (Implements: SCR-05). */
export const scratchAutoSaveMs = 500;

/** DataTransfer MIME type for dragging a scratch row onto a workspace folder (Implements: SCR-07). */
export const scratchDragType = "application/x-blitz-scratch";

/** Active drag payload for in-window scratch-to-folder promotion (Implements: SCR-07). */
export interface ScratchDragPayload {
  scope: ScratchScope;
  workspaceId: string;
  name: string;
}

/** Shared mutable ref holding the active scratch drag payload across Explorer sections. */
export const scratchDrag: { current: ScratchDragPayload | null } = { current: null };

const workspacePrefix = "scratch:workspace:";
const globalPrefix = "scratch:global:";

/** Builds the synthetic editor tab path for a scratch file (`scratch:workspace:<name>` or `scratch:global:<name>`). */
export function scratchPath(scope: ScratchScope | ScratchScopeKind, name: string): string {
  const isGlobal = scope === ScratchScope.GLOBAL || scope === "global";
  return `${isGlobal ? globalPrefix : workspacePrefix}${name}`;
}

/** Whether a tab path refers to a workspace or global scratch file. */
export function isScratchPath(path: string): boolean {
  return path.startsWith(workspacePrefix) || path.startsWith(globalPrefix);
}

/** Parses a synthetic scratch tab path into its scope and basename, or null if not a scratch path. */
export function parseScratchPath(path: string): ParsedScratchPath | null {
  if (path.startsWith(workspacePrefix)) {
    const name = path.slice(workspacePrefix.length);
    if (!name) return null;
    return { scope: ScratchScope.WORKSPACE, kind: "workspace", name };
  }
  if (path.startsWith(globalPrefix)) {
    const name = path.slice(globalPrefix.length);
    if (!name) return null;
    return { scope: ScratchScope.GLOBAL, kind: "global", name };
  }
  return null;
}

/** Returns the display basename for a scratch path (or the original path if not a scratch path). */
export function scratchName(path: string): string {
  return parseScratchPath(path)?.name ?? path;
}

/** Converts a synthetic scratch path + active workspace directory into a ScratchRef payload. */
export function scratchRefFromPath(path: string, workspaceDir: string): Pick<ScratchRef, "scope" | "workspaceId" | "name"> | null {
  const parsed = parseScratchPath(path);
  if (!parsed) return null;
  return {
    scope: parsed.scope,
    workspaceId: parsed.scope === ScratchScope.WORKSPACE ? workspaceDir : "",
    name: parsed.name,
  };
}

/** Extracts the lowercase extension (without leading dot) from a workspace path or scratch path. */
export function extensionFromPath(path: string): string {
  const base = isScratchPath(path) ? scratchName(path) : path.slice(Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\")) + 1);
  const dot = base.lastIndexOf(".");
  if (dot <= 0 || dot === base.length - 1) return "";
  return base.slice(dot + 1).toLowerCase();
}

/** Replaces or appends a scratch file's extension while preserving its stem (Implements: SCR-06). */
export function replaceScratchExtension(name: string, ext: string): string {
  const cleanExt = ext.trim().replace(/^\.+/, "").toLowerCase();
  if (!cleanExt) return name;
  const dot = name.lastIndexOf(".");
  const stem = dot > 0 ? name.slice(0, dot) : name;
  return `${stem}.${cleanExt}`;
}

/** Supported language catalog aligned with codemirror.ts and pkg/scratch/languages.go (Implements: SCR-01, SCR-06). */
export const scratchLanguageCatalog: readonly ScratchLanguageOption[] = [
  { id: "plaintext", name: "Plain Text", ext: "txt", aliases: ["text", "plain", "log"] },
  { id: "markdown", name: "Markdown", ext: "md", aliases: ["markdown", "mdx"] },
  { id: "json", name: "JSON", ext: "json", aliases: ["jsonc", "jsonl"] },
  { id: "yaml", name: "YAML", ext: "yaml", aliases: ["yml"] },
  { id: "toml", name: "TOML", ext: "toml" },
  { id: "sql", name: "SQL", ext: "sql", aliases: ["postgres", "sqlite", "mysql"] },
  { id: "shell", name: "Shell", ext: "sh", aliases: ["bash", "zsh", "shellscript"] },
  { id: "go", name: "Go", ext: "go", aliases: ["golang"] },
  { id: "typescript", name: "TypeScript", ext: "ts", aliases: ["mts", "cts"] },
  { id: "tsx", name: "TypeScript JSX", ext: "tsx", aliases: ["react", "typescriptreact"] },
  { id: "javascript", name: "JavaScript", ext: "js", aliases: ["mjs", "cjs", "node"] },
  { id: "jsx", name: "JavaScript JSX", ext: "jsx", aliases: ["javascriptreact"] },
  { id: "python", name: "Python", ext: "py", aliases: ["pyi", "python3"] },
  { id: "rust", name: "Rust", ext: "rs" },
  { id: "html", name: "HTML", ext: "html", aliases: ["htm"] },
  { id: "css", name: "CSS", ext: "css", aliases: ["scss", "less"] },
  { id: "xml", name: "XML", ext: "xml", aliases: ["svg"] },
  { id: "http", name: "HTTP", ext: "http", aliases: ["rest"] },
  { id: "protobuf", name: "Protocol Buffers", ext: "proto", aliases: ["protobuf"] },
  { id: "graphql", name: "GraphQL", ext: "graphql", aliases: ["gql"] },
  { id: "diff", name: "Diff", ext: "diff", aliases: ["patch"] },
  { id: "csv", name: "CSV", ext: "csv", aliases: ["tsv"] },
  { id: "ruby", name: "Ruby", ext: "rb" },
  { id: "java", name: "Java", ext: "java" },
  { id: "kotlin", name: "Kotlin", ext: "kt", aliases: ["kts"] },
  { id: "c", name: "C", ext: "c", aliases: ["h"] },
  { id: "cpp", name: "C++", ext: "cpp", aliases: ["cc", "cxx", "hpp"] },
  { id: "csharp", name: "C#", ext: "cs", aliases: ["dotnet"] },
  { id: "swift", name: "Swift", ext: "swift" },
  { id: "php", name: "PHP", ext: "php" },
  { id: "lua", name: "Lua", ext: "lua" },
  { id: "r", name: "R", ext: "r", aliases: ["rmd"] },
  { id: "hcl", name: "Terraform / HCL", ext: "tf", aliases: ["hcl", "terraform"] },
  { id: "dockerfile", name: "Dockerfile", ext: "dockerfile", aliases: ["docker"] },
  { id: "makefile", name: "Makefile", ext: "mk", aliases: ["make"] },
  { id: "latex", name: "LaTeX", ext: "tex", aliases: ["latex"] },
  { id: "powershell", name: "PowerShell", ext: "ps1", aliases: ["pwsh"] },
  { id: "ini", name: "INI", ext: "ini", aliases: ["cfg", "conf"] },
  { id: "dotenv", name: "Dotenv", ext: "env", aliases: ["dotenv"] },
];

/** Maps an extension (with or without dot) to its canonical language ID, defaulting to "plaintext". */
export function languageIdForExtension(ext: string): string {
  const norm = ext.trim().replace(/^\.+/, "").toLowerCase();
  if (!norm) return "plaintext";
  const match = scratchLanguageCatalog.find((l) => l.ext === norm || l.aliases?.includes(norm));
  return match?.id ?? "plaintext";
}

/** Filters the scratch language catalog by query, prioritizing exact/prefix matches on ext or name. */
export function filterScratchLanguages(query: string, defaultExt = ""): ScratchLanguageOption[] {
  const q = query.trim().replace(/^\.+/, "").toLowerCase();
  const normDefault = defaultExt.trim().replace(/^\.+/, "").toLowerCase();
  if (!q) {
    if (!normDefault) return [...scratchLanguageCatalog];
    const idx = scratchLanguageCatalog.findIndex((l) => l.ext === normDefault || l.aliases?.includes(normDefault));
    if (idx <= 0) return [...scratchLanguageCatalog];
    return [scratchLanguageCatalog[idx], ...scratchLanguageCatalog.slice(0, idx), ...scratchLanguageCatalog.slice(idx + 1)];
  }
  const scored: { opt: ScratchLanguageOption; rank: number; idx: number }[] = [];
  scratchLanguageCatalog.forEach((opt, idx) => {
    const ext = opt.ext.toLowerCase();
    const name = opt.name.toLowerCase();
    const id = opt.id.toLowerCase();
    const aliases = opt.aliases ?? [];
    let rank = -1;
    if (ext === q || id === q || name === q) rank = 0;
    else if (ext.startsWith(q) || name.startsWith(q) || id.startsWith(q)) rank = 1;
    else if (aliases.some((a) => a === q || a.startsWith(q))) rank = 2;
    else if (name.includes(q) || ext.includes(q) || aliases.some((a) => a.includes(q))) rank = 3;
    if (rank >= 0) scored.push({ opt, rank, idx });
  });
  scored.sort((a, b) => a.rank - b.rank || a.idx - b.idx);
  return scored.map((s) => s.opt);
}
