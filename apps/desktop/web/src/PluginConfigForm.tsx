/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, useState } from "react";
import { mdiClose, mdiPlus, mdiRestore } from "@mdi/js";
import { Button, Chip, Icon, Switch, useSnackbar } from "@blitz/webui";
import { config } from "./api";
import { message } from "./errors";
import { configChanged } from "./events";
import type { PluginConfigParam } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";

type ParamValue = string | number | boolean | string[];

function parseParamValue(raw: string | undefined, type: string): ParamValue | undefined {
  if (!raw) return undefined;
  try {
    const v = JSON.parse(raw) as unknown;
    if (type === "boolean") return Boolean(v);
    if (type === "number") return typeof v === "number" ? v : Number(v);
    if (type === "string_array") return Array.isArray(v) ? v.map(String) : [];
    return typeof v === "string" ? v : String(v);
  } catch {
    return undefined;
  }
}

function defaultForType(p: PluginConfigParam): ParamValue {
  const parsed = parseParamValue(p.valueJson || p.inheritedValueJson || p.defaultValueJson, p.type);
  if (parsed !== undefined) return parsed;
  switch (p.type) {
    case "boolean":
      return false;
    case "number":
      return 0;
    case "string_array":
      return [];
    case "select":
      return p.listValues[0] ?? "";
    default:
      return "";
  }
}

function formatSummaryValue(raw: string | undefined, type: string): string {
  const v = parseParamValue(raw, type);
  if (v === undefined) return "—";
  if (Array.isArray(v)) return v.length ? v.join(", ") : "[]";
  return String(v);
}

/**
 * Dynamic parameter form driven by a plugin's config-parameters.json metadata
 * (`number`, `boolean`, `string`, `string_array`, `select`), supporting global
 * (`~/.blitz/.env.toml`) and workspace (`.blitz/.env.toml`) overrides and resets.
 */
