/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// A workspace's language servers and toolchains (spec_037_visual_editor VE-45,
// .agents/specs/021-environment-toolchain.md; Implements: ENV-07): each
// language's server, isolated ~/.blitz sandbox installation, prefer-sandbox
// toggle, and per-workspace toolchain version pins in Studio › Settings.
import { useCallback, useEffect, useState } from "react";
import {
  mdiContentCopy,
  mdiDeleteOutline,
  mdiDownloadOutline,
  mdiLoading,
  mdiRefresh,
  mdiRestart,
} from "@mdi/js";
import { language as languageApi } from "./api";
import { canSandboxInstall, findToolForLanguage, phaseLabel, sourceLabel } from "./environment/format";
import { ToolchainList } from "./environment/ToolchainList";
import { onEnvironmentChanged, useEnvironment, type InstallProgress } from "./environment/useEnvironment";
import { message } from "./errors";
import { ToolSource, ToolStatus, type EnvironmentTool } from "./gen/blitz/v1/environment_pb";
import { ServerState, type GetLanguageStatusResponse, type LanguageServerStatus } from "./gen/blitz/v1/language_pb";
import { t } from "./i18n";
import { Button, IconButton, Switch, useSnackbar } from "@blitz/webui";

const stateKeys: Partial<Record<ServerState, string>> = {
  [ServerState.READY]: "desktop.lsp.ready",
  [ServerState.STARTING]: "desktop.lsp.starting",
  [ServerState.MISSING]: "desktop.lsp.missing",
  [ServerState.FAILED]: "desktop.lsp.failed",
  [ServerState.IDLE]: "desktop.lsp.idle",
};

function LanguageServerRow({
  server,
  tool,
  progress,
  uninstalling,
  unsupported,
  onInstall,
  onUninstall,
  onCopy,
  onRecheck,
  onRestart,
}: {
  server: LanguageServerStatus;
  tool?: EnvironmentTool;
  progress?: InstallProgress;
  uninstalling: boolean;
  unsupported: boolean;
  onInstall: (tool: EnvironmentTool) => Promise<void>;
  onUninstall: (tool: EnvironmentTool) => Promise<void>;
  onCopy: (cmd: string) => Promise<void>;
  onRecheck: () => Promise<void>;
  onRestart: (lang: string) => Promise<void>;
}) {
  const installCmd = tool?.installCommand || server.install;
  const showInstall =
    !!tool &&
    !unsupported &&
    canSandboxInstall(tool) &&
    (server.state === ServerState.MISSING ||
      tool.status === ToolStatus.MISSING ||
      tool.status === ToolStatus.VERSION_MISMATCH ||
      !!progress);
  const showUninstall = !!tool && !unsupported && tool.source === ToolSource.BLITZ_SANDBOX;
  const hasSource = !!tool && tool.source !== ToolSource.NONE && tool.source !== ToolSource.UNSPECIFIED;
  const stateText = progress
    ? phaseLabel(progress)
    : [
        t(stateKeys[server.state] ?? "desktop.lsp.idle"),
        tool?.missingPrerequisite ? t("desktop.env.missing_prerequisite", { tool: tool.missingPrerequisite }) : "",
        server.state === ServerState.MISSING && server.install ? server.install : "",
        server.state === ServerState.FAILED && server.error ? server.error : "",
      ]
        .filter(Boolean)
        .join(" · ");

  return (
    <li className="lsp-row">
      <span className={`lsp-dot lsp-${ServerState[server.state]?.toLowerCase() ?? "idle"}`} aria-hidden="true" />
      <span className="lsp-name-col">
        <span className="lsp-name t-body-md">{server.language}</span>
        {hasSource && <span className="chip static small lsp-source">{sourceLabel(tool.source)}</span>}
      </span>
      <code className="lsp-command t-body-sm ellipsis" title={server.command.join(" ")}>
        {server.command.join(" ")}
      </code>
      <span className="lsp-state t-body-sm muted ellipsis" title={stateText} aria-live="polite">
        {stateText}
      </span>
      <span className="lsp-actions">
        {showInstall && (
          <Button
            small
            variant="tonal"
            icon={progress ? mdiLoading : mdiDownloadOutline}
            iconSpin={!!progress}
            disabled={!!progress || uninstalling}
            onClick={() => void onInstall(tool)}
          >
            {progress ? phaseLabel(progress) : t("desktop.env.install_sandbox")}
          </Button>
        )}
        {installCmd && (
          <IconButton
            small
            icon={mdiContentCopy}
            label={`${t("desktop.env.copy_command")} (${server.language})`}
            onClick={() => void onCopy(installCmd)}
          />
        )}
        {showUninstall && (
          <Button
            small
            danger
            icon={mdiDeleteOutline}
            disabled={!!progress || uninstalling}
            onClick={() => void onUninstall(tool)}
          >
            {t("desktop.env.uninstall")}
          </Button>
        )}
        <IconButton
          small
          icon={mdiRefresh}
          label={`${t("desktop.env.recheck")} (${server.language})`}
          onClick={() => void onRecheck()}
        />
        {(server.state === ServerState.READY || server.state === ServerState.FAILED) && (
          <IconButton
            small
            icon={mdiRestart}
            label={t("desktop.lsp.restart", { language: server.language })}
            onClick={() => void onRestart(server.language)}
          />
        )}
      </span>
    </li>
  );
}

