/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Settings › AI Providers › OAuth (spec_022_oauth_providers; Implements: OAUTH-14).

import { useState } from "react";
import {
  mdiAccountKeyOutline,
  mdiAlertCircleOutline,
  mdiCheckCircleOutline,
  mdiHelpCircleOutline,
  mdiLinkVariantOff,
  mdiLoginVariant,
  mdiLogoutVariant,
  mdiOpenInNew,
  mdiPlus,
  mdiRefresh,
  mdiTuneVariant,
} from "@mdi/js";
import { Button, Chip, Dialog, Icon, IconButton } from "@blitz/webui";
import { openURL } from "./desktop";
import type { OAuthProviderStatus } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";
import { formatSecretStoreKind, oauthProviderState, type OAuthStatusKind } from "./oauthForm";
import { OAuthDisconnectDialog, OAuthProviderDialog } from "./OAuthProviderDialog";
import { useOAuthSettings } from "./useOAuthSettings";

function OAuthStatusChip({ state }: { state: OAuthStatusKind }) {
  switch (state) {
    case "connected":
      return (
        <Chip className="static" icon={mdiCheckCircleOutline} selected>
          {t("desktop.oauth.status_connected")}
        </Chip>
      );
    case "reauth":
      return (
        <Chip className="static" icon={mdiAlertCircleOutline} tone="warn">
          {t("desktop.oauth.status_reauth")}
        </Chip>
      );
    case "needs_client_id":
      return (
        <Chip className="static" icon={mdiAlertCircleOutline} tone="warn">
          {t("desktop.oauth.status_needs_client_id")}
        </Chip>
      );
    default:
      return (
        <Chip className="static" icon={mdiLinkVariantOff}>
          {t("desktop.oauth.status_disconnected")}
        </Chip>
      );
  }
}

function OAuthProviderMeta({ provider }: { provider: OAuthProviderStatus }) {
  const hasGranted = provider.connected && provider.grantedScopes.length > 0;
  const scopes = hasGranted ? provider.grantedScopes : provider.scopes;
  const scopesLabel = hasGranted ? t("desktop.oauth.granted_scopes") : t("desktop.oauth.default_scopes");
  const storeText = formatSecretStoreKind(provider.secretStoreKind);

  return (
    <div className="stack" style={{ gap: 4 }}>
      {provider.account && <span className="t-body-sm">{t("desktop.oauth.account", { account: provider.account })}</span>}
      {scopes.length > 0 && (
        <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
          <span className="t-label muted">{scopesLabel}</span>
          <code className="t-body-sm mono">{scopes.join(", ")}</code>
        </div>
      )}
      {provider.usedByPlugins.length > 0 && (
        <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
          <span className="t-label muted">{t("desktop.oauth.used_by_plugins")}</span>
          {provider.usedByPlugins.map((plugin) => (
            <Chip key={plugin} className="static">
              {plugin}
            </Chip>
          ))}
        </div>
      )}
      {storeText && <span className="t-body-sm muted">{t("desktop.oauth.store_badge", { store: storeText })}</span>}
    </div>
  );
}

function OAuthCardActions({
  state,
  busy,
  connecting,
  onConnect,
  onCancelConnect,
  onDisconnect,
  onConfigure,
}: {
  state: OAuthStatusKind;
  busy: boolean;
  connecting: boolean;
  onConnect: () => void;
  onCancelConnect: () => void;
  onDisconnect: () => void;
  onConfigure: () => void;
}) {
  if (connecting) {
    return (
      <Button small onClick={onCancelConnect}>
        {t("desktop.cancel")}
      </Button>
    );
  }
  return (
    <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
      {state === "connected" ? (
        <>
          <Button small icon={mdiRefresh} disabled={busy} onClick={onConnect}>
            {t("desktop.oauth.reconnect")}
          </Button>
          <Button small icon={mdiLogoutVariant} danger disabled={busy} onClick={onDisconnect}>
            {t("desktop.oauth.disconnect")}
          </Button>
        </>
      ) : (
        <>
          <Button small variant="filled" icon={mdiLoginVariant} disabled={busy || state === "needs_client_id"} onClick={onConnect}>
            {state === "reauth" ? t("desktop.oauth.reconnect") : t("desktop.oauth.connect")}
          </Button>
          {state === "reauth" && (
            <Button small icon={mdiLogoutVariant} danger disabled={busy} onClick={onDisconnect}>
              {t("desktop.oauth.disconnect")}
            </Button>
          )}
        </>
      )}
      <Button small icon={mdiTuneVariant} disabled={busy} onClick={onConfigure}>
        {t("desktop.oauth.configure")}
      </Button>
    </div>
  );
}