export function PluginConfigForm({
  pluginName,
  workspace = "",
  showWorkspaceState = false,
  onSaved,
}: {
  pluginName: string;
  workspace?: string;
  /** Render the workspace enable/disable/inherit selector when workspace is non-empty. */
  showWorkspaceState?: boolean;
  onSaved?: () => void;
}) {
  const snack = useSnackbar();
  const [params, setParams] = useState<PluginConfigParam[]>([]);
  const [draft, setDraft] = useState<Record<string, ParamValue>>({});
  const [resetKeys, setResetKeys] = useState<string[]>([]);
  const [dirtyKeys, setDirtyKeys] = useState<Set<string>>(new Set());
  const [arrayInputs, setArrayInputs] = useState<Record<string, string>>({});
  const [wsState, setWsState] = useState("inherit");
  const [savedWsState, setSavedWsState] = useState("inherit");
  const [globalEnabled, setGlobalEnabled] = useState(true);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  const applyResponse = useCallback((res: { params: PluginConfigParam[]; workspaceEnabled: string; globalEnabled: boolean }) => {
    setParams(res.params);
    const nextDraft: Record<string, ParamValue> = {};
    for (const p of res.params) nextDraft[p.key] = defaultForType(p);
    setDraft(nextDraft);
    setResetKeys([]);
    setDirtyKeys(new Set());
    setWsState(res.workspaceEnabled || "inherit");
    setSavedWsState(res.workspaceEnabled || "inherit");
    setGlobalEnabled(res.globalEnabled);
  }, []);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await config.getPluginConfig({ name: pluginName, workspace });
      applyResponse(res);
      setError("");
    } catch (e) {
      setError(message(e));
    } finally {
      setLoading(false);
    }
  }, [pluginName, workspace, applyResponse]);

  useEffect(() => {
    void load();
  }, [load]);

  const setField = (key: string, val: ParamValue) => {
    setDraft((d) => ({ ...d, [key]: val }));
    setDirtyKeys((s) => new Set(s).add(key));
    setResetKeys((r) => r.filter((k) => k !== key));
  };

  const resetField = (p: PluginConfigParam) => {
    const fallback = parseParamValue(p.inheritedValueJson || p.defaultValueJson, p.type);
    setDraft((d) => ({ ...d, [p.key]: fallback ?? defaultForType(p) }));
    setDirtyKeys((s) => {
      const next = new Set(s);
      next.delete(p.key);
      return next;
    });
    setResetKeys((r) => (r.includes(p.key) ? r : [...r, p.key]));
  };

  const hasChanges = dirtyKeys.size > 0 || resetKeys.length > 0 || (showWorkspaceState && workspace !== "" && wsState !== savedWsState);
  const paramKeyLabel = (key: string) => `plugins.${pluginName}.${key}`;

  const save = async () => {
    setSaving(true);
    try {
      const valuesJson: Record<string, string> = {};
      for (const key of dirtyKeys) {
        valuesJson[key] = JSON.stringify(draft[key]);
      }
      const res = await config.setPluginConfig({
        name: pluginName,
        workspace,
        valuesJson,
        resetKeys,
        workspaceEnabled: showWorkspaceState && workspace ? wsState : "",
      });
      applyResponse(res);
      configChanged({ dir: workspace });
      snack(t("desktop.settings.plugins.settings_saved", { name: pluginName }));
      onSaved?.();
    } catch (e) {
      snack(message(e), { error: true });
    } finally {
      setSaving(false);
    }
  };

  if (loading) return null;
  if (error) return <p className="t-body-sm error-text">{error}</p>;

  return (
    <div className="stack plugin-config-form" style={{ gap: 12 }}>
      {showWorkspaceState && workspace && (
        <div className="setting">
          <div className="stack" style={{ gap: 2 }}>
            <span className="t-title-sm">{t("desktop.settings.plugins.workspace_state")}</span>
            <span className="t-body-sm muted">{t(globalEnabled ? "desktop.settings.plugins.workspace_global_on" : "desktop.settings.plugins.workspace_global_off")}</span>
          </div>
          <div className="setting-control">
            <select className="select" aria-label={t("desktop.settings.plugins.workspace_state")} value={wsState} disabled={saving} onChange={(e) => setWsState(e.target.value)}>
              <option value="inherit">{t("desktop.settings.plugins.workspace_inherit")}</option>
              <option value="enable">{t("desktop.settings.plugins.workspace_enable")}</option>
              <option value="disable">{t("desktop.settings.plugins.workspace_disable")}</option>
            </select>
          </div>
        </div>
      )}

      {params.map((p) => {
        const val = draft[p.key] ?? defaultForType(p);
        const hintRaw = workspace ? p.inheritedValueJson || p.defaultValueJson : p.defaultValueJson;
        const hintKey = workspace && p.inheritedValueJson ? "desktop.settings.plugins.settings_inherited" : "desktop.settings.plugins.settings_default";
        const overridden = (p.isOverridden && !resetKeys.includes(p.key)) || dirtyKeys.has(p.key);

        return (
          <div key={p.key} className="card outlined stack plugin-param-card" style={{ gap: 8 }}>
            <div className="row" style={{ gap: 8, alignItems: "flex-start" }}>
              <div className="stack spacer" style={{ gap: 2 }}>
                <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                  <span className="t-title-sm">{p.displayName || p.key}</span>
                  <code className="t-body-sm muted">{paramKeyLabel(p.key)}</code>
                  {overridden && <Chip className="static">{t("desktop.settings.plugins.settings_overridden")}</Chip>}
                </div>
                {p.description && <span className="t-body-sm muted">{p.description}</span>}
                {hintRaw && <span className="t-body-sm muted">{t(hintKey, { value: formatSummaryValue(hintRaw, p.type) })}</span>}
              </div>
              {(p.isOverridden || dirtyKeys.has(p.key)) && (
                <Button small icon={mdiRestore} disabled={saving} onClick={() => resetField(p)}>
                  {t("desktop.settings.plugins.settings_reset")}
                </Button>
              )}
            </div>

            {p.type === "boolean" && (
              <div className="row">
                <Switch label={p.displayName || p.key} checked={Boolean(val)} disabled={saving} onChange={(on) => setField(p.key, on)} />
              </div>
            )}

            {p.type === "number" && (
              <input
                type="number"
                className="input"
                aria-label={p.displayName || p.key}
                value={typeof val === "number" && !Number.isNaN(val) ? val : ""}
                disabled={saving}
                onChange={(e) => {
                  const n = Number(e.target.value);
                  if (!Number.isNaN(n)) setField(p.key, n);
                }}
              />
            )}

            {p.type === "string" && (
              <input
                type="text"
                className="input"
                aria-label={p.displayName || p.key}
                value={typeof val === "string" ? val : String(val)}
                disabled={saving}
                onChange={(e) => setField(p.key, e.target.value)}
              />
            )}

            {p.type === "select" && (
              <select className="select" aria-label={p.displayName || p.key} value={typeof val === "string" ? val : String(val)} disabled={saving} onChange={(e) => setField(p.key, e.target.value)}>
                {p.listValues.map((opt) => (
                  <option key={opt} value={opt}>
                    {opt}
                  </option>
                ))}
              </select>
            )}

            {p.type === "string_array" && (
              <div className="stack" style={{ gap: 6 }}>
                <div className="row wrap" style={{ gap: 6 }}>
                  {(Array.isArray(val) ? val : []).map((item, idx) => (
                    <Chip
                      key={`${item}-${idx}`}
                      onClick={() => {
                        const arr = Array.isArray(val) ? val : [];
                        setField(
                          p.key,
                          arr.filter((_, i) => i !== idx),
                        );
                      }}
                      aria-label={t("desktop.settings.plugins.settings_array_remove", { value: item })}
                    >
                      <span className="mono">{item}</span> <Icon path={mdiClose} size="sm" />
                    </Chip>
                  ))}
                </div>
                <div className="row" style={{ gap: 6 }}>
                  <input
                    type="text"
                    className="input mono spacer"
                    aria-label={p.displayName || p.key}
                    placeholder={t("desktop.settings.plugins.settings_array_placeholder")}
                    value={arrayInputs[p.key] ?? ""}
                    disabled={saving}
                    onChange={(e) => setArrayInputs((a) => ({ ...a, [p.key]: e.target.value }))}
                    onKeyDown={(e) => {
                      if (e.key === "Enter") {
                        e.preventDefault();
                        const next = (arrayInputs[p.key] ?? "").trim();
                        if (!next) return;
                        const arr = Array.isArray(val) ? val : [];
                        setField(p.key, [...arr, next]);
                        setArrayInputs((a) => ({ ...a, [p.key]: "" }));
                      }
                    }}
                  />
                  <Button
                    small
                    icon={mdiPlus}
                    disabled={saving || !(arrayInputs[p.key] ?? "").trim()}
                    onClick={() => {
                      const next = (arrayInputs[p.key] ?? "").trim();
                      if (!next) return;
                      const arr = Array.isArray(val) ? val : [];
                      setField(p.key, [...arr, next]);
                      setArrayInputs((a) => ({ ...a, [p.key]: "" }));
                    }}
                  >
                    {t("desktop.settings.plugins.settings_array_add")}
                  </Button>
                </div>
              </div>
            )}
          </div>
        );
      })}

      {(params.length > 0 || (showWorkspaceState && workspace)) && (
        <div className="row" style={{ justifyContent: "flex-end" }}>
          <Button small variant="filled" disabled={saving || !hasChanges} onClick={() => void save()}>
            {t("desktop.settings.plugins.save_settings")}
          </Button>
        </div>
      )}
    </div>
  );
}