/** The servers, sandbox controls, and workspace toolchains, asked again every 5 s while shown (Implements: ENV-07). */
export function LanguageServers({ dir }: { dir: string }) {
  const snack = useSnackbar();
  const env = useEnvironment(dir);
  const [status, setStatus] = useState<GetLanguageStatusResponse>();
  const [error, setError] = useState("");
  const [uninstallingId, setUninstallingId] = useState("");
  const [savingPref, setSavingPref] = useState(false);

  const load = useCallback(async () => {
    try {
      setStatus(await languageApi.getLanguageStatus({ workspace: dir }));
      setError("");
    } catch (e) {
      setError(message(e));
    }
  }, [dir]);

  useEffect(() => {
    void load();
    const every = setInterval(() => void load(), 5000);
    return () => clearInterval(every);
  }, [load]);

  useEffect(() => onEnvironmentChanged((changedDir) => (!changedDir || changedDir === dir) && void load()), [dir, load]);

  const recheck = useCallback(async () => {
    await Promise.all([load(), env.refresh()]);
  }, [load, env]);

  const runAction = async (fn: () => Promise<void>, onSuccess?: string, formatErr?: (e: unknown) => string) => {
    try {
      await fn();
      if (onSuccess) snack(onSuccess);
    } catch (e) {
      snack(formatErr ? formatErr(e) : message(e), { error: true });
    }
  };

  const handleInstall = (tool: EnvironmentTool) =>
    runAction(
      async () => {
        const res = await env.installTool(tool.id, tool.pinnedVersion || undefined);
        if (res) snack(t("desktop.env.installed_toast", { tool: tool.displayName || tool.id }));
        void load();
      },
      undefined,
      (e) => t("desktop.env.install_failed", { tool: tool.displayName || tool.id, error: message(e) }),
    );

  const handleUninstall = async (tool: EnvironmentTool) => {
    setUninstallingId(tool.id);
    await runAction(async () => {
      await env.uninstallTool(tool.id);
      void load();
    }, t("desktop.env.uninstalled_toast", { tool: tool.displayName || tool.id }));
    setUninstallingId("");
  };

  const handleCopy = async (cmd: string) => {
    if (await env.copyCommand(cmd)) snack(t("desktop.env.copied_command"));
  };

  const handlePreferSandbox = async (preferSandbox: boolean) => {
    setSavingPref(true);
    await runAction(() => env.setWorkspaceVersions(preferSandbox, undefined), t("desktop.env.settings.version_saved"));
    setSavingPref(false);
  };

  const handleSaveVersion = (toolId: string, version: string) =>
    runAction(() => env.setWorkspaceVersions(undefined, { [toolId]: version }), t("desktop.env.settings.version_saved"));

  if (error) return <p className="error-text t-body-sm">{error}</p>;
  if (!status) return null;

  return (
    <div className="lsp-servers">
      <div className="lsp-head row">
        <p className="t-body-sm muted spacer">{status.untrusted ? t("desktop.lsp.untrusted") : t("desktop.env.settings.help")}</p>
        <Button small icon={mdiRefresh} disabled={env.loading} onClick={() => void recheck()}>
          {t("desktop.env.recheck")}
        </Button>
      </div>
      {(status.repoCode === "declined" || status.repoCode === "trusted") && (
        <p className="t-body-sm muted row">
          <span style={{ flex: 1 }}>
            {t(status.repoCode === "trusted" ? "desktop.lsp.code_state_trusted" : "desktop.lsp.code_state_declined", {
              files: status.repoCodeFiles.join(", "),
            })}
          </span>
          <Button
            small
            onClick={() =>
              void runAction(
                async () => {
                  await languageApi.trustLanguageCode({ workspace: dir, trusted: status.repoCode !== "trusted" });
                  void load();
                },
                t(status.repoCode !== "trusted" ? "desktop.lsp.code_trusted" : "desktop.lsp.code_declined"),
              )
            }
          >
            {t(status.repoCode === "trusted" ? "desktop.lsp.code_untrust" : "desktop.lsp.code_trust")}
          </Button>
        </p>
      )}
      {!env.unsupported ? (
        <div className="lsp-sandbox-row">
          <div className="lsp-sandbox-copy">
            <span className="t-body-md">{t("desktop.env.settings.prefer_sandbox")}</span>
            <span className="t-body-sm muted">{t("desktop.env.settings.prefer_sandbox_detail")}</span>
            {env.binDir && (
              <span className="t-body-sm muted mono">
                {t("desktop.env.settings.sandbox_paths", { binDir: env.binDir, toolsDir: env.toolsDir })}
              </span>
            )}
          </div>
          <Switch
            checked={env.preferSandbox}
            disabled={savingPref}
            label={t("desktop.env.settings.prefer_sandbox")}
            onChange={(v) => void handlePreferSandbox(v)}
          />
        </div>
      ) : (
        <p className="t-body-sm muted">{t("desktop.env.settings.unsupported")}</p>
      )}
      {env.error && <p className="error-text t-body-sm">{env.error}</p>}
      <ul className="lsp-list">
        {status.servers.map((s) => {
          const tool = findToolForLanguage(env.tools, s.language);
          return (
            <LanguageServerRow
              key={s.language}
              server={s}
              tool={tool}
              progress={tool ? env.installing[tool.id] : undefined}
              uninstalling={!!tool && uninstallingId === tool.id}
              unsupported={env.unsupported}
              onInstall={handleInstall}
              onUninstall={handleUninstall}
              onCopy={handleCopy}
              onRecheck={recheck}
              onRestart={(lang) =>
                runAction(
                  async () => {
                    await languageApi.restartLanguageServer({ workspace: dir, language: lang });
                    void load();
                  },
                  t("desktop.lsp.restarted", { language: lang }),
                )
              }
            />
          );
        })}
      </ul>
      <ToolchainList
        tools={env.tools}
        unsupported={env.unsupported}
        installing={env.installing}
        uninstallingId={uninstallingId}
        onInstall={handleInstall}
        onUninstall={handleUninstall}
        onCopy={handleCopy}
        onSaveVersion={handleSaveVersion}
      />
    </div>
  );
}