function oauthProviderHelpText(provider: OAuthProviderStatus): string {
  switch (provider.preset || provider.id) {
    case "google":
      return t("desktop.oauth.help_google");
    case "github":
      return t("desktop.oauth.help_github");
    case "microsoft":
      return t("desktop.oauth.help_microsoft");
    case "slack":
      return t("desktop.oauth.help_slack");
    default:
      return t("desktop.oauth.help_custom");
  }
}

function OAuthProviderHelpDialog({
  provider,
  onClose,
}: {
  provider: OAuthProviderStatus;
  onClose: () => void;
}) {
  const name = provider.displayName || provider.id;
  const helpText = oauthProviderHelpText(provider);
  return (
    <Dialog
      title={t("desktop.oauth.help_title", { name })}
      icon={mdiHelpCircleOutline}
      onClose={onClose}
      footer={
        <Button variant="filled" onClick={onClose}>
          {t("desktop.close")}
        </Button>
      }
    >
      <div className="stack" style={{ gap: 12 }}>
        <p className="t-body-sm" style={{ margin: 0, lineHeight: 1.5 }}>
          {helpText}
        </p>
        {provider.preset === "google" || provider.id === "google" ? (
          <div className="callout t-body-sm muted">
            <ol style={{ margin: "4px 0 0 18px", padding: 0 }}>
              <li>{t("desktop.oauth.help_google_step1")}</li>
              <li>{t("desktop.oauth.help_google_step2")}</li>
              <li>{t("desktop.oauth.help_google_step3")}</li>
              <li>{t("desktop.oauth.help_google_step4")}</li>
            </ol>
          </div>
        ) : provider.preset === "github" || provider.id === "github" ? (
          <div className="callout t-body-sm muted">
            <ol style={{ margin: "4px 0 0 18px", padding: 0 }}>
              <li>{t("desktop.oauth.help_github_step1")}</li>
              <li>{t("desktop.oauth.help_github_step2")}</li>
              <li>{t("desktop.oauth.help_github_step3")}</li>
            </ol>
          </div>
        ) : provider.preset === "slack" || provider.id === "slack" ? (
          <div className="callout t-body-sm muted">
            <ol style={{ margin: "4px 0 0 18px", padding: 0 }}>
              <li>{t("desktop.oauth.help_slack_step1")}</li>
              <li>{t("desktop.oauth.help_slack_step2")}</li>
            </ol>
          </div>
        ) : null}
      </div>
    </Dialog>
  );
}

