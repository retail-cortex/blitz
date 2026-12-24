/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Dedicated Studio › Self-Improve pane for monitoring live/past SIFT runs,
// reviewing candidate node diffs against HEAD, and human-gated apply (Implements: SIFTU-10, SIFTU-11).
import { useEffect, useState } from "react";
import {
  mdiArrowLeft,
  mdiAutoFix,
  mdiCheck,
  mdiCheckCircleOutline,
  mdiClockOutline,
  mdiCloseCircleOutline,
  mdiDeleteOutline,
  mdiFileCompare,
  mdiLoading,
  mdiPlus,
  mdiStop,
  mdiTrophyOutline,
} from "@mdi/js";
import { Button, Icon, IconButton, useSnackbar } from "@blitz/webui";
import { workspaces } from "../api";
import { DiffView } from "../DiffView";
import { message } from "../errors";
import { filesTouched } from "../events";
import type { GetSelfImproveDiffResponse, SelfImproveNode, SelfImproveRun } from "../gen/blitz/v1/workspace_pb";
import { t } from "../i18n";
import { isSiftRunActive, useSiftRuns } from "../siftRuns";
import { parseDiff } from "../turns";
import { ConfirmDialog } from "./paneParts";

const phaseKeyMap: Record<string, string> = {
  synthesizing: "desktop.sift.phase_synthesizing",
  expanding: "desktop.sift.phase_expanding",
  easy_gate: "desktop.sift.phase_easy_gate",
  judging: "desktop.sift.phase_judging",
  evaluating: "desktop.sift.phase_evaluating",
  checkpointed: "desktop.sift.phase_checkpointed",
  completed: "desktop.sift.phase_completed",
  stopped: "desktop.sift.phase_stopped",
  budget_reached: "desktop.sift.phase_budget_reached",
};

function phaseLabel(phase: string): string {
  const key = phaseKeyMap[phase];
  return key ? t(key) : phase;
}

function formatAccuracy(node: SelfImproveNode): string {
  const pct = `${(node.accuracy * 100).toFixed(1)}%`;
  if (node.rawAccuracies.length > 1) {
    return `${pct} (${node.rawAccuracies.length}x)`;
  }
  return pct;
}

function formatElapsed(seconds: number): string {
  if (seconds >= 60) {
    const m = Math.floor(seconds / 60);
    const s = Math.round(seconds % 60);
    return `${m}m ${s}s`;
  }
  return `${Math.max(0, Math.round(seconds))}s`;
}

/**
 * Studio › Self-Improve pane listing active and past SIFT runs, live node archive table,
 * live cost breakdown, Stop control, and inline Diff Review & Human-Gated Apply (Implements: SIFTU-10, SIFTU-11).
 */
