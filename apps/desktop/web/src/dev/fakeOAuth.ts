/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: OAUTH-12, OAUTH-13, OAUTH-14

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError, type ServiceImpl } from "@connectrpc/connect";
import {
  OAuthConnectResponseSchema,
  OAuthProviderStatusSchema,
  type ConfigService,
  type OAuthProviderStatus,
} from "../gen/blitz/v1/config_pb";
import { fakeInvalid, sleep } from "./fakeHelpers";

type OAuthMethods = Pick<
  ServiceImpl<typeof ConfigService>,
  "listOAuthProviders" | "saveOAuthProvider" | "removeOAuthProvider" | "oAuthConnect" | "oAuthDisconnect"
>;

const OAUTH_SETTINGS_PATH = "~/.blitz/settings.toml";
const OAUTH_STORE_KIND = "keychain";
const VALID_OAUTH_ID = /^[a-z][a-z0-9_-]{0,63}$/;

interface OAuthRecord {
  id: string;
  displayName: string;
  preset: string;
  configured: boolean;
  hasClientId: boolean;
  hasClientSecret: boolean;
  authUrl: string;
  tokenUrl: string;
  revokeUrl: string;
  userInfoUrl: string;
  scopes: string[];
  pkce: boolean;
  redirectPort: number;
  connected: boolean;
  reauthRequired: boolean;
  account: string;
  grantedScopes: string[];
  usedByPlugins: string[];
  secretStoreKind: string;
  extraAuthParams: Record<string, string>;
  isCustom: boolean;
  updatedAt: bigint;
}

const BUILTIN_PRESETS: Readonly<Record<string, Omit<OAuthRecord, "configured" | "hasClientId" | "hasClientSecret" | "connected" | "reauthRequired" | "account" | "grantedScopes" | "usedByPlugins" | "updatedAt">>> = {
  google: {
    id: "google",
    displayName: "Google",
    preset: "google",
    authUrl: "https://accounts.google.com/o/oauth2/v2/auth",
    tokenUrl: "https://oauth2.googleapis.com/token",
    revokeUrl: "https://oauth2.googleapis.com/revoke",
    userInfoUrl: "https://openidconnect.googleapis.com/v1/userinfo",
    scopes: ["gmail.readonly", "userinfo.email"],
    pkce: true,
    redirectPort: 0,
    secretStoreKind: OAUTH_STORE_KIND,
    extraAuthParams: { access_type: "offline", prompt: "consent" },
    isCustom: false,
  },
  github: {
    id: "github",
    displayName: "GitHub",
    preset: "github",
    authUrl: "https://github.com/login/oauth/authorize",
    tokenUrl: "https://github.com/login/oauth/access_token",
    revokeUrl: "",
    userInfoUrl: "https://api.github.com/user",
    scopes: ["read:user", "repo"],
    pkce: true,
    redirectPort: 0,
    secretStoreKind: OAUTH_STORE_KIND,
    extraAuthParams: {},
    isCustom: false,
  },
  microsoft: {
    id: "microsoft",
    displayName: "Microsoft",
    preset: "microsoft",
    authUrl: "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
    tokenUrl: "https://login.microsoftonline.com/common/oauth2/v2.0/token",
    revokeUrl: "",
    userInfoUrl: "https://graph.microsoft.com/v1.0/me",
    scopes: ["offline_access", "User.Read"],
    pkce: true,
    redirectPort: 0,
    secretStoreKind: OAUTH_STORE_KIND,
    extraAuthParams: {},
    isCustom: false,
  },
  slack: {
    id: "slack",
    displayName: "Slack",
    preset: "slack",
    authUrl: "https://slack.com/oauth/v2/authorize",
    tokenUrl: "https://slack.com/api/oauth.v2.access",
    revokeUrl: "https://slack.com/api/auth.revoke",
    userInfoUrl: "https://slack.com/api/users.identity",
    scopes: ["channels:read", "users:read"],
    pkce: true,
    redirectPort: 0,
    secretStoreKind: OAUTH_STORE_KIND,
    extraAuthParams: {},
    isCustom: false,
  },
};

