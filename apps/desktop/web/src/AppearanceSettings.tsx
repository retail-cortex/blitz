/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

import { useEffect, useState, type ReactNode } from "react";
import { mdiBrain, mdiLanguageMarkdownOutline, mdiMonitor, mdiWeatherNight, mdiWhiteBalanceSunny } from "@mdi/js";
import { Button, Dialog, Icon, Segmented, Switch, useSnackbar, darkThemes, lightThemes, type DarkThemeId, type LightThemeId } from "@blitz/webui";
import { config } from "./api";
import { isLinuxApp } from "./desktop";
import { message } from "./errors";
import { DocumentSettings } from "./files/DocumentSettings";
import { refreshTasks, useTasks, type TaskAlerts } from "./humanTasks";
import { languages, t } from "./i18n";
import { PaneOrderControl } from "./PaneOrderControl";
import { readTomlString } from "./settingsfile/toml";
import { useApp } from "./state";
import { bundledFont } from "./terminal/terminals";
import { paletteOf, type ThemePref } from "./theme";

/** A titled setting row with an optional detail line and its right-aligned control. */
export function Setting({ title, detail, children }: { title: string; detail?: string; children: ReactNode }) {
  return (
    <div className="setting">
      <div className="stack" style={{ gap: 2 }}>
        <span className="t-title-sm">{title}</span>
        {detail && <span className="t-body-sm muted">{detail}</span>}
      </div>
      <div className="setting-control">{children}</div>
    </div>
  );
}

/** A categorized card grouping related settings under a section heading. */
function SettingGroup({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="card outlined settings-group" aria-label={title}>
      <h3 className="settings-group-title t-label">{title}</h3>
      {children}
    </section>
  );
}

/**
 * How workflows' human tasks reach the user ([ui] task_alerts, in the
 * user's settings file, which the tray reads too): a notification, the
 * tasks at once, or nothing.
 */
function TaskAlertsSetting() {
  const { alerts, loaded } = useTasks();
  const snack = useSnackbar();
  const set = async (value: TaskAlerts) => {
    try {
      await config.setConfigValue({ workspace: "", key: "ui.task_alerts", value });
      await refreshTasks();
    } catch (e) {
      snack(message(e), { error: true });
    }
  };
  return (
    <Setting title={t("desktop.settings.task_alerts")} detail={t("desktop.settings.task_alerts.detail")}>
      <select className="select language-select" aria-label={t("desktop.settings.task_alerts")} value={alerts} disabled={!loaded} onChange={(e) => void set(e.target.value as TaskAlerts)}>
        {(["notify", "open", "off"] as const).map((v) => (
          <option key={v} value={v}>
            {t(`desktop.settings.task_alerts.${v}`)}
          </option>
        ))}
      </select>
    </Setting>
  );
}

/**
 * Interactive terminal shell override ([tools] terminal_shell in the user's
 * global settings file; Implements: TRM-50a): empty uses the platform default.
 */
function TerminalShellSetting() {
  const snack = useSnackbar();
  const [value, setValue] = useState("");
  const [saved, setSaved] = useState("");
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    let active = true;
    config.getConfigFile({ workspace: "" }).then(
      (f) => {
        if (!active) return;
        const current = readTomlString(f.text, ["tools", "terminal_shell"]);
        setValue(current);
        setSaved(current);
        setLoaded(true);
      },
      () => {
        if (active) setLoaded(true);
      },
    );
    return () => {
      active = false;
    };
  }, []);

  const commit = async (raw: string) => {
    const next = raw.trim();
    if (next === saved) return;
    try {
      await config.setConfigValue({ workspace: "", key: "tools.terminal_shell", value: next });
      setValue(next);
      setSaved(next);
      snack(t("desktop.settings.terminal_shell.saved"));
    } catch (e) {
      snack(message(e), { error: true });
    }
  };

  return (
    <Setting title={t("desktop.settings.terminal_shell")} detail={t("desktop.settings.terminal_shell.detail")}>
      <input
        className="input"
        aria-label={t("desktop.settings.terminal_shell")}
        placeholder={t("desktop.settings.terminal_shell.placeholder")}
        value={value}
        disabled={!loaded}
        spellCheck={false}
        onChange={(e) => setValue(e.target.value)}
        onBlur={(e) => void commit(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === "Enter") e.currentTarget.blur();
        }}
      />
    </Setting>
  );
}

/**
 * The window's look and behaviour, grouped into five categories (Theme &
 * Window, Layout & Reading, Chat & Behavior, Terminal, Language &
 * Notifications). Simple mode keeps sensible defaults for advanced options.
 */
