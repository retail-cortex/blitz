/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: OAUTH-14

import { useCallback, useEffect, useRef, useState } from "react";
import { useSnackbar } from "@blitz/webui";
import { config } from "./api";
import { openURL } from "./desktop";
import { message } from "./errors";
import { configChanged } from "./events";
import type { OAuthProviderStatus } from "./gen/blitz/v1/config_pb";
import { t } from "./i18n";
import { buildSaveProviderInput, type OAuthFormValues } from "./oauthForm";

/** Active dialog mode for adding or editing an OAuth provider. */
export type OAuthEditTarget = { mode: "add" } | { mode: "edit"; provider: OAuthProviderStatus };

async function runOAuthConnectStream(
  provider: OAuthProviderStatus,
  signal: AbortSignal,
  onAuthUrl: (url: string) => void,
): Promise<OAuthProviderStatus | undefined> {
  let finalStatus: OAuthProviderStatus | undefined;
  for await (const ev of config.oAuthConnect({ providerId: provider.id, scopes: provider.scopes }, { signal })) {
    if (ev.authUrl) {
      onAuthUrl(ev.authUrl);
      void openURL(ev.authUrl);
    }
    if (ev.done) finalStatus = ev.status;
  }
  return finalStatus;
}

/** State and RPC actions for Settings › AI Providers › OAuth (Implements: OAUTH-14). */
export function useOAuthSettings() {
  const snack = useSnackbar();
  const [providers, setProviders] = useState<OAuthProviderStatus[]>([]);
  const [storeKind, setStoreKind] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [connectingId, setConnectingId] = useState("");
  const [authUrl, setAuthUrl] = useState("");
  const [disconnecting, setDisconnecting] = useState<OAuthProviderStatus | null>(null);
  const [editing, setEditing] = useState<OAuthEditTarget | null>(null);
  const abort = useRef<AbortController | null>(null);

  const load = useCallback(async () => {
    try {
      const res = await config.listOAuthProviders({});
      setProviders(res.providers);
      setStoreKind(res.secretStoreKind);
      setError("");
    } catch (e) {
      setError(message(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);
  useEffect(() => () => abort.current?.abort(), []);

  const connect = async (provider: OAuthProviderStatus) => {
    const ctl = new AbortController();
    abort.current = ctl;
    setConnectingId(provider.id);
    setAuthUrl("");
    setError("");
    try {
      const status = await runOAuthConnectStream(provider, ctl.signal, setAuthUrl);
      if (ctl.signal.aborted) return;
      snack(t("desktop.oauth.connected_snack", { name: status?.displayName || provider.displayName || provider.id }));
      configChanged({ dir: "" });
      await load();
    } catch (e) {
      if (!ctl.signal.aborted) setError(message(e));
    } finally {
      setConnectingId("");
      setAuthUrl("");
      abort.current = null;
    }
  };

  const runMutation = async (fn: () => Promise<string>) => {
    setBusy(true);
    setError("");
    try {
      snack(await fn());
      configChanged({ dir: "" });
      await load();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  };

  const confirmDisconnect = async () => {
    if (!disconnecting) return;
    const target = disconnecting;
    await runMutation(async () => {
      await config.oAuthDisconnect({ providerId: target.id });
      setDisconnecting(null);
      return t("desktop.oauth.disconnected_snack", { name: target.displayName || target.id });
    });
  };

  const saveProvider = async (values: OAuthFormValues) => {
    const existing = editing?.mode === "edit" ? editing.provider : undefined;
    await runMutation(async () => {
      const res = await config.saveOAuthProvider({ provider: buildSaveProviderInput(values, existing) });
      setEditing(null);
      const name = res.provider?.displayName || values.displayName.trim() || values.id.trim();
      return t("desktop.oauth.saved_snack", { name });
    });
  };

  const removeProvider = async () => {
    if (editing?.mode !== "edit") return;
    const target = editing.provider;
    await runMutation(async () => {
      await config.removeOAuthProvider({ id: target.id });
      setEditing(null);
      return t("desktop.oauth.removed_snack", { name: target.displayName || target.id });
    });
  };

  return {
    providers,
    storeKind,
    loading,
    error,
    busy,
    connectingId,
    authUrl,
    disconnecting,
    setDisconnecting,
    editing,
    setEditing,
    connect,
    cancelConnect: () => abort.current?.abort(),
    confirmDisconnect,
    saveProvider,
    removeProvider,
  };
}
