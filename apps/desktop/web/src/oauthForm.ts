/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: OAUTH-14

import { create } from "@bufbuild/protobuf";
import { OAuthProviderConfigInputSchema, type OAuthProviderConfigInput, type OAuthProviderStatus } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";

/** Visual connection state derived from an OAuthProviderStatus. */
export type OAuthStatusKind = "connected" | "reauth" | "needs_client_id" | "disconnected";

/** Form state for configuring a built-in OAuth preset or custom provider. */
export interface OAuthFormValues {
  id: string;
  displayName: string;
  authUrl: string;
  tokenUrl: string;
  clientId: string;
  clientSecret: string;
  scopesText: string;
  pkce: boolean;
  redirectPortText: string;
}

const providerIdPattern = /^[a-z0-9][a-z0-9_-]{0,31}$/;

/** Whether an OAuth provider ID matches the backend validation pattern. */
export function validOAuthProviderId(id: string): boolean {
  return providerIdPattern.test(id.trim());
}

/** Derives the display status category for a provider. */
export function oauthProviderState(
  p: Pick<OAuthProviderStatus, "connected" | "reauthRequired" | "configured" | "hasClientId">,
): OAuthStatusKind {
  if (p.reauthRequired) return "reauth";
  if (p.connected) return "connected";
  if (!p.configured && !p.hasClientId) return "needs_client_id";
  return "disconnected";
}

/** Formats the backing secrets store kind for display in the OAuth settings UI. */
export function formatSecretStoreKind(kind: string): string {
  switch (kind.trim().toLowerCase()) {
    case "keychain":
      return t("desktop.oauth.store_keychain");
    case "file":
      return t("desktop.oauth.store_file");
    case "memory":
      return t("desktop.oauth.store_memory");
    default:
      return kind.trim();
  }
}

/** Splits a space- or comma-separated scope string into deduplicated scope tokens. */
export function parseScopesInput(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(/[\s,]+/)) {
    const trimmed = part.trim();
    if (trimmed && !seen.has(trimmed)) {
      seen.add(trimmed);
      out.push(trimmed);
    }
  }
  return out;
}

/** Parses an optional redirect port string (empty/0 or 1024..65535). */
export function parseRedirectPort(raw: string): { port: number; error: string } {
  const trimmed = raw.trim();
  if (!trimmed || trimmed === "0") return { port: 0, error: "" };
  if (!/^\d+$/.test(trimmed)) return { port: 0, error: t("desktop.oauth.err_redirect_port") };
  const n = Number(trimmed);
  if (n < 1024 || n > 65535) return { port: 0, error: t("desktop.oauth.err_redirect_port") };
  return { port: n, error: "" };
}

function isHttpsUrl(raw: string): boolean {
  try {
    const parsed = new URL(raw.trim());
    return parsed.protocol === "https:" && parsed.hostname.length > 0;
  } catch {
    return false;
  }
}

/** Creates initial form values for either a new custom provider or editing an existing one. */
export function formValuesFromProvider(existing?: OAuthProviderStatus): OAuthFormValues {
  if (!existing) {
    return {
      id: "",
      displayName: "",
      authUrl: "",
      tokenUrl: "",
      clientId: "",
      clientSecret: "",
      scopesText: "",
      pkce: true,
      redirectPortText: "",
    };
  }
  return {
    id: existing.id,
    displayName: existing.displayName,
    authUrl: existing.authUrl,
    tokenUrl: existing.tokenUrl,
    clientId: "",
    clientSecret: "",
    scopesText: existing.scopes.join(" "),
    pkce: existing.pkce,
    redirectPortText: existing.redirectPort > 0 ? String(existing.redirectPort) : "",
  };
}

/** Validates the OAuth provider form and returns a localized error message or "". */
export function validateOAuthForm(
  values: OAuthFormValues,
  opts: { isNew: boolean; isCustom: boolean; existingIds: readonly string[] },
): string {
  const id = values.id.trim();
  if (!id) return t("desktop.oauth.err_id_required");
  if (!validOAuthProviderId(id)) return t("desktop.oauth.err_id_invalid");
  if (opts.isNew && opts.existingIds.includes(id)) return t("desktop.oauth.err_id_taken", { id });
  if (opts.isCustom || values.authUrl.trim() !== "") {
    if (!isHttpsUrl(values.authUrl)) return t("desktop.oauth.err_auth_url");
  }
  if (opts.isCustom || values.tokenUrl.trim() !== "") {
    if (!isHttpsUrl(values.tokenUrl)) return t("desktop.oauth.err_token_url");
  }
  return parseRedirectPort(values.redirectPortText).error;
}

/** Converts form values into the protobuf SaveOAuthProvider input payload. */
export function buildSaveProviderInput(
  values: OAuthFormValues,
  existing?: OAuthProviderStatus,
): OAuthProviderConfigInput {
  const { port } = parseRedirectPort(values.redirectPortText);
  return create(OAuthProviderConfigInputSchema, {
    id: values.id.trim(),
    displayName: values.displayName.trim(),
    preset: existing?.preset ?? "",
    authUrl: values.authUrl.trim(),
    tokenUrl: values.tokenUrl.trim(),
    revokeUrl: existing?.revokeUrl ?? "",
    userInfoUrl: existing?.userInfoUrl ?? "",
    clientId: values.clientId.trim(),
    clientSecret: values.clientSecret.trim(),
    scopes: parseScopesInput(values.scopesText),
    pkce: values.pkce,
    redirectPort: port,
  });
}