export function AppearanceSettings() {
  const { prefs, update, theme } = useApp();
  const palette = paletteOf(theme, prefs.light_theme, prefs.dark_theme);
  const [documents, setDocuments] = useState(false);

  return (
    <div className="stack" style={{ gap: 14 }}>
      {documents && (
        <Dialog title={t("desktop.settings.documents")} icon={mdiLanguageMarkdownOutline} onClose={() => setDocuments(false)} large closeButton>
          <DocumentSettings />
        </Dialog>
      )}

      <SettingGroup title={t("desktop.settings.appearance.group.theme")}>
        <Setting title={t("desktop.settings.theme")} detail={t("desktop.settings.theme.detail")}>
          <Segmented<ThemePref>
            equal
            label={t("desktop.settings.theme")}
            value={prefs.theme}
            onChange={(theme) => update((p) => ({ ...p, theme }))}
            options={[
              { value: "system", label: t("desktop.settings.theme.system"), icon: mdiMonitor },
              { value: "light", label: t("desktop.settings.theme.light"), icon: mdiWhiteBalanceSunny },
              { value: "dark", label: t("desktop.settings.theme.dark"), icon: mdiWeatherNight },
            ]}
          />
        </Setting>
        <Setting title={t("desktop.settings.light_theme")} detail={t("desktop.settings.light_theme.detail")}>
          <select className="select language-select" aria-label={t("desktop.settings.light_theme")} value={prefs.light_theme} onChange={(e) => update((p) => ({ ...p, light_theme: e.target.value as LightThemeId }))}>
            {lightThemes.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name}
              </option>
            ))}
          </select>
        </Setting>
        <Setting title={t("desktop.settings.dark_theme")} detail={t("desktop.settings.dark_theme.detail")}>
          <select className="select language-select" aria-label={t("desktop.settings.dark_theme")} value={prefs.dark_theme} onChange={(e) => update((p) => ({ ...p, dark_theme: e.target.value as DarkThemeId }))}>
            {darkThemes.map((x) => (
              <option key={x.id} value={x.id}>
                {x.name}
              </option>
            ))}
          </select>
        </Setting>
        {prefs.advanced && (
          <>
            <Setting title={t("desktop.settings.transparency")} detail={palette === "blitz" ? t("desktop.settings.transparency.detail") : t("desktop.settings.transparency.blitz_only")}>
              <Switch label={t("desktop.settings.transparency")} disabled={palette !== "blitz"} checked={prefs.transparency === "on" && palette === "blitz"} onChange={(on) => update((p) => ({ ...p, transparency: on ? "on" : "off" }))} />
            </Setting>
            <Setting title={t("desktop.settings.density")} detail={t("desktop.settings.density.detail")}>
              <Segmented
                equal
                label={t("desktop.settings.density")}
                value={prefs.density}
                onChange={(density) => update((p) => ({ ...p, density }))}
                options={[
                  { value: "comfortable", label: t("desktop.settings.density.comfortable") },
                  { value: "compact", label: t("desktop.settings.density.compact") },
                ]}
              />
            </Setting>
            {isLinuxApp() && (
              <Setting title={t("desktop.settings.gpu")} detail={t("desktop.settings.gpu.detail")}>
                <Switch label={t("desktop.settings.gpu")} checked={prefs.gpu === "on"} onChange={(on) => update((p) => ({ ...p, gpu: on ? "on" : "off" }))} />
              </Setting>
            )}
          </>
        )}
      </SettingGroup>

      <SettingGroup title={t("desktop.settings.appearance.group.layout")}>
        {/* Implements: DESK-14 — horizontal workspace frame order, visible in both simple and advanced modes. */}
        <div className="setting setting-stacked">
          <div className="stack" style={{ gap: 2 }}>
            <span className="t-title-sm">{t("desktop.settings.pane_order")}</span>
            <span className="t-body-sm muted">{t("desktop.settings.pane_order.detail")}</span>
          </div>
          <PaneOrderControl value={prefs.pane_order} onChange={(pane_order) => update((p) => ({ ...p, pane_order }))} />
        </div>
        <Setting title={t("desktop.settings.documents")} detail={t("desktop.settings.documents.detail")}>
          <Button variant="outlined" icon={mdiLanguageMarkdownOutline} onClick={() => setDocuments(true)}>
            {t("desktop.settings.documents.edit")}
          </Button>
        </Setting>
        {prefs.advanced && (
          <>
            <Setting title={t("desktop.settings.composer")} detail={t("desktop.settings.composer.detail")}>
              <Segmented
                equal
                label={t("desktop.settings.composer")}
                value={prefs.composer}
                onChange={(composer) => update((p) => ({ ...p, composer }))}
                options={[
                  { value: "pinned", label: t("desktop.settings.composer.pinned") },
                  { value: "panel", label: t("desktop.settings.composer.panel") },
                ]}
              />
            </Setting>
            <Setting title={t("desktop.settings.width")} detail={t("desktop.settings.width.detail")}>
              <Segmented
                equal
                label={t("desktop.settings.width")}
                value={prefs.width}
                onChange={(width) => update((p) => ({ ...p, width }))}
                options={[
                  { value: "full", label: t("desktop.settings.width.full") },
                  { value: "readable", label: t("desktop.settings.width.readable") },
                ]}
              />
            </Setting>
            <Setting title={t("desktop.settings.doc_width")} detail={t("desktop.settings.doc_width.detail")}>
              <Segmented
                equal
                label={t("desktop.settings.doc_width")}
                value={prefs.doc_width}
                onChange={(doc_width) => update((p) => ({ ...p, doc_width }))}
                options={[
                  { value: "full", label: t("desktop.settings.width.full") },
                  { value: "readable", label: t("desktop.settings.width.readable") },
                ]}
              />
            </Setting>
          </>
        )}
      </SettingGroup>

      <SettingGroup title={t("desktop.settings.appearance.group.chat")}>
        <Setting title={t("desktop.settings.expand_tools")} detail={t("desktop.settings.expand_tools.detail")}>
          <Switch label={t("desktop.settings.expand_tools")} checked={prefs.expand_tools} onChange={(expand_tools) => update((p) => ({ ...p, expand_tools }))} />
        </Setting>
        {prefs.advanced && (
          <>
            <Setting title={t("desktop.settings.thinking")} detail={t("desktop.settings.thinking.detail")}>
              <Switch label={t("desktop.settings.thinking")} checked={prefs.show_thoughts} onChange={(show_thoughts) => update((p) => ({ ...p, show_thoughts }))} />
            </Setting>
            <Setting title={t("desktop.settings.task_continue")} detail={t("desktop.settings.task_continue.detail")}>
              <Switch label={t("desktop.settings.task_continue")} checked={prefs.task_continue} onChange={(task_continue) => update((p) => ({ ...p, task_continue }))} />
            </Setting>
          </>
        )}
      </SettingGroup>

      <SettingGroup title={t("desktop.settings.appearance.group.terminal")}>
        <TerminalShellSetting />
        <Setting title={t("desktop.settings.terminal_font")} detail={t("desktop.settings.terminal_font.detail")}>
          <input
            className="input"
            aria-label={t("desktop.settings.terminal_font")}
            placeholder={bundledFont}
            defaultValue={prefs.terminal_font}
            spellCheck={false}
            onBlur={(e) => {
              const v = e.target.value.trim();
              if (v !== prefs.terminal_font) update((p) => ({ ...p, terminal_font: v }));
            }}
          />
        </Setting>
        <Setting title={t("desktop.settings.terminal_font_size")} detail={t("desktop.settings.terminal_font_size.detail")}>
          <input
            className="input slider-value"
            type="number"
            min={8}
            max={32}
            aria-label={t("desktop.settings.terminal_font_size")}
            value={prefs.terminal_font_size}
            onChange={(e) => {
              const n = Math.round(Number(e.target.value));
              if (n >= 8 && n <= 32) update((p) => ({ ...p, terminal_font_size: n }));
            }}
          />
        </Setting>
      </SettingGroup>

      <SettingGroup title={t("desktop.settings.appearance.group.locale")}>
        <Setting title={t("desktop.settings.language")} detail={t("desktop.settings.language.detail")}>
          <select className="select language-select" aria-label={t("desktop.settings.language")} value={prefs.language} onChange={(e) => update((p) => ({ ...p, language: e.target.value }))}>
            <option value="system">{t("desktop.settings.language.system")}</option>
            {languages.map((l) => (
              <option key={l.tag} value={l.tag}>
                {l.name}
              </option>
            ))}
          </select>
        </Setting>
        <Setting title={t("desktop.settings.notifications")} detail={t("desktop.settings.notifications.detail")}>
          <Switch label={t("desktop.settings.notifications")} checked={prefs.notifications === "on"} onChange={(on) => update((p) => ({ ...p, notifications: on ? "on" : "off" }))} />
        </Setting>
        <TaskAlertsSetting />
      </SettingGroup>

      {prefs.advanced && (
        <p className="t-body-sm muted" style={{ marginTop: 4 }}>
          <Icon path={mdiBrain} size="sm" /> {t("desktop.settings.per_workspace")}
        </p>
      )}
    </div>
  );
}
