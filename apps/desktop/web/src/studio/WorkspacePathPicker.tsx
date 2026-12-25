/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { mdiChevronDown, mdiChevronRight, mdiFolderOutline, mdiLockOutline } from "@mdi/js";
import { Icon } from "@blitz/webui";
import { files } from "../api";
import { fileIcon } from "../files/icons";
import { emptyTree, isFolder, rows, setExpanded, sortEntries, topmost, withChildren, type Tree } from "../files/tree";
import { t } from "../i18n";

function globToPrefix(g: string): string | null {
  if (g.endsWith("/**")) return g.slice(0, -3);
  return null;
}

function isProtectedPath(path: string, denyGlobs: readonly string[]): boolean {
  const norm = path.replace(/^\/+/, "");
  if (norm === ".git" || norm.startsWith(".git/") || norm === ".blitz" || norm.startsWith(".blitz/")) return true;
  for (const g of denyGlobs) {
    const clean = g.replace(/^\/+/, "");
    if (clean === norm) return true;
    const prefix = globToPrefix(clean);
    if (prefix && (norm === prefix || norm.startsWith(prefix + "/"))) return true;
  }
  return false;
}

function isDirectlyOrAncestorSelected(path: string, folder: boolean, selected: readonly string[]): boolean {
  const asGlob = folder ? `${path}/**` : path;
  if (selected.includes(asGlob) || selected.includes(path)) return true;
  for (const s of selected) {
    const prefix = globToPrefix(s);
    if (prefix && (path === prefix || path.startsWith(prefix + "/"))) return true;
  }
  return false;
}

function hasDescendantSelected(folderPath: string, selected: readonly string[]): boolean {
  const prefix = folderPath + "/";
  return selected.some((s) => {
    const clean = globToPrefix(s) ?? s;
    return clean.startsWith(prefix);
  });
}

function normalizeAllowedPaths(paths: readonly string[]): string[] {
  const folderGlobs = paths.filter((p) => p.endsWith("/**")).map((p) => p.slice(0, -3));
  const topFolders = topmost(folderGlobs);
  const kept: string[] = topFolders.map((f) => `${f}/**`);
  for (const p of paths) {
    if (p.endsWith("/**")) continue;
    if (topFolders.some((f) => p === f || p.startsWith(f + "/"))) continue;
    if (!kept.includes(p)) kept.push(p);
  }
  return kept;
}

/**
 * Interactive checkbox tree backed by the workspace file service (files.listDir / files.findFiles)
 * for scoping SIFT code and harness allowed paths.
 */
