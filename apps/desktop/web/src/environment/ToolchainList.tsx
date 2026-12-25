/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Workspace Toolchains & Versions list for Settings › Language Servers
// (.agents/specs/021-environment-toolchain.md; Implements: ENV-07).

import { useEffect, useState } from "react";
import {
  mdiCheck,
  mdiClose,
  mdiContentCopy,
  mdiDeleteOutline,
  mdiDownloadOutline,
  mdiLoading,
} from "@mdi/js";
import { Button, IconButton } from "@blitz/webui";
import {
  canSandboxInstall,
  kindLabel,
  mergeSupportedTools,
  phaseLabel,
  sourceLabel,
  statusLabel,
} from "./format";
import type { InstallProgress } from "./useEnvironment";
import { ToolSource, ToolStatus, type EnvironmentTool } from "../gen/blitz/v1/environment_pb";
import { t } from "../i18n";

/** Props for ToolchainList in Settings › Language Servers (Implements: ENV-07). */
export interface ToolchainListProps {
  tools: readonly EnvironmentTool[];
  unsupported: boolean;
  installing: Readonly<Record<string, InstallProgress>>;
  uninstallingId: string;
  onInstall: (tool: EnvironmentTool) => Promise<void>;
  onUninstall: (tool: EnvironmentTool) => Promise<void>;
  onCopy: (cmd: string) => Promise<void>;
  onSaveVersion: (toolId: string, version: string) => Promise<void>;
}

function ToolchainVersionControl({
  tool,
  onSaveVersion,
}: {
  tool: EnvironmentTool;
  onSaveVersion: (toolId: string, version: string) => Promise<void>;
}) {
  const [draft, setDraft] = useState(tool.pinnedVersion);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    setDraft(tool.pinnedVersion);
  }, [tool.pinnedVersion]);

  const trimmed = draft.trim();
  const dirty = trimmed !== tool.pinnedVersion;
  const label = tool.displayName || tool.id;

  const commit = async (next: string) => {
    setSaving(true);
    try {
      await onSaveVersion(tool.id, next);
    } finally {
      setSaving(false);
    }
  };

  const handleKeyDown = (key: string, preventDefault: () => void) => {
    if (key !== "Enter" || !dirty) return;
    preventDefault();
    void commit(trimmed);
  };

  return (
    <div className="env-version-control">
      <label className="env-version-label t-label-sm muted" htmlFor={`env-ver-${tool.id}`}>
        {t("desktop.env.settings.version_pin")}
      </label>
      <input
        id={`env-ver-${tool.id}`}
        type="text"
        className="input mono env-version-input"
        value={draft}
        placeholder={t("desktop.env.settings.version_placeholder")}
        aria-label={`${label} ${t("desktop.env.settings.version_pin")}`}
        spellCheck={false}
        disabled={saving}
        onChange={(e) => setDraft(e.target.value)}
        onKeyDown={(e) => handleKeyDown(e.key, () => e.preventDefault())}
      />
      <Button small variant="tonal" icon={mdiCheck} disabled={!dirty || saving} onClick={() => void commit(trimmed)}>
        {t("desktop.files.save")}
      </Button>
      {tool.pinnedVersion && (
        <IconButton
          small
          icon={mdiClose}
          label={`${t("desktop.env.settings.clear_pin")} (${label})`}
          disabled={saving}
          onClick={() => void commit("")}
        />
      )}
    </div>
  );
}

function ToolchainRowActions({
  tool,
  unsupported,
  progress,
  uninstalling,
  onInstall,
  onUninstall,
  onCopy,
}: {
  tool: EnvironmentTool;
  unsupported: boolean;
  progress?: InstallProgress;
  uninstalling: boolean;
  onInstall: (tool: EnvironmentTool) => Promise<void>;
  onUninstall: (tool: EnvironmentTool) => Promise<void>;
  onCopy: (cmd: string) => Promise<void>;
}) {
  const busy = !!progress || uninstalling;
  const label = tool.displayName || tool.id;
  const showInstall = !unsupported && canSandboxInstall(tool) && (tool.status !== ToolStatus.READY || !!progress);
  const showUninstall = !unsupported && tool.source === ToolSource.BLITZ_SANDBOX;

  return (
    <div className="lsp-actions">
      {showInstall && (
        <Button
          small
          variant="tonal"
          icon={progress ? mdiLoading : mdiDownloadOutline}
          iconSpin={!!progress}
          disabled={busy}
          aria-live="polite"
          onClick={() => void onInstall(tool)}
        >
          {progress ? phaseLabel(progress) : t("desktop.env.install_sandbox")}
        </Button>
      )}
      {tool.installCommand && (
        <IconButton
          small
          icon={mdiContentCopy}
          label={`${t("desktop.env.copy_command")}: ${label}`}
          onClick={() => void onCopy(tool.installCommand)}
        />
      )}
      {showUninstall && (
        <IconButton
          small
          icon={mdiDeleteOutline}
          label={`${t("desktop.env.uninstall")} ${label}`}
          disabled={busy}
          onClick={() => void onUninstall(tool)}
        />
      )}
    </div>
  );
}

