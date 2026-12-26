/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { Chip, Switch, useSnackbar } from "@blitz/webui";
import { config } from "./api";
import { Setting } from "./AppearanceSettings";
import { message } from "./errors";
import { configChanged, configChangedEvent, type ConfigChangedDetail } from "./events";
import { KeySource, type DescribeConfigResponse } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";
import { useModelCatalog } from "./ModelInput";
import type { ModelCatalog } from "./models";
import { tiersOf, type Tiers } from "./status";

/** Provider name mapped to the model refs selectable from it. */
export interface ProviderModelGroup {
  provider: string;
  models: string[];
}

const DEFAULT_ESCALATE_AFTER_FAILURES = 2;
const DEFAULT_ESCALATE_BUDGET_PCT = 60;
const DEFAULT_EDGE_COMPRESS_BYTES = 16384;

/**
 * Computes the selectable models grouped by provider, constrained strictly to
 * providers and models configured in Providers & keys.
 *
 * - Active providers: `desc.activeProviders` when non-empty; otherwise
 *   providers with a configured key (`keySource !== KeySource.NONE`), the
 *   scope's primary `desc.provider`, or providers present in `catalog`.
 * - Models per provider: `desc.menuModels` when pinned for that provider;
 *   otherwise models returned by `catalog` for that provider plus `desc.models[p]`.
 */
export function configuredTierModels(desc: DescribeConfigResponse | null, catalog: ModelCatalog): ProviderModelGroup[] {
  if (!desc) return [];
  const keyMap = new Map(desc.providers.map((p) => [p.name, p.keySource]));
  const menuMap = new Map(desc.menuModels.map((m) => [m.provider, m.models]));

  const catalogByProvider = new Map<string, string[]>();
  for (const ref of catalog.all) {
    const slash = ref.indexOf("/");
    if (slash <= 0 || slash === ref.length - 1) continue;
    const prov = ref.slice(0, slash);
    const list = catalogByProvider.get(prov) ?? [];
    if (!list.includes(ref)) list.push(ref);
    catalogByProvider.set(prov, list);
  }

  let providers: string[];
  if (desc.activeProviders.length > 0) {
    providers = [...new Set(desc.activeProviders)];
  } else {
    const set = new Set<string>();
    for (const [name, src] of keyMap) {
      if (src !== KeySource.NONE) set.add(name);
    }
    if (desc.provider) set.add(desc.provider);
    for (const prov of Object.keys(desc.models)) {
      if (desc.models[prov]) set.add(prov);
    }
    for (const prov of menuMap.keys()) {
      if ((menuMap.get(prov)?.length ?? 0) > 0) set.add(prov);
    }
    for (const prov of catalogByProvider.keys()) {
      set.add(prov);
    }
    providers = [...set].sort();
  }

  const groups: ProviderModelGroup[] = [];
  for (const provider of providers) {
    const pinned = menuMap.get(provider) ?? [];
    let refs: string[];
    if (pinned.length > 0) {
      refs = [...new Set(pinned.map((m) => (m.startsWith(`${provider}/`) ? m : `${provider}/${m}`)))];
    } else {
      const listed = catalogByProvider.get(provider) ?? [];
      const fallback = desc.models[provider];
      refs = [...listed];
      if (fallback) {
        const ref = fallback.startsWith(`${provider}/`) ? fallback : `${provider}/${fallback}`;
        if (!refs.includes(ref)) refs.unshift(ref);
      }
    }
    if (refs.length > 0) {
      groups.push({ provider, models: refs });
    }
  }
  return groups;
}

function modelInGroups(value: string, groups: ProviderModelGroup[]): boolean {
  if (!value) return true;
  return groups.some((g) => g.models.includes(value) || g.models.some((m) => m.endsWith(`/${value}`)));
}

type TierKey = "lightweight" | "mid" | "frontier";

/**
 * Settings › AI Providers › Model Tiering: configures [tiers] in .env.toml
 * (Implements: TIER-01, TIER-12) using only providers and models configured
 * in Providers & keys.
 */
