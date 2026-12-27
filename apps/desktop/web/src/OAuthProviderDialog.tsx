/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: OAUTH-14

import { useState } from "react";
import { createPortal } from "react-dom";
import { mdiAccountKeyOutline, mdiDeleteOutline, mdiLogoutVariant } from "@mdi/js";
import { Button, Dialog, Field, Switch } from "@blitz/webui";
import type { OAuthProviderStatus } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";
import { formValuesFromProvider, validateOAuthForm, type OAuthFormValues } from "./oauthForm";

type SetField = <K extends keyof OAuthFormValues>(key: K, value: OAuthFormValues[K]) => void;

function OAuthIdentityFields({
  values,
  isNew,
  busy,
  setField,
}: {
  values: OAuthFormValues;
  isNew: boolean;
  busy: boolean;
  setField: SetField;
}) {
  return (
    <>
      <Field label={t("desktop.oauth.field_id")} supporting={isNew ? t("desktop.oauth.field_id_help") : undefined}>
        {(id) => (
          <input
            id={id}
            className="input mono"
            value={values.id}
            disabled={!isNew || busy}
            placeholder={t("desktop.oauth.field_id_placeholder")}
            spellCheck={false}
            autoComplete="off"
            onChange={(e) => setField("id", e.target.value)}
          />
        )}
      </Field>
      <Field label={t("desktop.oauth.field_display_name")}>
        {(id) => (
          <input
            id={id}
            className="input"
            value={values.displayName}
            disabled={busy}
            placeholder={t("desktop.oauth.field_display_name_placeholder")}
            onChange={(e) => setField("displayName", e.target.value)}
          />
        )}
      </Field>
      <Field label={t("desktop.oauth.field_auth_url")}>
        {(id) => (
          <input
            id={id}
            className="input mono"
            value={values.authUrl}
            disabled={busy}
            placeholder={t("desktop.oauth.field_auth_url_placeholder")}
            spellCheck={false}
            onChange={(e) => setField("authUrl", e.target.value)}
          />
        )}
      </Field>
      <Field label={t("desktop.oauth.field_token_url")}>
        {(id) => (
          <input
            id={id}
            className="input mono"
            value={values.tokenUrl}
            disabled={busy}
            placeholder={t("desktop.oauth.field_token_url_placeholder")}
            spellCheck={false}
            onChange={(e) => setField("tokenUrl", e.target.value)}
          />
        )}
      </Field>
    </>
  );
}

function OAuthCredentialFields({
  values,
  existing,
  busy,
  setField,
}: {
  values: OAuthFormValues;
  existing?: OAuthProviderStatus;
  busy: boolean;
  setField: SetField;
}) {
  return (
    <>
      <Field
        label={t("desktop.oauth.field_client_id")}
        supporting={existing?.hasClientId ? t("desktop.oauth.field_client_id_configured") : undefined}
      >
        {(id) => (
          <input
            id={id}
            className="input mono"
            value={values.clientId}
            disabled={busy}
            placeholder={t("desktop.oauth.field_client_id_placeholder")}
            spellCheck={false}
            autoComplete="off"
            onChange={(e) => setField("clientId", e.target.value)}
          />
        )}
      </Field>
      <Field
        label={t("desktop.oauth.field_client_secret")}
        supporting={existing?.hasClientSecret ? t("desktop.oauth.field_client_secret_saved") : undefined}
      >
        {(id) => (
          <input
            id={id}
            className="input mono"
            type="password"
            value={values.clientSecret}
            disabled={busy}
            placeholder={t("desktop.oauth.field_client_secret_placeholder")}
            autoComplete="new-password"
            onChange={(e) => setField("clientSecret", e.target.value)}
          />
        )}
      </Field>
      <Field label={t("desktop.oauth.field_scopes")} supporting={t("desktop.oauth.field_scopes_help")}>
        {(id) => (
          <input
            id={id}
            className="input mono"
            value={values.scopesText}
            disabled={busy}
            placeholder={t("desktop.oauth.field_scopes_placeholder")}
            spellCheck={false}
            onChange={(e) => setField("scopesText", e.target.value)}
          />
        )}
      </Field>
      <div className="row" style={{ gap: 12 }}>
        <div className="stack spacer" style={{ gap: 2 }}>
          <span className="t-body-sm">{t("desktop.oauth.field_pkce")}</span>
          <span className="t-body-sm muted">{t("desktop.oauth.field_pkce_help")}</span>
        </div>
        <Switch label={t("desktop.oauth.field_pkce")} checked={values.pkce} disabled={busy} onChange={(on) => setField("pkce", on)} />
      </div>
      <Field label={t("desktop.oauth.field_redirect_port")} supporting={t("desktop.oauth.field_redirect_port_help")}>
        {(id) => (
          <input
            id={id}
            className="input mono"
            value={values.redirectPortText}
            disabled={busy}
            placeholder={t("desktop.oauth.field_redirect_port_placeholder")}
            inputMode="numeric"
            onChange={(e) => setField("redirectPortText", e.target.value)}
          />
        )}
      </Field>
    </>
  );
}

