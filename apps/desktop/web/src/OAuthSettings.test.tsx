/*
 * Copyright (c) 2026 Ryan McGuinness
 * SPDX-License-Identifier: LicenseRef-MITNC-1.0
 */

// Implements: OAUTH-14

import { create } from "@bufbuild/protobuf";
import { createRouterTransport } from "@connectrpc/connect";
import { Window } from "happy-dom";
import { act } from "react";
import type { Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import {
  ConfigService,
  OAuthConnectResponseSchema,
  OAuthProviderStatusSchema,
  type OAuthProviderConfigInput,
  type OAuthProviderStatus,
} from "./gen/blitz/v1/config_pb";

const win = new Window({ url: "http://localhost/" });
win.document.write("<!doctype html><html><head></head><body></body></html>");

let setTransport: typeof import("./api").setTransport;
let OAuthSettings: typeof import("./OAuthSettings").OAuthSettings;
let oauthForm: typeof import("./oauthForm");
let SnackbarProvider: typeof import("@blitz/webui").SnackbarProvider;
let createRoot: typeof import("react-dom/client").createRoot;

const domGlobalNames = [
  "window", "document", "navigator", "Node", "Element", "HTMLElement",
  "HTMLButtonElement", "HTMLInputElement", "Text", "DocumentFragment",
  "MutationObserver", "ResizeObserver", "Event", "MouseEvent",
  "KeyboardEvent", "FocusEvent", "CustomEvent", "getComputedStyle",
] as const;

let openUrlCalls: string[] = [];

beforeAll(async () => {
  const w = win as unknown as Record<string, unknown>;
  w.blitzElectron = {
    methods: ["OpenURL"],
    call: vi.fn(async (method: string, url: string) => {
      if (method === "OpenURL") openUrlCalls.push(url);
    }),
    on: () => () => {},
  };
  for (const name of domGlobalNames) {
    const v = w[name];
    if (v !== undefined) {
      vi.stubGlobal(name, typeof v === "function" && /^[a-z]/.test(name) ? (v as (...a: unknown[]) => unknown).bind(win) : v);
    }
  }
  vi.stubGlobal("requestAnimationFrame", (f: () => void) => setTimeout(f, 0));
  vi.stubGlobal("cancelAnimationFrame", (id: number) => clearTimeout(id));
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  ({ setTransport } = await import("./api"));
  ({ OAuthSettings } = await import("./OAuthSettings"));
  oauthForm = await import("./oauthForm");
  ({ SnackbarProvider } = await import("@blitz/webui"));
  ({ createRoot } = await import("react-dom/client"));
}, 60_000);

afterAll(() => {
  vi.unstubAllGlobals();
  void win.happyDOM.close();
});

let root: Root | undefined;
let host: HTMLDivElement | undefined;

afterEach(async () => {
  openUrlCalls = [];
  await act(async () => {
    root?.unmount();
    await new Promise<void>((r) => setTimeout(r, 10));
  });
  host?.remove();
  root = host = undefined;
});

function setInputValue(el: HTMLInputElement, val: string) {
  Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, val);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

async function clickAndFlush(el: HTMLElement, delayMs = 20) {
  await act(async () => {
    el.click();
    await new Promise<void>((r) => setTimeout(r, delayMs));
  });
}

function findButton(scope: ParentNode, text: string): HTMLButtonElement {
  const btn = [...scope.querySelectorAll<HTMLButtonElement>("button")].find((b) => b.textContent?.includes(text));
  expect(btn).toBeDefined();
  return btn!;
}

async function renderOAuthSettings(): Promise<HTMLDivElement> {
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await act(async () => {
    root!.render(
      <SnackbarProvider>
        <OAuthSettings />
      </SnackbarProvider>,
    );
    await new Promise<void>((r) => setTimeout(r, 30));
  });
  return host;
}

function sampleProviders(): OAuthProviderStatus[] {
  return [
    create(OAuthProviderStatusSchema, {
      id: "google",
      displayName: "Google",
      preset: "google",
      configured: true,
      hasClientId: true,
      hasClientSecret: true,
      authUrl: "https://accounts.google.com/o/oauth2/v2/auth",
      tokenUrl: "https://oauth2.googleapis.com/token",
      scopes: ["gmail.readonly"],
      pkce: true,
      connected: true,
      account: "alice@example.com",
      grantedScopes: ["gmail.readonly", "userinfo.email"],
      usedByPlugins: ["gmail-sync"],
      secretStoreKind: "keychain",
      isCustom: false,
    }),
    create(OAuthProviderStatusSchema, {
      id: "github",
      displayName: "GitHub",
      preset: "github",
      configured: true,
      hasClientId: true,
      authUrl: "https://github.com/login/oauth/authorize",
      tokenUrl: "https://github.com/login/oauth/access_token",
      scopes: ["read:user", "repo"],
      pkce: true,
      connected: false,
      reauthRequired: true,
      usedByPlugins: ["pr-bot"],
      secretStoreKind: "keychain",
      isCustom: false,
    }),
    create(OAuthProviderStatusSchema, {
      id: "microsoft",
      displayName: "Microsoft",
      preset: "microsoft",
      configured: false,
      hasClientId: false,
      authUrl: "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
      tokenUrl: "https://login.microsoftonline.com/common/oauth2/v2.0/token",
      scopes: ["offline_access", "User.Read"],
      pkce: true,
      connected: false,
      secretStoreKind: "keychain",
      isCustom: false,
    }),
    create(OAuthProviderStatusSchema, {
      id: "slack",
      displayName: "Slack",
      preset: "slack",
      configured: true,
      hasClientId: true,
      authUrl: "https://slack.com/oauth/v2/authorize",
      tokenUrl: "https://slack.com/api/oauth.v2.access",
      scopes: ["users:read"],
      pkce: true,
      connected: false,
      secretStoreKind: "file",
      isCustom: false,
    }),
    create(OAuthProviderStatusSchema, {
      id: "acme_idp",
      displayName: "Acme IdP",
      configured: true,
      hasClientId: true,
      hasClientSecret: true,
      authUrl: "https://idp.acme.example/oauth/authorize",
      tokenUrl: "https://idp.acme.example/oauth/token",
      scopes: ["openid", "profile"],
      pkce: true,
      redirectPort: 8400,
      connected: false,
      secretStoreKind: "keychain",
      isCustom: true,
    }),
  ];
}

describe("oauthForm pure helpers (OAUTH-14)", () => {
  it.each([
    { input: { connected: true, reauthRequired: false, configured: true, hasClientId: true }, want: "connected" },
    { input: { connected: false, reauthRequired: true, configured: true, hasClientId: true }, want: "reauth" },
    { input: { connected: true, reauthRequired: true, configured: true, hasClientId: true }, want: "reauth" },
    { input: { connected: false, reauthRequired: false, configured: false, hasClientId: false }, want: "needs_client_id" },
    { input: { connected: false, reauthRequired: false, configured: true, hasClientId: true }, want: "disconnected" },
  ])("derives $want state", ({ input, want }) => {
    expect(oauthForm.oauthProviderState(input)).toBe(want);
  });

  it.each([
    { id: "google", want: true },
    { id: "my_idp-01", want: true },
    { id: "", want: false },
    { id: "BadCase", want: false },
    { id: "-leading-dash", want: false },
    { id: "a".repeat(33), want: false },
  ])("validates provider ID $id -> $want", ({ id, want }) => {
    expect(oauthForm.validOAuthProviderId(id)).toBe(want);
  });

  it.each([
    { raw: "read:user, repo  email", want: ["read:user", "repo", "email"] },
    { raw: "a, a b", want: ["a", "b"] },
    { raw: "   ", want: [] },
  ])("parses scopes $raw", ({ raw, want }) => {
    expect(oauthForm.parseScopesInput(raw)).toEqual(want);
  });

  it.each([
    { raw: "", port: 0, hasError: false },
    { raw: "0", port: 0, hasError: false },
    { raw: "8400", port: 8400, hasError: false },
    { raw: "80", port: 0, hasError: true },
    { raw: "70000", port: 0, hasError: true },
    { raw: "abc", port: 0, hasError: true },
  ])("parses redirect port $raw", ({ raw, port, hasError }) => {
    const res = oauthForm.parseRedirectPort(raw);
    expect(res.port).toBe(port);
    expect(res.error !== "").toBe(hasError);
  });

  it.each([
    { kind: "keychain", want: "OS keychain" },
    { kind: "file", want: "fallback file (~/.blitz/secrets.toml)" },
    { kind: "memory", want: "memory" },
    { kind: "", want: "" },
  ])("formats secret store kind $kind", ({ kind, want }) => {
    expect(oauthForm.formatSecretStoreKind(kind)).toBe(want);
  });
});

describe("OAuthSettings (OAUTH-14)", () => {
  it("lists built-in presets and custom providers with status chips, account, scopes, store kind, and plugins", async () => {
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          listOAuthProviders: () => ({ providers: sampleProviders(), secretStoreKind: "keychain" }),
        });
      }),
    );

    const rootEl = await renderOAuthSettings();
    const text = rootEl.textContent ?? "";
    for (const expected of [
      "Google",
      "GitHub",
      "Microsoft",
      "Slack",
      "Acme IdP",
      "Connected",
      "Reconnect required",
      "Needs client ID",
      "Not connected",
      "Account: alice@example.com",
      "gmail.readonly, userinfo.email",
      "gmail-sync",
      "pr-bot",
      "OS keychain",
      "fallback file",
    ]) {
      expect(text).toContain(expected);
    }

    // Microsoft needs a client ID, so its Connect button is disabled.
    const msCard = rootEl.querySelector<HTMLElement>('[data-oauth-provider="microsoft"]')!;
    expect(findButton(msCard, "Connect").disabled).toBe(true);
  });

  it("streams OAuthConnect, opens auth URL strictly in system browser via openURL, supports Open page again, and updates status", async () => {
    let providers = sampleProviders();
    let releaseStream!: () => void;
    const streamGate = new Promise<void>((r) => {
      releaseStream = r;
    });
    const connectRequests: { providerId: string; scopes: string[] }[] = [];

    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          listOAuthProviders: () => ({ providers, secretStoreKind: "keychain" }),
          async *oAuthConnect(req) {
            connectRequests.push({ providerId: req.providerId, scopes: [...req.scopes] });
            yield create(OAuthConnectResponseSchema, {
              authUrl: "https://slack.com/oauth/v2/authorize?state=abc123",
              done: false,
            });
            await streamGate;
            const updated = create(OAuthProviderStatusSchema, {
              ...providers.find((p) => p.id === "slack")!,
              connected: true,
              account: "workspace-user@acme.com",
              grantedScopes: ["users:read"],
            });
            providers = providers.map((p) => (p.id === "slack" ? updated : p));
            yield create(OAuthConnectResponseSchema, { done: true, status: updated });
          },
        });
      }),
    );

    const rootEl = await renderOAuthSettings();
    const slackCard = rootEl.querySelector<HTMLElement>('[data-oauth-provider="slack"]')!;
    await clickAndFlush(findButton(slackCard, "Connect"));

    expect(connectRequests).toEqual([{ providerId: "slack", scopes: ["users:read"] }]);
    expect(openUrlCalls).toEqual(["https://slack.com/oauth/v2/authorize?state=abc123"]);
    expect(rootEl.querySelector("webview")).toBeNull();
    expect(slackCard.querySelector('[role="progressbar"]')).not.toBeNull();

    // Clicking "Open page again" invokes openURL a second time.
    await clickAndFlush(findButton(slackCard, "Open page again"));
    expect(openUrlCalls).toEqual([
      "https://slack.com/oauth/v2/authorize?state=abc123",
      "https://slack.com/oauth/v2/authorize?state=abc123",
    ]);

    // Finish the OAuth stream and verify status updates to Connected.
    await act(async () => {
      releaseStream();
      await new Promise<void>((r) => setTimeout(r, 30));
    });
    expect(slackCard.textContent).toContain("Connected");
    expect(slackCard.textContent).toContain("Account: workspace-user@acme.com");
  });

  it("aborts an in-flight OAuthConnect stream when Cancel is clicked", async () => {
    let aborted = false;
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          listOAuthProviders: () => ({ providers: sampleProviders(), secretStoreKind: "keychain" }),
          async *oAuthConnect(_req, ctx) {
            yield create(OAuthConnectResponseSchema, {
              authUrl: "https://slack.com/oauth/v2/authorize?state=cancel-me",
              done: false,
            });
            await new Promise<void>((_, reject) => {
              ctx.signal.addEventListener("abort", () => {
                aborted = true;
                reject(new Error("aborted"));
              });
            });
          },
        });
      }),
    );

    const rootEl = await renderOAuthSettings();
    const slackCard = rootEl.querySelector<HTMLElement>('[data-oauth-provider="slack"]')!;
    await clickAndFlush(findButton(slackCard, "Connect"));
    expect(slackCard.querySelector('[role="progressbar"]')).not.toBeNull();

    await clickAndFlush(findButton(slackCard, "Cancel"));
    expect(aborted).toBe(true);
    expect(slackCard.querySelector('[role="progressbar"]')).toBeNull();
  });

  it("confirms and executes OAuthDisconnect", async () => {
    let providers = sampleProviders();
    const disconnected: string[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          listOAuthProviders: () => ({ providers, secretStoreKind: "keychain" }),
          oAuthDisconnect: ({ providerId }) => {
            disconnected.push(providerId);
            providers = providers.map((p) =>
              p.id === providerId
                ? create(OAuthProviderStatusSchema, { ...p, connected: false, account: "", grantedScopes: [] })
                : p,
            );
            return { status: providers.find((p) => p.id === providerId) };
          },
        });
      }),
    );

    const rootEl = await renderOAuthSettings();
    const googleCard = rootEl.querySelector<HTMLElement>('[data-oauth-provider="google"]')!;
    await clickAndFlush(findButton(googleCard, "Disconnect"));

    const dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("Disconnect Google?");
    await clickAndFlush(findButton(dialog, "Disconnect"));

    expect(disconnected).toEqual(["google"]);
    expect(googleCard.textContent).toContain("Not connected");
  });

  it("adds, configures with write-only client secret, and removes a custom OAuth provider", async () => {
    let providers = sampleProviders();
    const saved: OAuthProviderConfigInput[] = [];
    const removed: string[] = [];
    setTransport(
      createRouterTransport(({ service }) => {
        service(ConfigService, {
          listOAuthProviders: () => ({ providers, secretStoreKind: "keychain" }),
          saveOAuthProvider: ({ provider }) => {
            saved.push(provider!);
            const next = create(OAuthProviderStatusSchema, {
              id: provider!.id,
              displayName: provider!.displayName || provider!.id,
              configured: Boolean(provider!.clientId),
              hasClientId: Boolean(provider!.clientId),
              hasClientSecret: Boolean(provider!.clientSecret),
              authUrl: provider!.authUrl,
              tokenUrl: provider!.tokenUrl,
              scopes: provider!.scopes,
              pkce: provider!.pkce ?? true,
              redirectPort: provider!.redirectPort,
              secretStoreKind: "keychain",
              isCustom: !["google", "github", "microsoft", "slack"].includes(provider!.id),
            });
            providers = providers.some((p) => p.id === next.id)
              ? providers.map((p) => (p.id === next.id ? next : p))
              : [...providers, next];
            return { provider: next, path: "~/.blitz/.env.toml" };
          },
          removeOAuthProvider: ({ id }) => {
            removed.push(id);
            providers = providers.filter((p) => p.id !== id);
            return { path: "~/.blitz/.env.toml" };
          },
        });
      }),
    );

    const rootEl = await renderOAuthSettings();

    // 1. Verify write-only client secret helper on existing provider with hasClientSecret = true.
    const googleCard = rootEl.querySelector<HTMLElement>('[data-oauth-provider="google"]')!;
    await clickAndFlush(findButton(googleCard, "Configure"));
    let dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    expect(dialog.textContent).toContain("A client secret is already saved in the keychain.");
    const secretInput = dialog.querySelector<HTMLInputElement>('input[type="password"]')!;
    expect(secretInput.value).toBe("");
    await clickAndFlush(findButton(dialog, "Cancel"));

    // 2. Add a custom provider and validate form error on invalid URL first.
    await clickAndFlush(findButton(rootEl, "Add custom provider"));
    dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    const inputs = [...dialog.querySelectorAll<HTMLInputElement>('input:not([type="checkbox"])')];
    const [idInput, nameInput, authInput, tokenInput, clientIdInput, clientSecretInput, scopesInput, portInput] = inputs;

    await act(async () => {
      setInputValue(idInput, "corp_sso");
      setInputValue(nameInput, "Corp SSO");
      setInputValue(authInput, "http://insecure.example/auth");
      setInputValue(tokenInput, "https://sso.corp.example/token");
    });
    await clickAndFlush(findButton(dialog, "Save"));
    expect(dialog.textContent).toContain("Enter a valid https:// authorization URL.");

    await act(async () => {
      setInputValue(authInput, "https://sso.corp.example/auth");
      setInputValue(clientIdInput, "corp-client-1");
      setInputValue(clientSecretInput, "super-secret-value");
      setInputValue(scopesInput, "openid, email");
      setInputValue(portInput, "8555");
    });
    await clickAndFlush(findButton(dialog, "Save"));

    expect(saved).toHaveLength(1);
    expect(saved[0]).toMatchObject({
      id: "corp_sso",
      displayName: "Corp SSO",
      authUrl: "https://sso.corp.example/auth",
      tokenUrl: "https://sso.corp.example/token",
      clientId: "corp-client-1",
      clientSecret: "super-secret-value",
      scopes: ["openid", "email"],
      pkce: true,
      redirectPort: 8555,
    });
    expect(rootEl.textContent).toContain("Corp SSO");

    // 3. Remove the custom provider from its Configure dialog.
    const corpCard = rootEl.querySelector<HTMLElement>('[data-oauth-provider="corp_sso"]')!;
    await clickAndFlush(findButton(corpCard, "Configure"));
    dialog = document.body.querySelector<HTMLElement>('[role="dialog"]')!;
    await clickAndFlush(findButton(dialog, "Remove provider"));

    expect(removed).toEqual(["corp_sso"]);
    expect(rootEl.querySelector('[data-oauth-provider="corp_sso"]')).toBeNull();
  });
});
