/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useCallback, useEffect, useState } from "react";
import { mdiPackageVariantClosed } from "@mdi/js";
import { Icon } from "@blitz/webui";
import { config } from "../api";
import { message } from "../errors";
import type { InstalledPlugin } from "../gen/blitz/v1/config_pb";
import { t } from "../i18n";
import { PluginConfigForm } from "../PluginConfigForm";

/**
 * Studio › Plugins: workspace-scoped plugin enablement (`inherit`/`enable`/`disable`)
 * and dynamic parameter overrides (`plugins.<name>.<key>`) from config-parameters.json.
 */
export function PluginsPane({ workspace }: { workspace: string }) {
  const [plugins, setPlugins] = useState<InstalledPlugin[]>([]);
  const [error, setError] = useState("");
  const [selected, setSelected] = useState("");

  const load = useCallback(async () => {
    try {
      const res = await config.listInstalledPlugins({});
      setPlugins(res.plugins);
      setSelected((cur) => (cur && res.plugins.some((p) => p.name === cur) ? cur : (res.plugins[0]?.name ?? "")));
      setError("");
    } catch (e) {
      setError(message(e));
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const active = plugins.find((p) => p.name === selected);

  return (
    <div className="stack studio-plugins" style={{ gap: 14 }}>
      <p className="t-body-sm muted">{t("desktop.settings.plugins.workspace_intro")}</p>
      {error && <p className="error-text">{error}</p>}
      {plugins.length === 0 ? (
        <p className="t-body-sm muted">{t("desktop.settings.plugins.none")}</p>
      ) : (
        <div className="stack" style={{ gap: 12 }}>
          <div className="list">
            {plugins.map((p) => (
              <button key={p.name} type="button" className={`list-item ${p.name === selected ? "active" : ""}`} onClick={() => setSelected(p.name)}>
                <Icon path={mdiPackageVariantClosed} />
                <span className="lines spacer">
                  <span className="ellipsis">
                    {p.name} {p.version && <span className="muted">{p.version}</span>}
                  </span>
                  {p.description && <small className="ellipsis">{p.description}</small>}
                </span>
                <span className="badge">{t(p.enabled ? "desktop.settings.plugins.workspace_global_on" : "desktop.settings.plugins.workspace_global_off")}</span>
              </button>
            ))}
          </div>

          {active && (
            <div className="card stack" style={{ gap: 10 }}>
              <div className="row" style={{ gap: 8 }}>
                <strong className="spacer">{active.name}</strong>
                {active.version && <span className="t-body-sm muted">{active.version}</span>}
              </div>
              {active.description && <p className="t-body-sm muted">{active.description}</p>}
              <PluginConfigForm key={`${workspace}:${active.name}`} pluginName={active.name} workspace={workspace} showWorkspaceState onSaved={() => void load()} />
            </div>
          )}
        </div>
      )}
    </div>
  );
}