function defaultOAuthRecords(): OAuthRecord[] {
  const recent = BigInt(Math.floor(Date.now() / 1000) - 3600);
  return [
    {
      ...BUILTIN_PRESETS.google,
      scopes: [...BUILTIN_PRESETS.google.scopes],
      extraAuthParams: { ...BUILTIN_PRESETS.google.extraAuthParams },
      configured: true,
      hasClientId: true,
      hasClientSecret: true,
      connected: true,
      reauthRequired: false,
      account: "alex@shop.example",
      grantedScopes: ["gmail.readonly", "userinfo.email"],
      usedByPlugins: ["gmail"],
      updatedAt: recent,
    },
    {
      ...BUILTIN_PRESETS.github,
      scopes: [...BUILTIN_PRESETS.github.scopes],
      extraAuthParams: { ...BUILTIN_PRESETS.github.extraAuthParams },
      configured: true,
      hasClientId: true,
      hasClientSecret: true,
      connected: true,
      reauthRequired: false,
      account: "alex-dev",
      grantedScopes: ["read:user", "repo"],
      usedByPlugins: ["harness-kit"],
      updatedAt: recent,
    },
    {
      ...BUILTIN_PRESETS.microsoft,
      scopes: [...BUILTIN_PRESETS.microsoft.scopes],
      extraAuthParams: {},
      configured: false,
      hasClientId: false,
      hasClientSecret: false,
      connected: false,
      reauthRequired: false,
      account: "",
      grantedScopes: [],
      usedByPlugins: [],
      updatedAt: 0n,
    },
    {
      ...BUILTIN_PRESETS.slack,
      scopes: [...BUILTIN_PRESETS.slack.scopes],
      extraAuthParams: {},
      configured: true,
      hasClientId: true,
      hasClientSecret: false,
      connected: false,
      reauthRequired: true,
      account: "",
      grantedScopes: [],
      usedByPlugins: [],
      updatedAt: recent,
    },
  ];
}

function toStatus(r: OAuthRecord): OAuthProviderStatus {
  return create(OAuthProviderStatusSchema, {
    id: r.id,
    displayName: r.displayName,
    preset: r.preset,
    configured: r.configured,
    hasClientId: r.hasClientId,
    hasClientSecret: r.hasClientSecret,
    authUrl: r.authUrl,
    tokenUrl: r.tokenUrl,
    revokeUrl: r.revokeUrl,
    userInfoUrl: r.userInfoUrl,
    scopes: [...r.scopes],
    pkce: r.pkce,
    redirectPort: r.redirectPort,
    connected: r.connected,
    reauthRequired: r.reauthRequired,
    account: r.account,
    grantedScopes: [...r.grantedScopes],
    usedByPlugins: [...r.usedByPlugins],
    secretStoreKind: r.secretStoreKind,
    extraAuthParams: { ...r.extraAuthParams },
    isCustom: r.isCustom,
    updatedAt: r.updatedAt,
  });
}

