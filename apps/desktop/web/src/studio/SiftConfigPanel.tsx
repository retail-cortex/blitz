/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Shared SIFT Configuration Panel launchable for any artifact target (Implements: SIFTU-08).
import { useEffect, useMemo, useState } from "react";
import { createPortal } from "react-dom";
import { mdiAlertOutline, mdiAutoFix, mdiClose, mdiContentCopy, mdiFolderOpenOutline, mdiLoading, mdiPlay, mdiPlus, mdiShieldLockOutline } from "@mdi/js";
import { Button, Chip, Dialog, Field, Icon, Segmented, Switch, useSnackbar } from "@blitz/webui";
import { workspaces } from "../api";
import { copyText } from "../clipboard";
import { message } from "../errors";
import type { RecommendSelfImproveResponse, SelfImprovePreset, SelfImproveRun } from "../gen/blitz/v1/workspace_pb";
import { t } from "../i18n";
import { useModelCatalog } from "../ModelInput";
import { modelOptions } from "../models";
import { siOf } from "../siftCommands";
import { startSiftRun } from "../siftRuns";
import { WorkspacePathPicker } from "./WorkspacePathPicker";

/** Tier alias suggestions offered alongside explicit provider/model names (Implements: SIFTU-08). */
export const siftTierAliases = ["lightweight", "mid", "frontier"] as const;

/** Editable form state for SiftConfigPanel (Implements: SIFTU-08). */
export interface SiftConfigState {
  target: string;
  mode: string;
  allowPaths: string[];
  evalCmd: string;
  easyCmd: string;
  scoreFormat: string;
  cmdTimeout: string;
  codingModel: string;
  expandModel: string;
  judgeModel: string;
  frontierJudgeModel: string;
  maxCostUsd: number;
  maxNodes: number;
  maxComparisons: number;
  consistencyTrials: number;
  maxWallTime: string;
  useSkillRubrics: boolean;
}

const defaultPresets: Pick<SelfImprovePreset, "name" | "maxNodes" | "maxComparisons" | "consistencyTrials" | "maxCostUsd" | "estCostUsd">[] = [
  { name: "Budget", maxNodes: 6, maxComparisons: 3, consistencyTrials: 1, maxCostUsd: 2.0, estCostUsd: 0.9 },
  { name: "Balanced", maxNodes: 12, maxComparisons: 6, consistencyTrials: 1, maxCostUsd: 5.0, estCostUsd: 2.4 },
  { name: "Thorough", maxNodes: 20, maxComparisons: 8, consistencyTrials: 2, maxCostUsd: 12.0, estCostUsd: 7.5 },
];

