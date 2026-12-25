/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Dismissible Environment setup card for the initial empty chat view
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-05).

import { useEffect, useState } from "react";
import {
  mdiClose,
  mdiCogOutline,
  mdiContentCopy,
  mdiDownloadOutline,
  mdiLoading,
  mdiWrenchOutline,
} from "@mdi/js";
import { Button, Icon, IconButton, useSnackbar } from "@blitz/webui";
import {
  canSandboxInstall,
  dismissEnvironmentCard,
  isEnvironmentCardDismissed,
  missingDetectedTools,
  phaseLabel,
} from "./environment/format";
import { useEnvironment, type InstallProgress } from "./environment/useEnvironment";
import { message } from "./errors";
import { openSettings } from "./events";
import { ToolStatus, type EnvironmentTool } from "./gen/blitz/v1/environment_pb";
import { t, tn } from "./i18n";

function toolDetail(tool: EnvironmentTool): string {
  if (tool.status === ToolStatus.VERSION_MISMATCH) {
    return t("desktop.env.version_mismatch_detail", {
      installed: tool.installedVersion || "?",
      pinned: tool.pinnedVersion || "?",
    });
  }
  if (tool.pinnedVersion) {
    return t("desktop.env.pinned_version", {
      version: tool.pinnedVersion,
      source: tool.pinSource || "workspace",
    });
  }
  return "";
}

function EnvironmentToolRow({
  tool,
  progress,
  installingAll,
  onInstall,
  onCopy,
}: {
  tool: EnvironmentTool;
  progress?: InstallProgress;
  installingAll: boolean;
  onInstall: (tool: EnvironmentTool) => Promise<void>;
  onCopy: (tool: EnvironmentTool) => Promise<void>;
}) {
  const detail = toolDetail(tool);
  return (
    <li className="env-card-row">
      <div className="env-card-info">
        <span className="t-body-md env-card-name">{tool.displayName || tool.id}</span>
        {detail && <span className="t-body-sm muted">{detail}</span>}
        {tool.missingPrerequisite && (
          <span className="t-body-sm warn-text">
            {t("desktop.env.missing_prerequisite", { tool: tool.missingPrerequisite })}
          </span>
        )}
      </div>
      <div className="env-card-actions">
        {canSandboxInstall(tool) && (
          <Button
            small
            variant="tonal"
            icon={progress ? mdiLoading : mdiDownloadOutline}
            iconSpin={!!progress}
            disabled={!!progress || installingAll}
            aria-live="polite"
            onClick={() => void onInstall(tool)}
          >
            {progress ? phaseLabel(progress) : t("desktop.env.install_sandbox")}
          </Button>
        )}
        {tool.installCommand && (
          <Button small icon={mdiContentCopy} title={tool.installCommand} onClick={() => void onCopy(tool)}>
            {t("desktop.env.copy_command")}
          </Button>
        )}
      </div>
    </li>
  );
}

/**
 * Dismissible setup card shown on the initial empty chat view when workspace-
 * detected language servers or runtimes are missing or version-mismatched
 * (Implements: ENV-05).
 */
export function EnvironmentCard({ dir }: { dir: string }) {
  const snack = useSnackbar();
  const { tools, unsupported, installing, installTool, copyCommand } = useEnvironment(dir);
  const [dismissed, setDismissed] = useState(() => isEnvironmentCardDismissed(dir));
  const [installingAll, setInstallingAll] = useState(false);

  useEffect(() => {
    setDismissed(isEnvironmentCardDismissed(dir));
  }, [dir]);

  const missing = missingDetectedTools(tools);
  if (!dir || unsupported || dismissed || missing.length === 0) return null;

  const installable = missing.filter(canSandboxInstall);
  const anyInstalling = installingAll || Object.keys(installing).length > 0;

  const handleInstall = async (tool: EnvironmentTool) => {
    try {
      const res = await installTool(tool.id, tool.pinnedVersion || undefined);
      if (res) snack(t("desktop.env.installed_toast", { tool: tool.displayName || tool.id }));
    } catch (e) {
      snack(t("desktop.env.install_failed", { tool: tool.displayName || tool.id, error: message(e) }), { error: true });
    }
  };

  const handleInstallAll = async () => {
    setInstallingAll(true);
    try {
      for (const tool of installable) await handleInstall(tool);
    } finally {
      setInstallingAll(false);
    }
  };

  const handleCopy = async (tool: EnvironmentTool) => {
    if (await copyCommand(tool.installCommand)) snack(t("desktop.env.copied_command"));
  };

  return (
    <section className="card env-card" aria-label={t("desktop.env.card.title")}>
      <div className="env-card-head">
        <Icon path={mdiWrenchOutline} size="sm" />
        <div className="env-card-titles">
          <h3 className="t-title-sm">{t("desktop.env.card.title")}</h3>
          <p className="t-body-sm muted">{tn("desktop.env.card.subtitle", missing.length)}</p>
        </div>
        <IconButton
          small
          icon={mdiClose}
          label={t("desktop.env.dismiss")}
          onClick={() => {
            dismissEnvironmentCard(dir);
            setDismissed(true);
          }}
        />
      </div>
      <ul className="env-card-list">
        {missing.map((tool) => (
          <EnvironmentToolRow
            key={tool.id}
            tool={tool}
            progress={installing[tool.id]}
            installingAll={installingAll}
            onInstall={handleInstall}
            onCopy={handleCopy}
          />
        ))}
      </ul>
      <div className="env-card-foot">
        {installable.length > 1 && (
          <Button
            small
            variant="tonal"
            icon={installingAll ? mdiLoading : mdiDownloadOutline}
            iconSpin={installingAll}
            disabled={anyInstalling}
            onClick={() => void handleInstallAll()}
          >
            {installingAll ? t("desktop.env.installing") : t("desktop.env.card.install_all")}
          </Button>
        )}
        <Button small icon={mdiCogOutline} onClick={() => openSettings({ section: "language-servers", scope: dir })}>
          {t("desktop.env.card.configure")}
        </Button>
      </div>
    </section>
  );
}