/** Returns in-memory ConfigService OAuth 2.0 handlers with Google, GitHub, Microsoft, and Slack presets. */
export function fakeConfigOAuthHandlers(): OAuthMethods {
  const records = new Map<string, OAuthRecord>(defaultOAuthRecords().map((r) => [r.id, r]));

  return {
    listOAuthProviders: () => ({
      providers: [...records.values()].map(toStatus),
      secretStoreKind: OAUTH_STORE_KIND,
    }),

    saveOAuthProvider: ({ provider }) => {
      if (!provider) throw fakeInvalid("provider configuration is required");
      const id = provider.id.trim().toLowerCase();
      if (!VALID_OAUTH_ID.test(id)) {
        throw fakeInvalid(`OAuth provider ID ${JSON.stringify(provider.id)}: lowercase letters, digits, _ and -, starting with a letter`);
      }
      const existing = records.get(id);
      const presetKey = provider.preset.trim().toLowerCase() || (id in BUILTIN_PRESETS ? id : "");
      const preset = presetKey ? BUILTIN_PRESETS[presetKey] : undefined;
      const authUrl = provider.authUrl.trim() || existing?.authUrl || preset?.authUrl || "";
      const tokenUrl = provider.tokenUrl.trim() || existing?.tokenUrl || preset?.tokenUrl || "";
      if (!authUrl || !tokenUrl) {
        throw fakeInvalid("authorization URL and token URL are required");
      }
      const hasClientId = Boolean(provider.clientId.trim()) || Boolean(existing?.hasClientId);
      const hasClientSecret = Boolean(provider.clientSecret.trim()) || Boolean(existing?.hasClientSecret);
      const next: OAuthRecord = {
        id,
        displayName: provider.displayName.trim() || existing?.displayName || preset?.displayName || id,
        preset: preset ? preset.id : "",
        configured: hasClientId,
        hasClientId,
        hasClientSecret,
        authUrl,
        tokenUrl,
        revokeUrl: provider.revokeUrl.trim() || existing?.revokeUrl || preset?.revokeUrl || "",
        userInfoUrl: provider.userInfoUrl.trim() || existing?.userInfoUrl || preset?.userInfoUrl || "",
        scopes: provider.scopes.length > 0 ? [...provider.scopes] : [...(existing?.scopes ?? preset?.scopes ?? [])],
        pkce: provider.pkce ?? existing?.pkce ?? true,
        redirectPort: provider.redirectPort || existing?.redirectPort || 0,
        connected: existing?.connected ?? false,
        reauthRequired: existing?.reauthRequired ?? false,
        account: existing?.account ?? "",
        grantedScopes: [...(existing?.grantedScopes ?? [])],
        usedByPlugins: [...(existing?.usedByPlugins ?? [])],
        secretStoreKind: OAUTH_STORE_KIND,
        extraAuthParams: Object.keys(provider.extraAuthParams).length > 0 ? { ...provider.extraAuthParams } : { ...(existing?.extraAuthParams ?? {}) },
        isCustom: !preset,
        updatedAt: BigInt(Math.floor(Date.now() / 1000)),
      };
      records.set(id, next);
      return { provider: toStatus(next), path: OAUTH_SETTINGS_PATH };
    },

    removeOAuthProvider: ({ id }) => {
      const key = id.trim().toLowerCase();
      const existing = records.get(key);
      if (!existing) throw new ConnectError(`OAuth provider "${id}" not found`, Code.NotFound);
      const preset = BUILTIN_PRESETS[key];
      if (preset) {
        records.set(key, {
          ...preset,
          scopes: [...preset.scopes],
          extraAuthParams: { ...preset.extraAuthParams },
          configured: false,
          hasClientId: false,
          hasClientSecret: false,
          connected: false,
          reauthRequired: false,
          account: "",
          grantedScopes: [],
          usedByPlugins: [...existing.usedByPlugins],
          updatedAt: 0n,
        });
      } else {
        records.delete(key);
      }
      return { path: OAUTH_SETTINGS_PATH };
    },

    oAuthConnect: async function* ({ providerId, scopes }) {
      const key = providerId.trim().toLowerCase();
      const rec = records.get(key);
      if (!rec) throw new ConnectError(`OAuth provider "${providerId}" not found`, Code.NotFound);
      if (!rec.hasClientId) {
        throw new ConnectError(`OAuth provider "${rec.displayName}" requires a Client ID before connecting`, Code.FailedPrecondition);
      }
      const requestedScopes = [...new Set([...rec.scopes, ...scopes])];
      const authUrl = `${rec.authUrl}?client_id=blitz-fake-${rec.id}&response_type=code&scope=${encodeURIComponent(requestedScopes.join(" "))}&code_challenge_method=S256`;
      yield create(OAuthConnectResponseSchema, { authUrl, done: false });
      await sleep(150);
      rec.connected = true;
      rec.reauthRequired = false;
      rec.account = rec.account || (rec.id === "github" ? "alex-dev" : "alex@shop.example");
      rec.grantedScopes = requestedScopes;
      rec.updatedAt = BigInt(Math.floor(Date.now() / 1000));
      yield create(OAuthConnectResponseSchema, { authUrl, done: true, status: toStatus(rec) });
    },

    oAuthDisconnect: ({ providerId }) => {
      const key = providerId.trim().toLowerCase();
      const rec = records.get(key);
      if (!rec) throw new ConnectError(`OAuth provider "${providerId}" not found`, Code.NotFound);
      rec.connected = false;
      rec.reauthRequired = false;
      rec.account = "";
      rec.grantedScopes = [];
      rec.updatedAt = BigInt(Math.floor(Date.now() / 1000));
      return { status: toStatus(rec) };
    },
  };
}