function OAuthProviderCard({
  provider,
  busy,
  connecting,
  authUrl,
  onConnect,
  onCancelConnect,
  onDisconnect,
  onConfigure,
  onHelp,
}: {
  provider: OAuthProviderStatus;
  busy: boolean;
  connecting: boolean;
  authUrl: string;
  onConnect: () => void;
  onCancelConnect: () => void;
  onDisconnect: () => void;
  onConfigure: () => void;
  onHelp: () => void;
}) {
  const state = oauthProviderState(provider);
  return (
    <div className="signin-card" data-oauth-provider={provider.id}>
      <div className="row signin-head" style={{ flexWrap: "wrap" }}>
        <Icon path={mdiAccountKeyOutline} size="sm" className={state === "connected" ? "signin-ok" : "muted"} />
        <div className="row" style={{ gap: 6, flexWrap: "wrap", alignItems: "center" }}>
          <strong className="t-title-sm">{provider.displayName || provider.id}</strong>
          <code className="t-body-sm muted">{provider.id}</code>
          <OAuthStatusChip state={state} />
          <IconButton
            icon={mdiHelpCircleOutline}
            label={t("desktop.oauth.help_button")}
            title={oauthProviderHelpText(provider)}
            small
            onClick={onHelp}
          />
        </div>
        <span className="spacer" />
        <OAuthCardActions
          state={state}
          busy={busy}
          connecting={connecting}
          onConnect={onConnect}
          onCancelConnect={onCancelConnect}
          onDisconnect={onDisconnect}
          onConfigure={onConfigure}
        />
      </div>
      <OAuthProviderMeta provider={provider} />
      {connecting && (
        <div className="signin-progress">
          <div className="progress" role="progressbar" aria-label={t("desktop.oauth.waiting")} />
          <p className="t-body-sm">{t("desktop.oauth.waiting")}</p>
          {authUrl && (
            <Button small icon={mdiOpenInNew} onClick={() => void openURL(authUrl)}>
              {t("desktop.oauth.open_page")}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}

function OAuthProviderList({
  title,
  emptyText,
  providers,
  busy,
  connectingId,
  authUrl,
  onConnect,
  onCancelConnect,
  onDisconnect,
  onConfigure,
  onHelp,
}: {
  title: string;
  emptyText?: string;
  providers: readonly OAuthProviderStatus[];
  busy: boolean;
  connectingId: string;
  authUrl: string;
  onConnect: (p: OAuthProviderStatus) => void;
  onCancelConnect: () => void;
  onDisconnect: (p: OAuthProviderStatus) => void;
  onConfigure: (p: OAuthProviderStatus) => void;
  onHelp: (p: OAuthProviderStatus) => void;
}) {
  return (
    <section className="stack" style={{ gap: 8 }}>
      <span className="t-title-sm">{title}</span>
      {providers.length === 0 && emptyText ? (
        <p className="t-body-sm muted">{emptyText}</p>
      ) : (
        <div className="stack" style={{ gap: 10 }}>
          {providers.map((p) => (
            <OAuthProviderCard
              key={p.id}
              provider={p}
              busy={busy}
              connecting={connectingId === p.id}
              authUrl={connectingId === p.id ? authUrl : ""}
              onConnect={() => onConnect(p)}
              onCancelConnect={onCancelConnect}
              onDisconnect={() => onDisconnect(p)}
              onConfigure={() => onConfigure(p)}
              onHelp={() => onHelp(p)}
            />
          ))}
        </div>
      )}
    </section>
  );
}

/**
 * Settings › AI Providers › OAuth (spec_022_oauth_providers; Implements: OAUTH-14):
 * lists built-in OAuth 2.0 presets and custom providers, launches authorization flows
 * strictly in the system browser via `openURL`, and manages provider settings and disconnections.
 */
export function OAuthSettings() {
  const s = useOAuthSettings();
  const [helpProvider, setHelpProvider] = useState<OAuthProviderStatus | null>(null);
  if (s.loading && s.providers.length === 0 && !s.error) {
    return <p className="muted">{t("desktop.checking")}</p>;
  }

  const builtins = s.providers.filter((p) => !p.isCustom);
  const customs = s.providers.filter((p) => p.isCustom);
  const storeDisplay = formatSecretStoreKind(s.storeKind);
  const isBusy = s.busy || s.connectingId !== "";

  return (
    <div className="stack oauth-settings" style={{ gap: 16 }}>
      <div className="row" style={{ gap: 12, alignItems: "flex-start" }}>
        <p className="t-body-sm muted spacer" style={{ margin: 0 }}>
          {t("desktop.oauth.intro")}
          {storeDisplay && ` ${t("desktop.oauth.store_note", { store: storeDisplay })}`}
        </p>
        <Button small variant="tonal" icon={mdiPlus} disabled={isBusy} onClick={() => s.setEditing({ mode: "add" })}>
          {t("desktop.oauth.add_custom")}
        </Button>
      </div>

      {s.error && <p className="error-text t-body-sm">{s.error}</p>}

      {builtins.length > 0 && (
        <OAuthProviderList
          title={t("desktop.oauth.builtin_heading")}
          providers={builtins}
          busy={isBusy}
          connectingId={s.connectingId}
          authUrl={s.authUrl}
          onConnect={(p) => void s.connect(p)}
          onCancelConnect={s.cancelConnect}
          onDisconnect={s.setDisconnecting}
          onConfigure={(p) => s.setEditing({ mode: "edit", provider: p })}
          onHelp={(p) => setHelpProvider(p)}
        />
      )}

      <OAuthProviderList
        title={t("desktop.oauth.custom_heading")}
        emptyText={t("desktop.oauth.custom_none")}
        providers={customs}
        busy={isBusy}
        connectingId={s.connectingId}
        authUrl={s.authUrl}
        onConnect={(p) => void s.connect(p)}
        onCancelConnect={s.cancelConnect}
        onDisconnect={s.setDisconnecting}
        onConfigure={(p) => s.setEditing({ mode: "edit", provider: p })}
        onHelp={(p) => setHelpProvider(p)}
      />

      {s.disconnecting && (
        <OAuthDisconnectDialog
          provider={s.disconnecting}
          busy={s.busy}
          onClose={() => s.setDisconnecting(null)}
          onConfirm={() => void s.confirmDisconnect()}
        />
      )}

      {s.editing && (
        <OAuthProviderDialog
          existing={s.editing.mode === "edit" ? s.editing.provider : undefined}
          existingIds={s.providers.map((p) => p.id)}
          busy={s.busy}
          onClose={() => s.setEditing(null)}
          onSave={(values) => void s.saveProvider(values)}
          onRemove={s.editing.mode === "edit" && s.editing.provider.isCustom ? () => void s.removeProvider() : undefined}
        />
      )}

      {helpProvider && (
        <OAuthProviderHelpDialog
          provider={helpProvider}
          onClose={() => setHelpProvider(null)}
        />
      )}
    </div>
  );
}