export function TierSettingsView({ workspace }: { workspace: string }) {
  const snack = useSnackbar();
  const catalog = useModelCatalog(workspace);
  const [desc, setDesc] = useState<DescribeConfigResponse | null>(null);
  const [tiers, setTiers] = useState<Tiers>(() => tiersOf());
  const [failuresDraft, setFailuresDraft] = useState(String(DEFAULT_ESCALATE_AFTER_FAILURES));
  const [budgetDraft, setBudgetDraft] = useState(String(DEFAULT_ESCALATE_BUDGET_PCT));
  const [bytesDraft, setBytesDraft] = useState(String(DEFAULT_EDGE_COMPRESS_BYTES));
  const [failuresErr, setFailuresErr] = useState("");
  const [budgetErr, setBudgetErr] = useState("");
  const [bytesErr, setBytesErr] = useState("");
  const [loading, setLoading] = useState(true);
  const [busyKey, setBusyKey] = useState("");
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      const r = await config.describeConfig({ workspace });
      const resolved = tiersOf(r.tiers);
      setDesc(r);
      setTiers(resolved);
      setFailuresDraft(String(resolved.escalateAfterFailures));
      setBudgetDraft(String(resolved.escalateBudgetPct));
      setBytesDraft(String(resolved.edgeCompressBytes));
      setError("");
    } catch (e) {
      setError(message(e));
    } finally {
      setLoading(false);
    }
  }, [workspace]);

  useEffect(() => {
    void load();
  }, [load]);

  useEffect(() => {
    const onChanged = (e: Event) => {
      const dir = (e as CustomEvent<ConfigChangedDetail>).detail?.dir ?? "";
      if (!dir || dir === workspace) void load();
    };
    window.addEventListener(configChangedEvent, onChanged);
    return () => window.removeEventListener(configChangedEvent, onChanged);
  }, [load, workspace]);

  const groups = useMemo(() => configuredTierModels(desc, catalog), [desc, catalog]);

  const save = useCallback(
    async (field: string, value: string, apply?: () => void) => {
      const fullKey = `tiers.${field}`;
      setBusyKey(fullKey);
      try {
        await config.setConfigValue({ workspace, key: fullKey, value });
        apply?.();
        configChanged({ dir: workspace });
        snack(t("desktop.tiers.saved"));
      } catch (e) {
        snack(message(e), { error: true });
      } finally {
        setBusyKey("");
      }
    },
    [snack, workspace],
  );

  const commitInt = (field: "escalate_after_failures" | "edge_compress_bytes", draft: string, current: number, fallback: number, setErr: (s: string) => void, setVal: (n: number) => void, setDraft: (s: string) => void) => {
    const trimmed = draft.trim();
    if (!trimmed) {
      setErr("");
      setDraft(String(fallback));
      if (current !== fallback) {
        void save(field, "", () => setVal(fallback));
      }
      return;
    }
    const n = Number(trimmed);
    if (!Number.isInteger(n) || n < 0) {
      setErr(t("desktop.tiers.invalid_int"));
      return;
    }
    setErr("");
    if (n !== current) {
      void save(field, String(n), () => setVal(n));
    }
  };

  const commitPct = () => {
    const trimmed = budgetDraft.trim();
    if (!trimmed) {
      setBudgetErr("");
      setBudgetDraft(String(DEFAULT_ESCALATE_BUDGET_PCT));
      if (tiers.escalateBudgetPct !== DEFAULT_ESCALATE_BUDGET_PCT) {
        void save("escalate_budget_pct", "", () => setTiers((prev) => ({ ...prev, escalateBudgetPct: DEFAULT_ESCALATE_BUDGET_PCT })));
      }
      return;
    }
    const n = Number(trimmed);
    if (!Number.isInteger(n) || n < 0 || n > 100) {
      setBudgetErr(t("desktop.tiers.invalid_pct"));
      return;
    }
    setBudgetErr("");
    if (n !== tiers.escalateBudgetPct) {
      void save("escalate_budget_pct", String(n), () => setTiers((prev) => ({ ...prev, escalateBudgetPct: n })));
    }
  };

  const tierRows: { key: TierKey; label: string; detail: string }[] = [
    { key: "lightweight", label: t("desktop.tiers.lightweight"), detail: t("desktop.tiers.lightweight.detail") },
    { key: "mid", label: t("desktop.tiers.mid"), detail: t("desktop.tiers.mid.detail") },
    { key: "frontier", label: t("desktop.tiers.frontier"), detail: t("desktop.tiers.frontier.detail") },
  ];

  return (
    <div className="stack" style={{ gap: 14 }}>
      <p className="t-body-sm muted">{t("desktop.tiers.about")}</p>
      {error && <p className="error-text">{error}</p>}

      <section className="card outlined settings-group" aria-label={t("desktop.tiers.enabled")}>
        <Setting title={t("desktop.tiers.enabled")} detail={t("desktop.tiers.enabled.detail")}>
          <div className="row" style={{ gap: 8 }}>
            <Chip className="static" selected={tiers.enabled}>
              {t(tiers.enabled ? "desktop.tiers.status.on" : "desktop.tiers.status.off")}
            </Chip>
            <Switch
              label={t("desktop.tiers.enabled")}
              checked={tiers.enabled}
              disabled={loading || busyKey === "tiers.enabled"}
              onChange={(on) => {
                setTiers((prev) => ({ ...prev, enabled: on }));
                void save("enabled", String(on));
              }}
            />
          </div>
        </Setting>
      </section>

      <section className="card outlined settings-group" aria-label={t("desktop.tiers.models.heading")}>
        <h3 className="settings-group-title t-label">{t("desktop.tiers.models.heading")}</h3>
        {!loading && groups.length === 0 && (
          <p className="t-body-sm warn-text" role="status">
            {t("desktop.tiers.no_providers")}
          </p>
        )}
        {tierRows.map(({ key, label, detail }) => {
          const val = tiers[key];
          const unconfigured = !!val && !modelInGroups(val, groups);
          return (
            <div key={key} className="stack" style={{ gap: 4 }}>
              <Setting title={label} detail={detail}>
                <select
                  className="select language-select mono"
                  aria-label={label}
                  value={val}
                  disabled={loading || busyKey === `tiers.${key}` || (groups.length === 0 && !val)}
                  onChange={(e) => {
                    const next = e.target.value;
                    setTiers((prev) => ({ ...prev, [key]: next }));
                    void save(key, next);
                  }}
                >
                  <option value="">{t("desktop.tiers.auto")}</option>
                  {unconfigured && <option value={val}>{val}</option>}
                  {groups.map((g) => (
                    <optgroup key={g.provider} label={g.provider}>
                      {g.models.map((m) => (
                        <option key={m} value={m}>
                          {m}
                        </option>
                      ))}
                    </optgroup>
                  ))}
                </select>
              </Setting>
              {unconfigured && <span className="t-body-sm warn-text">{t("desktop.tiers.unconfigured_warning")}</span>}
            </div>
          );
        })}
      </section>

      <section className="card outlined settings-group" aria-label={t("desktop.tiers.advanced.heading")}>
        <h3 className="settings-group-title t-label">{t("desktop.tiers.advanced.heading")}</h3>

        <Setting title={t("desktop.tiers.escalate_after_failures")} detail={t("desktop.tiers.escalate_after_failures.detail")}>
          <div className="stack" style={{ gap: 4, alignItems: "flex-end" }}>
            <input
              className="input slider-value"
              type="number"
              min={0}
              step={1}
              aria-label={t("desktop.tiers.escalate_after_failures")}
              aria-invalid={!!failuresErr}
              value={failuresDraft}
              disabled={loading || busyKey === "tiers.escalate_after_failures"}
              onChange={(e) => setFailuresDraft(e.target.value)}
              onBlur={() =>
                commitInt(
                  "escalate_after_failures",
                  failuresDraft,
                  tiers.escalateAfterFailures,
                  DEFAULT_ESCALATE_AFTER_FAILURES,
                  setFailuresErr,
                  (n) => setTiers((prev) => ({ ...prev, escalateAfterFailures: n })),
                  setFailuresDraft,
                )
              }
            />
            {failuresErr && <span className="t-body-sm error-text">{failuresErr}</span>}
          </div>
        </Setting>

        <Setting title={t("desktop.tiers.escalate_budget_pct")} detail={t("desktop.tiers.escalate_budget_pct.detail")}>
          <div className="stack" style={{ gap: 4, alignItems: "flex-end" }}>
            <input
              className="input slider-value"
              type="number"
              min={0}
              max={100}
              step={1}
              aria-label={t("desktop.tiers.escalate_budget_pct")}
              aria-invalid={!!budgetErr}
              value={budgetDraft}
              disabled={loading || busyKey === "tiers.escalate_budget_pct"}
              onChange={(e) => setBudgetDraft(e.target.value)}
              onBlur={commitPct}
            />
            {budgetErr && <span className="t-body-sm error-text">{budgetErr}</span>}
          </div>
        </Setting>

        <Setting title={t("desktop.tiers.dynamic_effort")} detail={t("desktop.tiers.dynamic_effort.detail")}>
          <Switch
            label={t("desktop.tiers.dynamic_effort")}
            checked={tiers.dynamicEffort}
            disabled={loading || busyKey === "tiers.dynamic_effort"}
            onChange={(on) => {
              setTiers((prev) => ({ ...prev, dynamicEffort: on }));
              void save("dynamic_effort", String(on));
            }}
          />
        </Setting>

        <Setting title={t("desktop.tiers.verify_diff")} detail={t("desktop.tiers.verify_diff.detail")}>
          <Switch
            label={t("desktop.tiers.verify_diff")}
            checked={tiers.verifyDiff}
            disabled={loading || busyKey === "tiers.verify_diff"}
            onChange={(on) => {
              setTiers((prev) => ({ ...prev, verifyDiff: on }));
              void save("verify_diff", String(on));
            }}
          />
        </Setting>

        <Setting title={t("desktop.tiers.edge_compress")} detail={t("desktop.tiers.edge_compress.detail")}>
          <Switch
            label={t("desktop.tiers.edge_compress")}
            checked={tiers.edgeCompress}
            disabled={loading || busyKey === "tiers.edge_compress"}
            onChange={(on) => {
              setTiers((prev) => ({ ...prev, edgeCompress: on }));
              void save("edge_compress", String(on));
            }}
          />
        </Setting>

        <Setting title={t("desktop.tiers.edge_compress_bytes")} detail={t("desktop.tiers.edge_compress_bytes.detail")}>
          <div className="stack" style={{ gap: 4, alignItems: "flex-end" }}>
            <input
              className="input slider-value"
              type="number"
              min={0}
              step={1024}
              aria-label={t("desktop.tiers.edge_compress_bytes")}
              aria-invalid={!!bytesErr}
              value={bytesDraft}
              disabled={loading || busyKey === "tiers.edge_compress_bytes" || !tiers.edgeCompress}
              onChange={(e) => setBytesDraft(e.target.value)}
              onBlur={() =>
                commitInt(
                  "edge_compress_bytes",
                  bytesDraft,
                  tiers.edgeCompressBytes,
                  DEFAULT_EDGE_COMPRESS_BYTES,
                  setBytesErr,
                  (n) => setTiers((prev) => ({ ...prev, edgeCompressBytes: n })),
                  setBytesDraft,
                )
              }
            />
            {bytesErr && <span className="t-body-sm error-text">{bytesErr}</span>}
          </div>
        </Setting>
      </section>
    </div>
  );
}
