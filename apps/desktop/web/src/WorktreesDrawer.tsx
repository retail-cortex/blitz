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

import { useCallback, useEffect, useState } from "react";
import { createPortal } from "react-dom";
import {
  mdiBroom,
  mdiDeleteOutline,
  mdiFileCompare,
  mdiMessageTextOutline,
  mdiRefresh,
  mdiSourceBranch,
  mdiSourceBranchPlus,
  mdiSourceMerge,
} from "@mdi/js";
import { Button, Dialog, Drawer, Icon, IconButton, useSnackbar } from "@blitz/webui";
import { sessions, workspaces } from "./api";
import { NewWorktreeDialog } from "./conversation/SessionChrome";
import { message, reason } from "./errors";
import { filesTouched, loadSession, showView } from "./events";
import type { SessionInfo } from "./gen/blitz/v1/session_pb";
import { PullOutcome, type GetGitStatusResponse, type WorktreeInfo } from "./gen/blitz/v1/workspace_pb";
import { chatTitle } from "./HistoryMenu";
import { t, tn } from "./i18n";

function shortWorktreePath(dir: string, wt: WorktreeInfo): string {
  if (!wt.path) return `.blitz/worktrees/${wt.name}`;
  const prefix = dir.endsWith("/") ? dir : `${dir}/`;
  return wt.path.startsWith(prefix) ? wt.path.slice(prefix.length) : wt.path;
}

function isUnused(wt: WorktreeInfo): boolean {
  return !wt.dirty && wt.commitsAhead === 0;
}

/**
 * Drawer for listing, pruning, merging, and removing isolated git worktrees
 * under the repository root (Implements: DESK-07, DSK-110, DSK-112).
 */