export function SiftRunsPane({
  workspace,
  initialRunId = "",
  onConfigure,
  onApplied,
}: {
  workspace: string;
  /** Optional run ID to focus immediately (e.g. from Status Bar pill or completion alert). */
  initialRunId?: string;
  /** Opens SiftConfigPanel to start a new run. */
  onConfigure?: (target: string, mode?: string) => void;
  /** Called after applying a node and reloading workspace agent files. */
  onApplied?: () => void;
}) {
  const snack = useSnackbar();
  const { runs, events, stop, remove, refresh } = useSiftRuns(workspace);
  const [selectedRunId, setSelectedRunId] = useState(initialRunId);
  const [selectedNodeId, setSelectedNodeId] = useState<number | null>(null);
  const [diff, setDiff] = useState<GetSelfImproveDiffResponse | null>(null);
  const [diffLoading, setDiffLoading] = useState(false);
  const [diffError, setDiffError] = useState("");
  const [stopping, setStopping] = useState(false);
  const [confirmApply, setConfirmApply] = useState(false);
  const [applying, setApplying] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState<SelfImproveRun | null>(null);
  const [deleting, setDeleting] = useState(false);

  useEffect(() => {
    if (initialRunId) setSelectedRunId(initialRunId);
  }, [initialRunId]);

  const selectedRun: SelfImproveRun | undefined = runs.find((r) => r.runId === selectedRunId);
  const active = selectedRun ? isSiftRunActive(selectedRun) : false;
  const liveEvent = selectedRun ? events[selectedRun.runId] ?? selectedRun.progress : undefined;

  // Auto-select Best Accuracy (or Judge #1) node when opening a run that has nodes.
  useEffect(() => {
    if (!selectedRun) {
      setSelectedNodeId(null);
      setDiff(null);
      return;
    }
    if (selectedNodeId !== null && selectedRun.nodes.some((n) => n.id === selectedNodeId)) return;
    const preferred =
      selectedRun.nodes.find((n) => n.id === selectedRun.bestNodeId) ??
      selectedRun.nodes.find((n) => n.id === selectedRun.judgeBestId) ??
      selectedRun.nodes[0];
    setSelectedNodeId(preferred ? preferred.id : null);
  }, [selectedRun, selectedNodeId]);

  // Fetch diff against HEAD for the selected candidate node (Implements: SIFTU-11).
  useEffect(() => {
    if (!selectedRun || selectedNodeId === null) {
      setDiff(null);
      setDiffError("");
      return;
    }
    let live = true;
    setDiffLoading(true);
    setDiffError("");
    void workspaces
      .getSelfImproveDiff({ workspace, runId: selectedRun.runId, nodeId: selectedNodeId })
      .then((res) => {
        if (live) setDiff(res);
      })
      .catch((e) => {
        if (live) {
          setDiff(null);
          setDiffError(message(e));
        }
      })
      .finally(() => {
        if (live) setDiffLoading(false);
      });
    return () => {
      live = false;
    };
  }, [workspace, selectedRun?.runId, selectedNodeId]);

  const handleStop = async () => {
    if (!selectedRun || stopping) return;
    setStopping(true);
    try {
      await stop(selectedRun.runId);
      snack(t("desktop.sift.stopped", { run: selectedRun.runId }));
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setStopping(false);
    }
  };

  // Human-gated apply: applies candidate node and immediately reloads workspace agent files (Implements: SIFTU-11).
  const handleApply = async () => {
    if (!selectedRun || selectedNodeId === null || applying) return;
    setConfirmApply(false);
    setApplying(true);
    try {
      const res = await workspaces.applySelfImproveNode({ workspace, runId: selectedRun.runId, nodeId: selectedNodeId });
      await workspaces.reloadAgentFiles({ workspace });
      filesTouched({ dir: workspace });
      snack(t("desktop.sift.applied_toast", { node: res.nodeId, files: res.changedFiles.join(", ") }));
      await refresh();
      onApplied?.();
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setApplying(false);
    }
  };

  const handleDelete = async () => {
    if (!confirmDelete || deleting) return;
    const targetRun = confirmDelete;
    const wasActive = isSiftRunActive(targetRun);
    setConfirmDelete(null);
    setDeleting(true);
    try {
      await remove(targetRun.runId, wasActive);
      if (selectedRunId === targetRun.runId) setSelectedRunId("");
      snack(t("desktop.sift.deleted_toast", { run: targetRun.runId }));
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setDeleting(false);
    }
  };

  const selectedNode = selectedRun?.nodes.find((n) => n.id === selectedNodeId);
  const parsedFiles = diff?.diff ? parseDiff(diff.diff) : [];

  return (
    <div className={`slide-pane sift-pane ${selectedRun ? "is-open" : ""}`}>
      <aside className="slide-list" inert={selectedRun !== undefined}>
        <div className="row side-head">
          <span className="t-title-sm spacer">{t("desktop.sift.runs_title")}</span>
          {onConfigure && (
            <Button small variant="tonal" icon={mdiPlus} onClick={() => onConfigure("code", "code")}>
              {t("desktop.sift.new_run")}
            </Button>
          )}
        </div>
        <p className="t-body-sm muted">{t("desktop.sift.runs_intro")}</p>
        <div className="card outlined row warn-text t-body-sm" role="note" style={{ gap: 8, alignItems: "flex-start" }}>
          <Icon path={mdiClockOutline} />
          <span>{t("desktop.sift.processing_time_warning")}</span>
        </div>
        {runs.length === 0 && <p className="t-body-sm muted">{t("desktop.sift.runs_none")}</p>}
        <div className="list">
          {runs.map((r) => {
            const going = isSiftRunActive(r);
            const ev = events[r.runId] ?? r.progress;
            const spent = (r.cost?.totalUsd ?? 0).toFixed(2);
            const cap = (r.cost?.maxCostUsd ?? r.settings?.maxCostUsd ?? 5).toFixed(2);
            return (
              <div key={r.runId} className="row sift-run-row" style={{ gap: 4 }}>
                <button type="button" className="list-item spacer" onClick={() => setSelectedRunId(r.runId)}>
                  <Icon path={going ? mdiLoading : r.status === "failed" ? mdiCloseCircleOutline : mdiAutoFix} spin={going} className={r.status === "failed" ? "error-text" : undefined} />
                  <span className="lines spacer">
                    <span className="ellipsis">
                      <span className="mono">{r.target || "habits"}</span> · {r.runId}
                    </span>
                    <small className="ellipsis">
                      {[going ? t("desktop.sift.active_badge") : "", phaseLabel(ev?.phase || r.status), `${r.nodes.length}/${r.settings?.maxNodes || 12}`, `$${spent}/$${cap}`].filter(Boolean).join(" · ")}
                    </small>
                  </span>
                </button>
                <IconButton small icon={mdiDeleteOutline} label={`${t("desktop.sift.delete_run")} ${r.runId}`} disabled={deleting} onClick={() => setConfirmDelete(r)} />
              </div>
            );
          })}
        </div>
      </aside>

      <section className="slide-detail" inert={!selectedRun}>
        {selectedRun && (
          <div className="stack sift-detail" style={{ gap: 14 }}>
            <div className="row slide-back wrap" style={{ gap: 8 }}>
              <IconButton icon={mdiArrowLeft} label={t("desktop.sift.back")} onClick={() => setSelectedRunId("")} />
              <h2 className="t-headline spacer ellipsis">
                <span className="mono">{selectedRun.target || "habits"}</span> · {selectedRun.runId}
              </h2>
              <span className="badge">{phaseLabel(liveEvent?.phase || selectedRun.status)}</span>
              {liveEvent && liveEvent.elapsedSeconds > 0 && (
                <span className="t-body-sm muted mono">{t("desktop.sift.elapsed", { time: formatElapsed(liveEvent.elapsedSeconds) })}</span>
              )}
              {active && (
                <Button small danger icon={mdiStop} disabled={stopping} onClick={() => void handleStop()}>
                  {stopping ? t("desktop.sift.stopping") : t("desktop.sift.stop")}
                </Button>
              )}
              <IconButton small icon={mdiDeleteOutline} label={t("desktop.sift.delete_run")} disabled={deleting} onClick={() => setConfirmDelete(selectedRun)} />
            </div>

            <div className="card outlined row wrap mono t-body-sm" style={{ gap: 14 }}>
              <strong>
                {t("desktop.sift.cost_live", {
                  spent: (selectedRun.cost?.totalUsd ?? 0).toFixed(2),
                  cap: (selectedRun.cost?.maxCostUsd ?? selectedRun.settings?.maxCostUsd ?? 5).toFixed(2),
                })}
              </strong>
              <span>
                {t("desktop.sift.cost_expand")}: ${(selectedRun.cost?.expandUsd ?? 0).toFixed(2)} ({selectedRun.cost?.expandCalls ?? 0})
              </span>
              <span>
                {t("desktop.sift.cost_judge")}: ${(selectedRun.cost?.judgeUsd ?? 0).toFixed(2)} ({selectedRun.cost?.judgeCalls ?? 0})
              </span>
              <span>
                {t("desktop.sift.cost_eval")}: ${(selectedRun.cost?.evalUsd ?? 0).toFixed(2)} ({selectedRun.cost?.evalCalls ?? 0})
              </span>
              {(selectedRun.cost?.unpricedCalls ?? 0) > 0 && (
                <span className="warn-text">{t("desktop.sift.unpriced_calls", { count: selectedRun.cost?.unpricedCalls ?? 0 })}</span>
              )}
            </div>

            {liveEvent?.latestNodeSummary && <p className="t-body-sm muted">{liveEvent.latestNodeSummary}</p>}

            <section className="stack" style={{ gap: 8 }}>
              <div className="row wrap" style={{ gap: 8 }}>
                <span className="t-title-sm spacer">{t("desktop.sift.nodes_title")}</span>
                {selectedRun.bestNodeId >= 0 && selectedRun.nodes.some((n) => n.id === selectedRun.bestNodeId) && (
                  <Button small variant={selectedNodeId === selectedRun.bestNodeId ? "tonal" : "text"} icon={mdiTrophyOutline} onClick={() => setSelectedNodeId(selectedRun.bestNodeId)}>
                    {t("desktop.sift.compare_best", { node: selectedRun.bestNodeId })}
                  </Button>
                )}
                {selectedRun.judgeBestId >= 0 && selectedRun.nodes.some((n) => n.id === selectedRun.judgeBestId) && (
                  <Button small variant={selectedNodeId === selectedRun.judgeBestId ? "tonal" : "text"} icon={mdiCheckCircleOutline} onClick={() => setSelectedNodeId(selectedRun.judgeBestId)}>
                    {t("desktop.sift.compare_judge", { node: selectedRun.judgeBestId })}
                  </Button>
                )}
              </div>

              {selectedRun.nodes.length === 0 ? (
                <p className="t-body-sm muted">{t("desktop.sift.nodes_empty")}</p>
              ) : (
                <div className="sift-table-wrap">
                  <table className="sift-nodes-table">
                    <thead>
                      <tr>
                        <th>{t("desktop.sift.col_node")}</th>
                        <th>{t("desktop.sift.col_parent")}</th>
                        <th>{t("desktop.sift.col_bt")}</th>
                        <th>{t("desktop.sift.col_acc")}</th>
                        <th>{t("desktop.sift.col_visits")}</th>
                        <th>{t("desktop.sift.col_gate")}</th>
                        <th>{t("desktop.sift.col_files")}</th>
                        <th>{t("desktop.sift.col_actions")}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {selectedRun.nodes.map((n) => {
                        const isBestAcc = n.id === selectedRun.bestNodeId;
                        const isJudgeBest = n.id === selectedRun.judgeBestId;
                        const isSelected = n.id === selectedNodeId;
                        return (
                          <tr key={n.id} className={isSelected ? "selected" : undefined}>
                            <td className="mono">
                              <span className="row wrap" style={{ gap: 4 }}>
                                #{n.id}
                                {isBestAcc && <span className="badge sift-badge-best">{t("desktop.sift.badge_best_acc")}</span>}
                                {isJudgeBest && <span className="badge sift-badge-judge">{t("desktop.sift.badge_judge_best")}</span>}
                              </span>
                            </td>
                            <td className="mono">{n.parentId >= 0 ? `#${n.parentId}` : "—"}</td>
                            <td className="mono">
                              {n.btRank > 0 ? `#${n.btRank} · ` : ""}
                              {n.btScore.toFixed(2)}
                            </td>
                            <td className="mono">{formatAccuracy(n)}</td>
                            <td className="mono">{n.visits}</td>
                            <td>
                              <span className={n.failedGate ? "error-text" : "muted"}>{t(n.failedGate ? "desktop.sift.gate_fail" : "desktop.sift.gate_pass")}</span>
                            </td>
                            <td className="mono ellipsis">{n.changedFiles.join(", ") || "—"}</td>
                            <td>
                              <Button small variant={isSelected ? "tonal" : "text"} icon={mdiFileCompare} onClick={() => setSelectedNodeId(n.id)}>
                                {t("desktop.sift.review_diff")}
                              </Button>
                            </td>
                          </tr>
                        );
                      })}
                    </tbody>
                  </table>
                </div>
              )}
            </section>

            <section className="card outlined stack sift-diff-section" style={{ gap: 10 }}>
              {selectedNodeId === null ? (
                <p className="t-body-sm muted">{t("desktop.sift.select_node_hint")}</p>
              ) : (
                <>
                  <div className="row wrap" style={{ gap: 8 }}>
                    <span className="t-title-sm spacer">{t("desktop.sift.diff_title", { node: selectedNodeId })}</span>
                    {selectedNode?.id === selectedRun.bestNodeId && <span className="badge sift-badge-best">{t("desktop.sift.badge_best_acc")}</span>}
                    {selectedNode?.id === selectedRun.judgeBestId && <span className="badge sift-badge-judge">{t("desktop.sift.badge_judge_best")}</span>}
                    <Button small variant="filled" icon={mdiCheck} disabled={applying || diffLoading} onClick={() => setConfirmApply(true)}>
                      {t("desktop.sift.apply_node", { node: selectedNodeId })}
                    </Button>
                  </div>
                  {diff?.summary && <p className="t-body-sm muted">{diff.summary}</p>}
                  {diffLoading && <p className="t-body-sm muted">{t("desktop.sift.diff_loading")}</p>}
                  {diffError && <p className="error-text">{diffError}</p>}
                  {!diffLoading && !diffError && parsedFiles.length === 0 && <p className="t-body-sm muted">{t("desktop.sift.diff_empty", { node: selectedNodeId })}</p>}
                  {!diffLoading && parsedFiles.length > 0 && <DiffView files={parsedFiles} compact />}
                </>
              )}
            </section>
          </div>
        )}
      </section>

      {confirmApply && selectedRun && selectedNodeId !== null && (
        <ConfirmDialog
          title={t("desktop.sift.apply_confirm_title", { node: selectedNodeId })}
          icon={mdiAutoFix}
          confirm={t("desktop.sift.apply_confirm_btn")}
          onConfirm={() => void handleApply()}
          onClose={() => setConfirmApply(false)}
        >
          <p>
            {t("desktop.sift.apply_confirm_body", {
              node: selectedNodeId,
              branch: diff?.branch || selectedNode?.branch || "",
              files: (diff?.changedFiles ?? selectedNode?.changedFiles ?? []).join(", ") || "—",
            })}
          </p>
        </ConfirmDialog>
      )}
      {confirmDelete && (
        <ConfirmDialog
          title={t("desktop.sift.delete_confirm_title", { run: confirmDelete.runId })}
          icon={mdiDeleteOutline}
          danger
          confirm={t(isSiftRunActive(confirmDelete) ? "desktop.sift.delete_active_btn" : "desktop.sift.delete_confirm_btn")}
          onConfirm={() => void handleDelete()}
          onClose={() => setConfirmDelete(null)}
        >
          <p>
            {t(isSiftRunActive(confirmDelete) ? "desktop.sift.delete_confirm_active" : "desktop.sift.delete_confirm_body", {
              run: confirmDelete.runId,
              target: confirmDelete.target || "habits",
            })}
          </p>
        </ConfirmDialog>
      )}
    </div>
  );
}