function quoteShellToken(v: string): string {
  if (!v) return '""';
  if (!/[\s"'\\]/.test(v)) return v;
  return `"${v.replace(/\\/g, "\\\\").replace(/"/g, '\\"')}"`;
}

/** Builds a copyable quote-safe `/si run ...` command from configuration state (Implements: SIFTA-05, SIFTU-08). */
export function buildSICommand(cfg: SiftConfigState): string {
  const parts = ["/si", "run", cfg.target.trim() || "habits"];
  if (cfg.mode && cfg.mode !== "harness") parts.push("mode", cfg.mode);
  if (cfg.maxCostUsd > 0) parts.push("budget", String(cfg.maxCostUsd));
  if (cfg.maxNodes > 0) parts.push("nodes", String(cfg.maxNodes));
  if (cfg.maxComparisons >= 0) parts.push("targets", String(cfg.maxComparisons));
  if (cfg.consistencyTrials > 0) parts.push("trials", String(cfg.consistencyTrials));
  if (cfg.codingModel.trim()) parts.push("coding", cfg.codingModel.trim());
  if (cfg.expandModel.trim()) parts.push("expand", cfg.expandModel.trim());
  if (cfg.judgeModel.trim()) parts.push("judge", cfg.judgeModel.trim());
  if (cfg.frontierJudgeModel.trim()) parts.push("frontier-judge", cfg.frontierJudgeModel.trim());
  if (cfg.allowPaths.length > 0) parts.push("allow", quoteShellToken(cfg.allowPaths.join(",")));
  if (cfg.easyCmd.trim()) parts.push("easy", quoteShellToken(cfg.easyCmd.trim()));
  if (cfg.evalCmd.trim()) parts.push("eval", quoteShellToken(cfg.evalCmd.trim()));
  return parts.join(" ");
}

function initialConfig(target: string, mode = "", allowPaths: string[] = []): SiftConfigState {
  return {
    target: target || "habits",
    mode,
    allowPaths: [...allowPaths],
    evalCmd: "",
    easyCmd: "",
    scoreFormat: "auto",
    cmdTimeout: "60s",
    codingModel: "",
    expandModel: "",
    judgeModel: "",
    frontierJudgeModel: "",
    maxCostUsd: 5.0,
    maxNodes: 12,
    maxComparisons: 6,
    consistencyTrials: 1,
    maxWallTime: "30m",
    useSkillRubrics: true,
  };
}

/**
 * Shared modal configuration panel for launching SIFT self-improvement runs against any artifact
 * target, hydrated live from RecommendSelfImprove (Implements: SIFTU-08).
 */
export function SiftConfigPanel({
  workspace,
  sessionId = "",
  target: initialTarget,
  mode: initialMode = "",
  allowPaths: initialAllowPaths = [],
  onClose,
  onStarted,
}: {
  workspace: string;
  sessionId?: string;
  target: string;
  mode?: string;
  allowPaths?: string[];
  onClose: () => void;
  onStarted?: (run: SelfImproveRun) => void;
}) {
  const snack = useSnackbar();
  const catalog = useModelCatalog(workspace);
  const [cfg, setCfg] = useState<SiftConfigState>(() => initialConfig(initialTarget, initialMode, initialAllowPaths));
  const [newPath, setNewPath] = useState("");
  const [rec, setRec] = useState<RecommendSelfImproveResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  const [pathsTouched, setPathsTouched] = useState(initialAllowPaths.length > 0);
  const [modelsTouched, setModelsTouched] = useState(false);
  const [treeOpen, setTreeOpen] = useState(initialMode === "code" || initialTarget === "code");

  const set = <K extends keyof SiftConfigState>(k: K, v: SiftConfigState[K]) => setCfg((c) => ({ ...c, [k]: v }));

  // Hydrate target metadata, default AllowPaths, presets, and cost estimate from RecommendSelfImprove.
  useEffect(() => {
    let live = true;
    setLoading(true);
    setError("");
    void workspaces
      .recommendSelfImprove({
        workspace,
        sessionId,
        target: cfg.target,
        mode: cfg.mode,
        overrides: siOf({
          codingModel: cfg.codingModel,
          expandModel: cfg.expandModel,
          judgeModel: cfg.judgeModel,
          frontierJudgeModel: cfg.frontierJudgeModel,
          maxCostUsd: cfg.maxCostUsd,
          maxNodes: cfg.maxNodes,
          maxComparisons: cfg.maxComparisons,
          consistencyTrials: cfg.consistencyTrials,
          maxWallTime: cfg.maxWallTime,
          useSkillRubrics: cfg.useSkillRubrics,
        }),
      })
      .then((res) => {
        if (!live) return;
        setRec(res);
        setCfg((cur) => ({
          ...cur,
          mode: cur.mode || res.mode || "harness",
          allowPaths: !pathsTouched && res.defaultAllowPaths.length > 0 ? [...res.defaultAllowPaths] : cur.allowPaths,
          codingModel: !modelsTouched && !cur.codingModel ? res.codingModel : cur.codingModel,
          expandModel: !modelsTouched && !cur.expandModel ? res.expandModel : cur.expandModel,
          judgeModel: !modelsTouched && !cur.judgeModel ? res.judgeModel : cur.judgeModel,
          frontierJudgeModel: !modelsTouched && !cur.frontierJudgeModel ? res.frontierJudgeModel : cur.frontierJudgeModel,
        }));
      })
      .catch((e) => {
        if (live) setError(message(e));
      })
      .finally(() => {
        if (live) setLoading(false);
      });
    return () => {
      live = false;
    };
  }, [
    workspace,
    sessionId,
    cfg.target,
    cfg.mode,
    cfg.maxCostUsd,
    cfg.maxNodes,
    cfg.maxComparisons,
    cfg.consistencyTrials,
    cfg.codingModel,
    cfg.expandModel,
    cfg.judgeModel,
    cfg.frontierJudgeModel,
    cfg.useSkillRubrics,
    cfg.maxWallTime,
    pathsTouched,
    modelsTouched,
  ]);

  const effectiveMode = cfg.mode || rec?.mode || "harness";
  const wizardType = effectiveMode === "code" ? "code" : "workspace";
  const artifactKind = rec?.artifactKind || (cfg.target.includes(":") ? cfg.target.split(":")[0] : cfg.target || "habits");
  const showCodeFields = wizardType === "code" || Boolean(rec?.requiresEvalCmd) || artifactKind === "script" || artifactKind === "code";
  const switchWizard = (next: string) => {
    setPathsTouched(false);
    if (next === "code") {
      setCfg((c) => ({
        ...c,
        mode: "code",
        target: !c.target.trim() || c.target === "habits" || c.target === "prompts" ? "code" : c.target,
      }));
      return;
    }
    setCfg((c) => ({
      ...c,
      mode: c.mode === "meta_eval" ? "meta_eval" : "harness",
      target: !c.target.trim() || c.target === "code" ? "habits" : c.target,
    }));
  };
  const workspaceQuickTargets = ["habits", "prompts", "skill:", "agent:", "rule:", "guardrail:"] as const;
  const presets = rec?.presets.length ? rec.presets : defaultPresets;
  const unpriced = Boolean(rec && (!rec.codingPriced || !rec.expandPriced || !rec.judgePriced || (rec.frontierJudgeModel && !rec.frontierPriced)));
  const warnings = useMemo(() => {
    const hasEvalCmd = Boolean(cfg.evalCmd.trim());
    const list: string[] = [];
    for (const w of rec?.warnings ?? []) {
      if (w.includes("requires eval_cmd")) {
        if (!hasEvalCmd) list.push(t("desktop.sift.eval_cmd_needed_warning"));
        continue;
      }
      list.push(w);
    }
    if (unpriced) list.push(t("desktop.sift.unpriced_warning"));
    return list;
  }, [rec?.warnings, cfg.evalCmd, unpriced]);
  const modelSuggestions = useMemo(
    () => [...new Set([...siftTierAliases, ...modelOptions(catalog, [cfg.codingModel, cfg.expandModel, cfg.judgeModel, cfg.frontierJudgeModel])])],
    [catalog, cfg.codingModel, cfg.expandModel, cfg.judgeModel, cfg.frontierJudgeModel],
  );
  const missingRequiredEval = Boolean(rec?.requiresEvalCmd) && !cfg.evalCmd.trim();
  const missingCodePaths = wizardType === "code" && cfg.allowPaths.length === 0;
  const startDisabled = starting || missingRequiredEval || missingCodePaths;

  const addAllowPath = () => {
    const clean = newPath.trim();
    if (!clean) return;
    setPathsTouched(true);
    setCfg((c) => ({ ...c, allowPaths: c.allowPaths.includes(clean) ? c.allowPaths : [...c.allowPaths, clean] }));
    setNewPath("");
  };

  const applyPreset = (p: Pick<SelfImprovePreset, "maxNodes" | "maxComparisons" | "consistencyTrials" | "maxCostUsd">) => {
    setCfg((c) => ({
      ...c,
      maxNodes: p.maxNodes,
      maxComparisons: p.maxComparisons,
      consistencyTrials: p.consistencyTrials,
      maxCostUsd: p.maxCostUsd,
    }));
  };

  const copyCommand = async () => {
    const cmd = buildSICommand({ ...cfg, mode: effectiveMode });
    await copyText(cmd);
    snack(t("desktop.sift.copied_command"));
  };

  const start = async () => {
    if (startDisabled) return;
    setStarting(true);
    setError("");
    try {
      const run = await startSiftRun({
        workspace,
        sessionId,
        target: cfg.target.trim() || "habits",
        mode: effectiveMode,
        settings: siOf({
          codingModel: cfg.codingModel.trim(),
          expandModel: cfg.expandModel.trim(),
          judgeModel: cfg.judgeModel.trim(),
          frontierJudgeModel: cfg.frontierJudgeModel.trim(),
          maxCostUsd: cfg.maxCostUsd,
          maxNodes: cfg.maxNodes,
          maxComparisons: cfg.maxComparisons,
          consistencyTrials: cfg.consistencyTrials,
          maxWallTime: cfg.maxWallTime.trim() || "30m",
          useSkillRubrics: cfg.useSkillRubrics,
        }),
        allowPaths: cfg.allowPaths,
        easyCmd: showCodeFields ? cfg.easyCmd.trim() : "",
        evalCmd: showCodeFields ? cfg.evalCmd.trim() : "",
        scoreFormat: showCodeFields ? cfg.scoreFormat.trim() : "",
      });
      if (run) {
        snack(t("desktop.sift.started_toast", { run: run.runId, target: run.target || cfg.target }));
        onStarted?.(run);
      }
      onClose();
    } catch (e) {
      setError(message(e));
    } finally {
      setStarting(false);
    }
  };

  const modeLabelKey = effectiveMode === "meta_eval" ? "desktop.sift.mode_meta_eval" : effectiveMode === "code" ? "desktop.sift.mode_code" : "desktop.sift.mode_harness";

  return createPortal(
    <Dialog
      title={t("desktop.sift.config_title")}
      icon={mdiAutoFix}
      wide
      onClose={onClose}
      footer={
        <>
          <Button icon={mdiContentCopy} onClick={() => void copyCommand()}>
            {t("desktop.sift.copy_command")}
          </Button>
          <span className="spacer" />
          <Button onClick={onClose}>{t("desktop.cancel")}</Button>
          <Button variant="filled" icon={starting ? mdiLoading : mdiPlay} iconSpin={starting} disabled={startDisabled} onClick={() => void start()}>
            {starting ? t("desktop.sift.starting") : t("desktop.sift.start_run")}
          </Button>
        </>
      }
    >
      <div className="stack sift-config" style={{ gap: 14 }}>
        <div className="card outlined row warn-text t-body-sm" role="note" style={{ gap: 8, alignItems: "flex-start" }}>
          <Icon path={mdiAlertOutline} />
          <span>{t("desktop.sift.processing_time_warning")}</span>
        </div>

        <div className="stack" style={{ gap: 6 }}>
          <span className="t-label">{t("desktop.sift.wizard_type")}</span>
          <Segmented
            label={t("desktop.sift.wizard_type")}
            value={wizardType}
            options={[
              { value: "code", label: t("desktop.sift.wizard_code") },
              { value: "workspace", label: t("desktop.sift.wizard_workspace") },
            ]}
            onChange={(v) => {
              if (v === "code") setTreeOpen(true);
              switchWizard(v);
            }}
          />
          <span className="t-body-sm muted">
            {t(wizardType === "code" ? "desktop.sift.wizard_code_hint" : "desktop.sift.wizard_workspace_hint")}
          </span>
        </div>

        <div className="row wrap" style={{ gap: 8 }}>
          <span className="badge mono">{cfg.target || "habits"}</span>
          <span className="badge">{t(modeLabelKey)}</span>
          <span className="t-body-sm muted">{t("desktop.sift.artifact_kind", { kind: artifactKind })}</span>
          {rec?.evalSource && <span className="t-body-sm muted">{t("desktop.sift.eval_source", { source: rec.evalSource })}</span>}
          {loading && <span className="t-body-sm muted">{t("desktop.sift.loading_rec")}</span>}
        </div>

        <div className="pair">
          <Field label={t("desktop.sift.target")}>
            {(id) => (
              <input
                id={id}
                className="input mono"
                value={cfg.target}
                placeholder={t("desktop.sift.target_placeholder")}
                onChange={(e) => {
                  setPathsTouched(false);
                  set("target", e.target.value);
                }}
              />
            )}
          </Field>
          {wizardType === "workspace" && (
            <div className="stack" style={{ gap: 4 }}>
              <span className="t-label">{t("desktop.sift.mode")}</span>
              <Segmented
                small
                label={t("desktop.sift.mode")}
                value={effectiveMode === "meta_eval" ? "meta_eval" : "harness"}
                options={[
                  { value: "harness", label: t("desktop.sift.mode_harness") },
                  { value: "meta_eval", label: t("desktop.sift.mode_meta_eval") },
                ]}
                onChange={(v) => set("mode", v)}
              />
            </div>
          )}
        </div>

        {wizardType === "workspace" && (
          <div className="row wrap" style={{ gap: 6 }} aria-label={t("desktop.sift.quick_targets")}>
            {workspaceQuickTargets.map((qt) => (
              <Chip
                key={qt}
                selected={cfg.target === qt || (qt.endsWith(":") && cfg.target.startsWith(qt))}
                onClick={() => {
                  setPathsTouched(false);
                  set("target", qt);
                }}
              >
                <span className="mono">{qt}</span>
              </Chip>
            ))}
          </div>
        )}

        <div className="stack" style={{ gap: 6 }}>
          <div className="row wrap" style={{ gap: 8, justifyContent: "space-between" }}>
            <span className="t-label">{t("desktop.sift.allow_paths")}</span>
            <Button small variant={treeOpen ? "tonal" : "outlined"} icon={mdiFolderOpenOutline} onClick={() => setTreeOpen((o) => !o)}>
              {t("desktop.sift.tree_toggle")}
            </Button>
          </div>
          <span className="t-body-sm muted">{t("desktop.sift.allow_paths_hint")}</span>
          {treeOpen && (
            <WorkspacePathPicker
              workspace={workspace}
              selected={cfg.allowPaths}
              denyGlobs={[".agents/specs/**", ".git/**", ".blitz/**"]}
              onChange={(next) => {
                setPathsTouched(true);
                set("allowPaths", next);
              }}
            />
          )}
          <div className="row wrap" style={{ gap: 6 }}>
            {cfg.allowPaths.map((p) => (
              <Chip
                key={p}
                onClick={() => {
                  setPathsTouched(true);
                  set("allowPaths", cfg.allowPaths.filter((x) => x !== p));
                }}
                aria-label={t("desktop.sift.allow_paths_remove", { path: p })}
              >
                <span className="mono">{p}</span> <Icon path={mdiClose} size="sm" />
              </Chip>
            ))}
            <input
              className="input mono"
              style={{ flex: 1, minWidth: 200 }}
              aria-label={t("desktop.sift.allow_paths_add")}
              placeholder={t(wizardType === "code" ? "desktop.sift.code_allow_paths_placeholder" : "desktop.sift.allow_paths_placeholder")}
              value={newPath}
              onChange={(e) => setNewPath(e.target.value)}
              onKeyDown={(e) => {
                if (e.key === "Enter") {
                  e.preventDefault();
                  addAllowPath();
                }
              }}
            />
            <Button small icon={mdiPlus} onClick={addAllowPath} disabled={!newPath.trim()}>
              {t("desktop.sift.allow_paths_add")}
            </Button>
          </div>
          {missingCodePaths && <p className="t-body-sm warn-text">{t("desktop.sift.allow_paths_required")}</p>}
          <div className="row t-body-sm muted" style={{ gap: 6 }}>
            <Icon path={mdiShieldLockOutline} size="sm" />
            <span>{t("desktop.sift.deny_notice")}</span>
          </div>
        </div>

        {showCodeFields && (
          <div className="card outlined stack" style={{ gap: 10 }}>
            <div className="pair">
              <Field label={t("desktop.sift.eval_cmd")} error={missingRequiredEval ? t("desktop.sift.eval_cmd_required") : undefined}>
                {(id) => <input id={id} className="input mono" value={cfg.evalCmd} placeholder={t("desktop.sift.eval_cmd_placeholder")} onChange={(e) => set("evalCmd", e.target.value)} />}
              </Field>
              <Field label={t("desktop.sift.easy_cmd")}>
                {(id) => <input id={id} className="input mono" value={cfg.easyCmd} placeholder={t("desktop.sift.easy_cmd_placeholder")} onChange={(e) => set("easyCmd", e.target.value)} />}
              </Field>
            </div>
            <div className="pair">
              <Field label={t("desktop.sift.score_format")}>
                {(id) => <input id={id} className="input mono" value={cfg.scoreFormat} placeholder={t("desktop.sift.score_format_placeholder")} onChange={(e) => set("scoreFormat", e.target.value)} />}
              </Field>
              <Field label={t("desktop.sift.cmd_timeout")}>
                {(id) => <input id={id} className="input mono" value={cfg.cmdTimeout} onChange={(e) => set("cmdTimeout", e.target.value)} />}
              </Field>
            </div>
          </div>
        )}

        <div className="stack" style={{ gap: 6 }}>
          <span className="t-label">{t("desktop.sift.presets")}</span>
          <div className="row wrap sift-presets" style={{ gap: 8 }}>
            {presets.map((p) => {
              const active = cfg.maxNodes === p.maxNodes && cfg.maxComparisons === p.maxComparisons && cfg.consistencyTrials === p.consistencyTrials && cfg.maxCostUsd === p.maxCostUsd;
              return (
                <button
                  key={p.name}
                  type="button"
                  className={`card outlined sift-preset ${active ? "active" : ""}`}
                  onClick={() => applyPreset(p)}
                >
                  <span className="t-title-sm">{p.name}</span>
                  <span className="t-body-sm muted">
                    {t("desktop.sift.preset_summary", {
                      nodes: p.maxNodes,
                      comparisons: p.maxComparisons,
                      trials: p.consistencyTrials,
                      est: p.estCostUsd.toFixed(2),
                      cap: p.maxCostUsd.toFixed(2),
                    })}
                  </span>
                </button>
              );
            })}
          </div>
        </div>

        <div className="card outlined stack" style={{ gap: 6 }}>
          <span className="t-label">{t("desktop.sift.cost_breakdown")}</span>
          <div className="row wrap mono t-body-sm" style={{ gap: 14 }}>
            <span>
              {t("desktop.sift.cost_expand")}: ${(rec?.estExpandUsd ?? 0).toFixed(2)}
            </span>
            <span>
              {t("desktop.sift.cost_judge")}: ${(rec?.estJudgeUsd ?? 0).toFixed(2)}
            </span>
            <span>
              {t("desktop.sift.cost_eval")}: ${(rec?.estEvalUsd ?? 0).toFixed(2)}
            </span>
            <strong>
              {t("desktop.sift.cost_total")}: ${(rec?.estTotalUsd ?? 0).toFixed(2)}
            </strong>
            <span className="muted">
              {t("desktop.sift.cost_cap")}: ${cfg.maxCostUsd.toFixed(2)}
            </span>
          </div>
          {warnings.length > 0 && (
            <div className="stack" role="alert" style={{ gap: 4 }}>
              {warnings.map((w) => (
                <span key={w} className="row warn-text t-body-sm" style={{ gap: 6 }}>
                  <Icon path={mdiAlertOutline} size="sm" /> {w}
                </span>
              ))}
            </div>
          )}
        </div>

        <div className="stack" style={{ gap: 8 }}>
          <span className="t-label">{t("desktop.sift.models")}</span>
          <datalist id="sift-role-models">
            {modelSuggestions.map((m) => (
              <option key={m} value={m} />
            ))}
          </datalist>
          <div className="pair">
            <Field label={t("desktop.sift.model_coding")}>
              {(id) => (
                <input
                  id={id}
                  className="input mono"
                  list="sift-role-models"
                  value={cfg.codingModel}
                  placeholder={t("desktop.sift.model_placeholder")}
                  onChange={(e) => {
                    setModelsTouched(true);
                    set("codingModel", e.target.value);
                  }}
                />
              )}
            </Field>
            <Field label={t("desktop.sift.model_expand")}>
              {(id) => (
                <input
                  id={id}
                  className="input mono"
                  list="sift-role-models"
                  value={cfg.expandModel}
                  placeholder={t("desktop.sift.model_placeholder")}
                  onChange={(e) => {
                    setModelsTouched(true);
                    set("expandModel", e.target.value);
                  }}
                />
              )}
            </Field>
          </div>
          <div className="pair">
            <Field label={t("desktop.sift.model_judge")}>
              {(id) => (
                <input
                  id={id}
                  className="input mono"
                  list="sift-role-models"
                  value={cfg.judgeModel}
                  placeholder={t("desktop.sift.model_placeholder")}
                  onChange={(e) => {
                    setModelsTouched(true);
                    set("judgeModel", e.target.value);
                  }}
                />
              )}
            </Field>
            <Field label={t("desktop.sift.model_frontier")}>
              {(id) => (
                <input
                  id={id}
                  className="input mono"
                  list="sift-role-models"
                  value={cfg.frontierJudgeModel}
                  placeholder={t("desktop.sift.model_placeholder")}
                  onChange={(e) => {
                    setModelsTouched(true);
                    set("frontierJudgeModel", e.target.value);
                  }}
                />
              )}
            </Field>
          </div>
        </div>

        <div className="stack" style={{ gap: 8 }}>
          <span className="t-label">{t("desktop.sift.search_controls")}</span>
          <div className="pair">
            <Field label={t("desktop.sift.max_cost")}>
              {(id) => <input id={id} className="input mono" type="number" min={0.1} step={0.5} value={cfg.maxCostUsd} onChange={(e) => set("maxCostUsd", Number(e.target.value))} />}
            </Field>
            <Field label={t("desktop.sift.max_nodes")}>
              {(id) => <input id={id} className="input mono" type="number" min={1} max={100} value={cfg.maxNodes} onChange={(e) => set("maxNodes", Number(e.target.value))} />}
            </Field>
          </div>
          <div className="pair">
            <Field label={t("desktop.sift.max_comparisons")}>
              {(id) => <input id={id} className="input mono" type="number" min={0} max={10} value={cfg.maxComparisons} onChange={(e) => set("maxComparisons", Number(e.target.value))} />}
            </Field>
            <Field label={t("desktop.sift.consistency_trials")}>
              {(id) => <input id={id} className="input mono" type="number" min={1} max={10} value={cfg.consistencyTrials} onChange={(e) => set("consistencyTrials", Number(e.target.value))} />}
            </Field>
          </div>
          <div className="pair">
            <Field label={t("desktop.sift.max_wall_time")}>
              {(id) => <input id={id} className="input mono" value={cfg.maxWallTime} onChange={(e) => set("maxWallTime", e.target.value)} />}
            </Field>
            <label className="row agent-switch">
              <Switch label={t("desktop.sift.use_skill_rubrics")} checked={cfg.useSkillRubrics} onChange={(v) => set("useSkillRubrics", v)} />
              <span className="t-label">{t("desktop.sift.use_skill_rubrics")}</span>
            </label>
          </div>
        </div>

        {error && <p className="error-text">{error}</p>}
      </div>
    </Dialog>,
    document.body,
  );
}