export function WorkspacePathPicker({
  workspace,
  selected,
  denyGlobs = [],
  onChange,
}: {
  workspace: string;
  selected: string[];
  denyGlobs?: readonly string[];
  onChange: (next: string[]) => void;
}) {
  const [tree, setTree] = useState<Tree>(emptyTree);
  const [loadingRoot, setLoadingRoot] = useState(false);
  const [query, setQuery] = useState("");
  const [matches, setMatches] = useState<string[] | null>(null);

  const loadFolder = useCallback(
    async (folder: string) => {
      if (typeof files?.listDir !== "function" || !workspace) return;
      if (folder === "") setLoadingRoot(true);
      try {
        const res = await files.listDir({ workspace, path: folder, showHidden: false, limit: 200 });
        setTree((tr) => withChildren(tr, folder, sortEntries(res.entries, "folders")));
      } catch {
        // Ignore transient listing failures; manual globs remain editable.
      } finally {
        if (folder === "") setLoadingRoot(false);
      }
    },
    [workspace],
  );

  useEffect(() => {
    setTree(emptyTree);
    void loadFolder("");
  }, [loadFolder]);

  useEffect(() => {
    const q = query.trim();
    if (!q || typeof files?.findFiles !== "function" || !workspace) {
      setMatches(null);
      return;
    }
    let live = true;
    void files
      .findFiles({ workspace, query: q, folders: true, limit: 80 })
      .then((res) => {
        if (live) setMatches(res.paths);
      })
      .catch(() => {
        if (live) setMatches([]);
      });
    return () => {
      live = false;
    };
  }, [workspace, query]);

  const visibleRows = useMemo(() => rows(tree, "", 0, { sort: "folders" }), [tree]);

  const toggleExpand = (folderPath: string) => {
    const open = !tree.expanded.has(folderPath);
    setTree((tr) => setExpanded(tr, folderPath, open));
    if (open && !tree.children.has(folderPath)) void loadFolder(folderPath);
  };

  const togglePath = (path: string, folder: boolean) => {
    if (isProtectedPath(path, denyGlobs)) return;
    const token = folder ? `${path}/**` : path;
    const active = isDirectlyOrAncestorSelected(path, folder, selected);
    if (active) {
      const next = selected.filter((s) => {
        if (s === token || s === path) return false;
        if (folder && (s.startsWith(path + "/") || s === token)) return false;
        const p = globToPrefix(s);
        if (p && (path === p || path.startsWith(p + "/"))) return false;
        return true;
      });
      onChange(normalizeAllowedPaths(next));
      return;
    }
    onChange(normalizeAllowedPaths([...selected, token]));
  };

  return (
    <div className="card outlined stack sift-tree-picker" style={{ gap: 8 }}>
      <input
        className="input mono"
        aria-label={t("desktop.sift.tree_filter")}
        placeholder={t("desktop.sift.tree_filter")}
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        spellCheck={false}
      />
      <div className="sift-tree-scroll" role="tree" aria-label={t("desktop.sift.allow_paths")}>
        {matches !== null ? (
          matches.length === 0 ? (
            <p className="t-body-sm muted" style={{ margin: "4px 6px" }}>
              {t("desktop.sift.tree_empty")}
            </p>
          ) : (
            matches.map((p) => {
              const folder = p.endsWith("/");
              const clean = folder ? p.slice(0, -1) : p;
              const locked = isProtectedPath(clean, denyGlobs);
              const checked = !locked && isDirectlyOrAncestorSelected(clean, folder, selected);
              return (
                <label key={p} className={`tree-row sift-tree-row ${locked ? "is-locked" : ""}`} title={locked ? t("desktop.sift.tree_locked") : clean}>
                  <input type="checkbox" checked={checked} disabled={locked} onChange={() => togglePath(clean, folder)} />
                  <Icon path={locked ? mdiLockOutline : folder ? mdiFolderOutline : fileIcon(clean)} size="sm" className="tree-icon" />
                  <span className="tree-name mono ellipsis">{clean}</span>
                </label>
              );
            })
          )
        ) : visibleRows.length === 0 && !loadingRoot ? (
          <p className="t-body-sm muted" style={{ margin: "4px 6px" }}>
            {t("desktop.sift.tree_empty")}
          </p>
        ) : (
          visibleRows.map((r) => {
            const folder = isFolder(r.entry);
            const open = tree.expanded.has(r.entry.path);
            const locked = isProtectedPath(r.entry.path, denyGlobs);
            const checked = !locked && isDirectlyOrAncestorSelected(r.entry.path, folder, selected);
            const partial = !locked && !checked && folder && hasDescendantSelected(r.entry.path, selected);
            return (
              <div
                key={r.entry.path}
                className={`tree-row sift-tree-row ${locked ? "is-locked" : ""}`}
                style={{ paddingLeft: 6 + r.depth * 14 }}
                title={locked ? t("desktop.sift.tree_locked") : r.entry.path}
              >
                {folder ? (
                  <button type="button" className="sift-tree-chevron" aria-label={r.entry.name} onClick={() => toggleExpand(r.entry.path)}>
                    <Icon path={open ? mdiChevronDown : mdiChevronRight} size="sm" />
                  </button>
                ) : (
                  <span className="sift-tree-chevron-spacer" />
                )}
                <label className="sift-tree-check-label">
                  <input
                    type="checkbox"
                    checked={checked}
                    disabled={locked}
                    ref={(el) => {
                      if (el) el.indeterminate = partial;
                    }}
                    onChange={() => togglePath(r.entry.path, folder)}
                  />
                  <Icon path={locked ? mdiLockOutline : folder ? mdiFolderOutline : fileIcon(r.entry.name)} size="sm" className="tree-icon" />
                  <span className="tree-name ellipsis">{r.entry.name}</span>
                </label>
              </div>
            );
          })
        )}
      </div>
    </div>
  );
}