/** Confirmation dialog for disconnecting an OAuth provider and purging stored tokens. */
export function OAuthDisconnectDialog({
  provider,
  busy,
  onClose,
  onConfirm,
}: {
  provider: OAuthProviderStatus;
  busy: boolean;
  onClose: () => void;
  onConfirm: () => void;
}) {
  const name = provider.displayName || provider.id;
  return createPortal(
    <Dialog
      title={t("desktop.oauth.disconnect_title", { name })}
      icon={mdiLogoutVariant}
      onClose={onClose}
      footer={
        <>
          <Button disabled={busy} onClick={onClose}>
            {t("desktop.cancel")}
          </Button>
          <Button variant="filled" danger disabled={busy} onClick={onConfirm}>
            {t("desktop.oauth.disconnect_confirm")}
          </Button>
        </>
      }
    >
      <p className="t-body-sm">{t("desktop.oauth.disconnect_body", { name })}</p>
    </Dialog>,
    document.body,
  );
}

/** Modal dialog for configuring a built-in OAuth preset or adding/editing a custom provider. */
export function OAuthProviderDialog({
  existing,
  existingIds,
  busy,
  onClose,
  onSave,
  onRemove,
}: {
  existing?: OAuthProviderStatus;
  existingIds: readonly string[];
  busy: boolean;
  onClose: () => void;
  onSave: (values: OAuthFormValues) => void;
  onRemove?: () => void;
}) {
  const isNew = !existing;
  const isCustom = isNew || existing.isCustom;
  const [values, setValues] = useState<OAuthFormValues>(() => formValuesFromProvider(existing));
  const [error, setError] = useState("");
  const setField: SetField = (key, value) => {
    setValues((cur) => ({ ...cur, [key]: value }));
    if (error) setError("");
  };

  const handleSave = () => {
    const problem = validateOAuthForm(values, { isNew, isCustom, existingIds });
    if (problem) {
      setError(problem);
      return;
    }
    onSave(values);
  };

  const title = isNew
    ? t("desktop.oauth.dialog_add_title")
    : t("desktop.oauth.dialog_edit_title", { name: existing.displayName || existing.id });

  return createPortal(
    <Dialog
      title={title}
      icon={mdiAccountKeyOutline}
      wide
      onClose={onClose}
      footer={
        <>
          {existing?.isCustom && onRemove && (
            <Button danger icon={mdiDeleteOutline} disabled={busy} onClick={onRemove}>
              {t("desktop.oauth.remove")}
            </Button>
          )}
          <span className="spacer" />
          <Button disabled={busy} onClick={onClose}>
            {t("desktop.cancel")}
          </Button>
          <Button variant="filled" disabled={busy} onClick={handleSave}>
            {t("desktop.oauth.save")}
          </Button>
        </>
      }
    >
      <div className="stack" style={{ gap: 10 }}>
        {error && <p className="error-text t-body-sm">{error}</p>}
        <OAuthIdentityFields values={values} isNew={isNew} busy={busy} setField={setField} />
        <OAuthCredentialFields values={values} existing={existing} busy={busy} setField={setField} />
      </div>
    </Dialog>,
    document.body,
  );
}
