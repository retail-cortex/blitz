# 022 — OAuth 2.0 Providers & Plugin Runtime Integration

Status: draft
Depends on: 003-security-sandboxing, 005-service-daemon, 006-cli-tui, 007-desktop-app

## Overview
Add first-class OAuth 2.0 authentication (PKCE `S256` + loopback callback + OS keychain persistence + automatic token refresh) to Blitz. This enables built-in provider presets (`google`, `github`, `microsoft`, `slack`) and custom user-defined OAuth 2.0 providers, with least-privilege token injection and token broker leases for sandboxed plugin micro-CLIs, hooks, and MCP servers.

## Sequence Diagram

```mermaid
sequenceDiagram
  participant UI as "Electron UI (Settings › AI Providers › OAuth)"
  participant Daemon as "blitzd (Connect RPC / Unix Socket)"
  participant CB as "Ephemeral Callback (127.0.0.1:<port>)"
  participant Keychain as "OS Keychain (pkg/secrets)"
  participant IdP as "OAuth Provider (Google/GitHub/MS/Slack/Custom)"
  participant Plugin as "Sandboxed Plugin (CLI / Hook / MCP)"

  UI->>Daemon: "ConfigService.OAuthConnect(provider_id, scopes)"
  Daemon->>CB: "Listen 127.0.0.1:<port> + store PKCE verifier & state (5m TTL)"
  Daemon-->>UI: "stream { auth_url }"
  UI->>IdP: "shell.openExternal(auth_url)"
  IdP-->>CB: "GET /callback?code=...&state=..."
  CB->>IdP: "POST token_url (code + code_verifier)"
  IdP-->>CB: "access_token, refresh_token, expires_in"
  CB->>Keychain: "Store compact JSON (refresh_token, account, scopes)"
  CB-->>IdP: "pkg/signedin HTML (Connected — Open Blitz)"
  Daemon-->>UI: "stream { done: true, status }"

  Note over Daemon,Plugin: "Plugin Execution"
  Daemon->>Keychain: "Refresh access_token if missing or <60s left"
  Daemon->>Plugin: "Inject BLITZ_OAUTH_TOKENS (micro-CLI/hook) & BLITZ_OAUTH_TOKEN_URL + lease (MCP)"
```

## Requirements