export function WorktreesDrawer({ dir, onClose }: { dir: string; onClose: () => void }) {
  const snack = useSnackbar();
  const [worktrees, setWorktrees] = useState<WorktreeInfo[]>([]);
  const [sessionList, setSessionList] = useState<SessionInfo[]>([]);
  const [gitStatus, setGitStatus] = useState<GetGitStatusResponse | null>(null);
  const [notRepo, setNotRepo] = useState(false);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState<string | null>(null);
  const [newDialog, setNewDialog] = useState(false);
  const [pruneDialog, setPruneDialog] = useState(false);
  const [removeTarget, setRemoveTarget] = useState<WorktreeInfo | null>(null);
  const [deleteBranch, setDeleteBranch] = useState(false);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [wtRes, sessRes, gitRes] = await Promise.all([
        workspaces.listWorktrees({ workspace: dir }),
        sessions.listSessions({ workspace: dir }).catch(() => ({ sessions: [] as SessionInfo[] })),
        workspaces.getGitStatus({ workspace: dir }).catch(() => null),
      ]);
      setWorktrees(wtRes.worktrees);
      setSessionList(sessRes.sessions);
      setGitStatus(gitRes);
      setNotRepo(gitRes ? !gitRes.repo : false);
    } catch (e) {
      if (reason(e) === "NOT_A_REPOSITORY") {
        setWorktrees([]);
        setNotRepo(true);
      } else {
        snack(message(e), { error: true });
      }
    } finally {
      setLoading(false);
    }
  }, [dir, snack]);

  useEffect(() => {
    void load();
  }, [load]);

  const linkedSession = (wt: WorktreeInfo): SessionInfo | undefined =>
    sessionList.find((s) => s.worktree === wt.name || (wt.path !== "" && s.worktreePath === wt.path));

  const unused = worktrees.filter(isUnused);
  const targetBranch = gitStatus?.branch || "main";

  const createWorktree = async (name?: string, baseRef?: string) => {
    setNewDialog(false);
    setBusy("create");
    try {
      const res = await sessions.newSession({
        workspace: dir,
        worktree: true,
        worktreeName: name ?? "",
        worktreeRef: baseRef ?? "",
      });
      filesTouched({ dir });
      if (res.session?.id) {
        loadSession({ dir, id: res.session.id });
        onClose();
        return;
      }
      await load();
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setBusy(null);
    }
  };

  const pruneUnused = async () => {
    setPruneDialog(false);
    setBusy("prune");
    let pruned = 0;
    try {
      for (const wt of unused) {
        await workspaces.settleWorktree({
          workspace: dir,
          name: wt.name,
          deleteBranch: true,
          forceDeleteBranch: false,
        });
        pruned++;
      }
      if (pruned > 0) {
        filesTouched({ dir });
        snack(tn("desktop.worktrees.pruned", pruned));
      }
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setBusy(null);
      await load();
    }
  };

  const mergeWorktree = async (wt: WorktreeInfo) => {
    setBusy(wt.name);
    try {
      const res = await workspaces.mergeBranch({
        workspace: dir,
        branch: wt.branch,
        squash: true,
        message: wt.subject || wt.branch,
      });
      filesTouched({ dir });
      if (res.outcome === PullOutcome.CONFLICTS) {
        snack(t("desktop.worktrees.merge_conflicts", { branch: wt.branch }), { error: true });
        showView({ dir, view: "changes", source: "git" });
        onClose();
        return;
      }
      await workspaces.settleWorktree({
        workspace: dir,
        name: wt.name,
        deleteBranch: true,
        forceDeleteBranch: true,
      });
      filesTouched({ dir });
      snack(t("desktop.worktrees.merged", { branch: wt.branch, target: targetBranch, name: wt.name }));
      await load();
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setBusy(null);
    }
  };

  const settleOne = async (wt: WorktreeInfo, opts: { force: boolean; deleteBranch: boolean; forceDeleteBranch: boolean }) => {
    setRemoveTarget(null);
    setBusy(wt.name);
    try {
      await workspaces.settleWorktree({
        workspace: dir,
        name: wt.name,
        force: opts.force,
        deleteBranch: opts.deleteBranch,
        forceDeleteBranch: opts.forceDeleteBranch,
      });
      filesTouched({ dir });
      snack(t("desktop.worktrees.removed", { name: wt.name }));
      await load();
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setBusy(null);
    }
  };

  const statusFor = (wt: WorktreeInfo): { cls: string; label: string; note: string } => {
    if (wt.missing) {
      return {
        cls: "missing",
        label: t("desktop.worktrees.status_missing"),
        note: t("desktop.worktrees.status_missing_note"),
      };
    }
    if (wt.dirty) {
      return {
        cls: "dirty",
        label: t("desktop.worktrees.status_dirty"),
        note: wt.commitsAhead > 0 ? wt.subject || t("desktop.worktrees.status_dirty_note") : t("desktop.worktrees.status_dirty_note"),
      };
    }
    if (wt.commitsAhead > 0) {
      return {
        cls: "ahead",
        label: tn("desktop.worktrees.status_ahead", wt.commitsAhead),
        note: wt.subject,
      };
    }
    return {
      cls: "unused",
      label: t("desktop.worktrees.status_unused"),
      note: t("desktop.worktrees.status_unused_note"),
    };
  };

  return (
    <Drawer
      title={t("desktop.worktrees.title")}
      icon={mdiSourceBranch}
      className="worktrees-drawer"
      onClose={onClose}
      headerActions={
        <div className="row" style={{ gap: 6 }}>
          {!notRepo && (
            <Button small variant="tonal" icon={mdiSourceBranchPlus} disabled={busy !== null} onClick={() => setNewDialog(true)}>
              {t("desktop.worktrees.new")}
            </Button>
          )}
          {unused.length > 0 && (
            <Button small icon={mdiBroom} disabled={busy !== null} onClick={() => setPruneDialog(true)}>
              {t("desktop.worktrees.prune_unused", { count: unused.length })}
            </Button>
          )}
          <IconButton icon={mdiRefresh} label={t("desktop.worktrees.refresh")} small disabled={loading || busy !== null} onClick={() => void load()} />
        </div>
      }
    >
      <div className="stack" style={{ gap: 12 }}>
        <div className="card worktree-explainer">
          <div className="row" style={{ gap: 8 }}>
            <Icon path={mdiSourceBranch} size="sm" />
            <strong className="t-title-sm">{t("desktop.worktrees.explainer_title")}</strong>
          </div>
          <p className="t-body-sm muted">{t("desktop.worktrees.explainer")}</p>
          <p className="t-body-sm muted">{t("desktop.worktrees.explainer_actions")}</p>
        </div>

        {loading && worktrees.length === 0 ? (
          <p className="muted">{t("desktop.checking")}</p>
        ) : notRepo ? (
          <p className="muted">{t("desktop.worktrees.not_repo")}</p>
        ) : worktrees.length === 0 ? (
          <p className="muted">{t("desktop.worktrees.empty")}</p>
        ) : (
          <div className="stack" style={{ gap: 8 }}>
            {worktrees.map((wt) => {
              const linked = linkedSession(wt);
              const st = statusFor(wt);
              const rowBusy = busy !== null;
              const cleanUnused = isUnused(wt);
              return (
                <div key={wt.name} className="card worktree-card">
                  <div className="row worktree-card-head">
                    <div className="worktree-title-group">
                      <span className="t-title-sm">{wt.name}</span>
                      {wt.branch && <span className="mono t-body-sm muted">{wt.branch}</span>}
                    </div>
                    <span className={`worktree-status ${st.cls} t-label-sm`}>{st.label}</span>
                  </div>
                  <div className="worktree-meta t-body-sm muted">
                    <span className="mono ellipsis">{shortWorktreePath(dir, wt)}</span>
                    <span>{linked ? chatTitle(linked) : t("desktop.worktrees.unlinked")}</span>
                  </div>
                  {st.note && <p className="t-body-sm">{st.note}</p>}
                  <div className="row worktree-actions">
                    {linked && (
                      <Button
                        small
                        icon={mdiMessageTextOutline}
                        disabled={rowBusy}
                        onClick={() => {
                          loadSession({ dir, id: linked.id });
                          onClose();
                        }}
                      >
                        {t("desktop.worktrees.open_chat")}
                      </Button>
                    )}
                    {!wt.missing && (wt.dirty || wt.commitsAhead > 0) && (
                      <Button
                        small
                        icon={mdiFileCompare}
                        disabled={rowBusy}
                        onClick={() => {
                          showView({ dir: wt.path, view: "changes", source: wt.dirty ? "git" : "branch" });
                          onClose();
                        }}
                      >
                        {t("desktop.worktrees.view_changes")}
                      </Button>
                    )}
                    {!wt.missing && !wt.dirty && wt.commitsAhead > 0 && (
                      <Button small variant="tonal" icon={mdiSourceMerge} disabled={rowBusy} onClick={() => void mergeWorktree(wt)}>
                        {t("desktop.worktrees.merge_into", { branch: targetBranch })}
                      </Button>
                    )}
                    <span className="spacer" />
                    <Button
                      small
                      danger={!cleanUnused}
                      icon={cleanUnused ? mdiBroom : mdiDeleteOutline}
                      disabled={rowBusy}
                      onClick={() => {
                        if (cleanUnused) {
                          void settleOne(wt, { force: false, deleteBranch: true, forceDeleteBranch: false });
                        } else {
                          setDeleteBranch(false);
                          setRemoveTarget(wt);
                        }
                      }}
                    >
                      {cleanUnused ? t("desktop.worktrees.prune") : t("desktop.worktrees.remove")}
                    </Button>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {newDialog &&
        createPortal(
          <NewWorktreeDialog
            onCancel={() => setNewDialog(false)}
            onCreate={(name, baseRef) => void createWorktree(name, baseRef)}
          />,
          document.body,
        )}

      {pruneDialog &&
        createPortal(
          <Dialog
            title={t("desktop.worktrees.prune_title")}
            icon={mdiBroom}
            onClose={() => setPruneDialog(false)}
            footer={
              <>
                <Button onClick={() => setPruneDialog(false)}>{t("desktop.cancel")}</Button>
                <Button variant="filled" icon={mdiBroom} onClick={() => void pruneUnused()}>
                  {t("desktop.worktrees.prune_confirm")}
                </Button>
              </>
            }
          >
            <p>{tn("desktop.worktrees.prune_body", unused.length)}</p>
            <ul className="delete-list t-body-sm">
              {unused.map((wt) => (
                <li key={wt.name} className="mono">
                  {wt.name}
                </li>
              ))}
            </ul>
          </Dialog>,
          document.body,
        )}

      {removeTarget &&
        createPortal(
          <Dialog
            title={t("desktop.worktrees.remove_title", { name: removeTarget.name })}
            icon={mdiDeleteOutline}
            onClose={() => setRemoveTarget(null)}
            footer={
              <>
                <Button onClick={() => setRemoveTarget(null)}>{t("desktop.cancel")}</Button>
                <Button
                  variant="filled"
                  danger
                  onClick={() =>
                    void settleOne(removeTarget, {
                      force: removeTarget.dirty,
                      deleteBranch: removeTarget.commitsAhead > 0 ? deleteBranch : true,
                      forceDeleteBranch: removeTarget.commitsAhead > 0 && deleteBranch,
                    })
                  }
                >
                  {t("desktop.worktrees.remove_confirm")}
                </Button>
              </>
            }
          >
            <div className="stack" style={{ gap: 8 }}>
              {removeTarget.dirty && <p className="error-text">{t("desktop.worktrees.remove_dirty_warning")}</p>}
              {removeTarget.commitsAhead > 0 && (
                <>
                  <p>{tn("desktop.worktrees.remove_commits_warning", removeTarget.commitsAhead, { branch: removeTarget.branch })}</p>
                  <p className="t-body-sm muted">{t("desktop.worktrees.remove_keep_branch_note", { branch: removeTarget.branch })}</p>
                  <label className="delete-worktree-opt t-body-sm">
                    <input type="checkbox" checked={deleteBranch} onChange={(e) => setDeleteBranch(e.target.checked)} />
                    <span>{tn("desktop.worktrees.delete_branch_confirm", removeTarget.commitsAhead)}</span>
                  </label>
                </>
              )}
            </div>
          </Dialog>,
          document.body,
        )}
    </Drawer>
  );
}