function ToolchainRow({
  tool,
  unsupported,
  progress,
  uninstalling,
  onInstall,
  onUninstall,
  onCopy,
  onSaveVersion,
}: {
  tool: EnvironmentTool;
  unsupported: boolean;
  progress?: InstallProgress;
  uninstalling: boolean;
  onInstall: (tool: EnvironmentTool) => Promise<void>;
  onUninstall: (tool: EnvironmentTool) => Promise<void>;
  onCopy: (cmd: string) => Promise<void>;
  onSaveVersion: (toolId: string, version: string) => Promise<void>;
}) {
  const dotState =
    tool.status === ToolStatus.READY ? "ready" : tool.status === ToolStatus.VERSION_MISMATCH ? "starting" : "missing";
  const hasSource = tool.source !== ToolSource.NONE && tool.source !== ToolSource.UNSPECIFIED;

  return (
    <li className="env-toolchain-row" data-tool-id={tool.id}>
      <div className="env-toolchain-main">
        <span className={`lsp-dot lsp-${dotState}`} aria-hidden="true" />
        <div className="env-toolchain-info">
          <div className="env-toolchain-title-row">
            <span className="t-body-md env-toolchain-name">{tool.displayName || tool.id}</span>
            <span className="t-label-sm muted">{kindLabel(tool.kind)}</span>
            {tool.detectedInWorkspace && (
              <span className="chip static small env-detected-badge">{t("desktop.env.settings.detected_section")}</span>
            )}
            {hasSource && <span className="chip static small lsp-source">{sourceLabel(tool.source)}</span>}
          </div>
          <div className="env-toolchain-meta t-body-sm muted">
            <span>{progress ? phaseLabel(progress) : statusLabel(tool.status)}</span>
            {tool.installedVersion && (
              <span> · {t("desktop.env.installed_version", { version: tool.installedVersion })}</span>
            )}
            {tool.pinnedVersion && (
              <span>
                {" · "}
                {t("desktop.env.pinned_version", {
                  version: tool.pinnedVersion,
                  source: tool.pinSource || "workspace",
                })}
              </span>
            )}
            {tool.missingPrerequisite && (
              <span className="warn-text">
                {" · "}
                {t("desktop.env.missing_prerequisite", { tool: tool.missingPrerequisite })}
              </span>
            )}
          </div>
        </div>
        <ToolchainRowActions
          tool={tool}
          unsupported={unsupported}
          progress={progress}
          uninstalling={uninstalling}
          onInstall={onInstall}
          onUninstall={onUninstall}
          onCopy={onCopy}
        />
      </div>
      {!unsupported && <ToolchainVersionControl tool={tool} onSaveVersion={onSaveVersion} />}
    </li>
  );
}

/**
 * Lists all 8 Blitz-supported workspace toolchains with workspace-detected
 * badges, active versions, pin sources, and inline version overrides
 * (Implements: ENV-07).
 */
export function ToolchainList({
  tools,
  unsupported,
  installing,
  uninstallingId,
  onInstall,
  onUninstall,
  onCopy,
  onSaveVersion,
}: ToolchainListProps) {
  const allTools = mergeSupportedTools(tools);
  return (
    <div className="env-toolchains">
      <h4 className="t-title-sm env-toolchains-title">{t("desktop.env.title")}</h4>
      <ul className="env-toolchain-list">
        {allTools.map((tool) => (
          <ToolchainRow
            key={tool.id}
            tool={tool}
            unsupported={unsupported}
            progress={installing[tool.id]}
            uninstalling={uninstallingId === tool.id}
            onInstall={onInstall}
            onUninstall={onUninstall}
            onCopy={onCopy}
            onSaveVersion={onSaveVersion}
          />
        ))}
      </ul>
    </div>
  );
}