### Provider Presets & Configuration
- **OAUTH-01 (Built-in Presets):** Blitz MUST provide built-in OAuth 2.0 provider presets for `google`, `github`, `microsoft`, and `slack` with verified endpoints (`auth_url`, `token_url`, `user_info_url`, and optional `revoke_url`), standard default scopes, and provider-specific protocol handling (such as GitHub's `Accept: application/json` token response and Slack OAuth v2 payloads).
- **OAUTH-02 (Build-Time Client IDs & User Overrides):** Built-in presets MUST support build-time compiled default client IDs (and optional client secrets) injected via Bazel `x_defs` / Go `-ldflags`. Users MUST be able to override default client IDs, client secrets, and scopes via Settings UI or global configuration (`~/.blitz/.env.toml`).
- **OAUTH-03 (Custom Providers in Global Config Only):** Custom user-defined OAuth 2.0 providers MUST be supported via global configuration in `~/.blitz/.env.toml` under `[oauth.providers.<id>]`. Custom definitions MUST specify valid HTTPS `auth_url` and `token_url` endpoints (with `http://127.0.0.1` permitted only in testing environments).
- **OAUTH-04 (Workspace Config Prohibition):** Workspace/project-level configuration files (`.blitz/settings.toml`) MUST NOT define, override, or inject `[oauth.providers]`. `blitzd` MUST reject or ignore workspace-level provider definitions with an actionable warning to prevent malicious repositories from hijacking OAuth flows or endpoints.

### Authentication Flow, PKCE & Loopback Callback
- **OAUTH-05 (PKCE & Cryptographic State):** All OAuth authorization handshakes MUST use PKCE with `S256` code challenges (`oauth2.GenerateVerifier()`) by default; built-in provider presets (`google`, `github`, `microsoft`, `slack`) MUST reject `pkce = false`, while custom user-defined providers MAY explicitly set `pkce = false` solely for legacy identity providers that do not support PKCE. Handshakes MUST generate a cryptographically random, single-use `state` token with a strict 5-minute time-to-live (TTL). Expired or mismatched `state` parameters MUST be rejected immediately.
- **OAUTH-06 (Ephemeral Loopback Callback Listener):** Callback listeners MUST bind strictly to `127.0.0.1:<port>` on the local loopback interface (defaulting to ephemeral port `0`, or a configured `redirect_port` for providers requiring fixed callback ports). Callback responses MUST render user confirmation via `pkg/signedin` HTML with secure CSP headers, closing the HTTP listener immediately after handling the handshake.

### Token Persistence, Lifecycle & Refresh
- **OAUTH-07 (OS Keychain Persistence & Memory Token Separation):** Persistent OAuth credentials MUST be stored in the OS keychain via `pkg/secrets.Store` under compact JSON records (containing `refresh_token`, optional non-expiring static token, `account`, `scopes`, and `updated_at`). Full access tokens and ID tokens MUST NEVER be stored in the OS keychain; access tokens MUST be held exclusively in volatile daemon memory.
- **OAUTH-08 (Thread-Safe Refresh & Auto-Cleanup):** Access token refresh MUST be thread-safe using singleflight coalescing to eliminate duplicate concurrent refresh requests for the same provider. Tokens MUST be refreshed proactively when within 60 seconds of expiration. If the provider returns a new refresh token, it MUST be rotated and saved to `pkg/secrets.Store`. If the provider returns `invalid_grant` or HTTP 401, `blitzd` MUST purge stale credentials from the keychain and volatile memory, returning `ErrReauthRequired`.

### Plugin Manifests & Trust Surfacing
- **OAUTH-09 (Plugin Manifest OAuth Declarations):** Plugins requiring OAuth credentials MUST declare requirements in `plugin.toml` via `[[oauth]]` entries (`provider`, `scopes`, optional `required`, and `reason`). Sub-manifests (`cli.toml`, `hooks.toml`, and `mcp.toml`) MUST declare their needed providers via `oauth = [...]`. Manifest validation MUST reject unknown provider ID formats, duplicate declarations, and sub-manifest references to providers not declared in `plugin.toml`. Micro-CLIs and hooks declaring `oauth` MUST require `network = true`.
- **OAUTH-10 (Trust & Install Review Surfacing):** The Plugin Install Preview, Review & Trust dialog, and plugin status cards MUST prominently display declared OAuth providers, requested scopes, and author-supplied justification reasons before installation or trust approval.

### Runtime Token Delivery & Broker
- **OAUTH-11 (Runtime Token Delivery & Loopback Broker):**
  - For plugin micro-CLIs and hooks, `blitzd` MUST inject fresh short-lived access tokens via `BLITZ_OAUTH_TOKENS` JSON right before process execution.
  - For long-running plugin MCP servers and `network = true` micro-CLIs, `blitzd` MUST provide a scoped loopback `TokenBroker` listening on `127.0.0.1:<port>` with `BLITZ_OAUTH_TOKEN_URL` and a random bearer `BLITZ_OAUTH_BROKER_TOKEN` lease. The broker MUST validate leases in constant time, restrict token vending strictly to declared providers and scopes, and revoke leases immediately upon plugin exit or shutdown.
  - For plugin HTTP MCP servers declaring `oauth`, `blitzd` MUST resolve `{oauth:<provider>}` template headers per HTTP request.
- **OAUTH-12 (Security & Redaction):** Refresh tokens MUST NEVER be exposed to plugin processes, logs, or agent conversation history. All minted access tokens and broker lease tokens MUST be registered with `pkg/redact.Remember` before injection. Any configured `client_secret` MUST be stored securely (supporting `keychain:`) and masked via `pkg/config.EachNamedSecret`.

### Management Surfaces: RPC, Desktop & CLI
- **OAUTH-13 (Connect RPC Contract):** `ConfigService` in `proto/blitz/v1/config.proto` MUST expose OAuth control methods over `~/.blitz/run/blitz.sock`:
  - `ListOAuthProviders(ListOAuthProvidersRequest)` returns provider statuses and referencing plugins.
  - `SaveOAuthProvider(SaveOAuthProviderRequest)` creates or updates provider definitions.
  - `RemoveOAuthProvider(RemoveOAuthProviderRequest)` removes a custom provider.
  - `OAuthConnect(OAuthConnectRequest)` server-streaming RPC emits authorization URLs (`auth_url`) and streams completion status.
  - `OAuthDisconnect(OAuthDisconnectRequest)` revokes and purges provider credentials.
  Plugin protobuf messages MUST include additive `PluginOAuthRequirement` fields.
- **OAUTH-14 (Desktop Settings UI):** Desktop UI under Settings › AI Providers › OAuth (`OAuthSettings.tsx`) MUST list provider statuses, accounts, granted scopes, and consuming plugins. Initiating connection MUST launch the system browser strictly via `openURL()` -> Electron `shell.openExternal`, never inside an embedded `<webview>`. Custom provider dialogs MUST provide write-only input for client secrets.
- **OAUTH-15 (CLI Parity):** The terminal CLI MUST provide complete management parity:
  - `blitz oauth list`: Display table of providers, accounts, scopes, and statuses.
  - `blitz oauth login <provider> [--scope ...] [--no-browser]`: Launch browser or print authorization URL, with support for pasting the callback URL when running over headless/SSH sessions.
  - `blitz oauth logout <provider>`: Disconnect provider and clear stored credentials.
  - `blitz oauth add <id>`: Configure a custom provider definition.
  - `blitz oauth remove <id>`: Delete a custom provider definition.

## Done When
- All requirement IDs `OAUTH-01` through `OAUTH-15` are implemented and verified.
- Preset providers (`google`, `github`, `microsoft`, `slack`) and custom providers authenticate via loopback PKCE flow and persist compact records in `pkg/secrets.Store`.
- Thread-safe token refresh and `invalid_grant` re-auth handling are covered with unit tests under `-race`.
- Plugins declaring `[[oauth]]` surface requirements during install/trust reviews and receive tokens via `BLITZ_OAUTH_TOKENS` or loopback `TokenBroker`.
- Redaction ensures tokens never leak to agent messages, stdout/stderr, or logs.
- Desktop UI and CLI parity are fully functional.

## Verification
- `bazel test --config=race //pkg/oauth/... //pkg/config/... //pkg/plugins/... //pkg/engine/... //pkg/service/... //pkg/client/... //apps/cli/...`
- `tools/coverage.sh --keep_going //pkg/oauth/... //pkg/config/... //pkg/plugins/... //pkg/service/server/...` meets or exceeds 94.0% coverage floor.
- `bazel test //proto/blitz/v1:blitzv1_proto_lint` passes.
- `bazel test //apps/desktop/web:test --test_arg=src/OAuthSettings.test.tsx` passes.
- `.agents/scripts/preflight.sh` passes.
