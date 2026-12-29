---
title: Blitz 1.9.0
weight: 3
---

Blitz 1.9.0 delivers first-class **OAuth 2.0 provider integration and plugin runtime authentication** ([Spec 022](https://github.com/retail-cortex/blitz/blob/main/.agents/specs/022-oauth-providers.md), `OAUTH-01`–`OAUTH-15`), including **built-in presets (`google`, `github`, `microsoft`, `slack`)**, **custom user-defined providers**, **loopback PKCE authentication with OS keychain persistence**, **Desktop UI under Settings › AI Providers › OAuth**, full **CLI management (`blitz oauth`)**, and **scoped token broker leases for sandboxed plugins and MCP servers**.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.9.0).
2. Restart the Blitz service when prompted so the updated daemon, Connect RPC definitions, and secret management take effect.
3. Connect your accounts in the desktop app under **Settings › AI Providers › OAuth**, or authenticate directly from your terminal with `blitz oauth login <provider>`.

### What's new & better

- **Built-in OAuth 2.0 Presets & Custom Providers (`OAUTH-01`–`OAUTH-04`, `pkg/oauth`).**
  - Added built-in provider presets for `google`, `github`, `microsoft`, and `slack` with verified authorization, token, revocation, and userinfo endpoints, standard default scopes, and provider-specific protocol handling (such as GitHub's `Accept: application/json` token response and Slack OAuth v2 payloads).
  - Presets support build-time default client credentials with seamless user overrides for client IDs, client secrets, and scopes in global configuration (`~/.blitz/.env.toml`).
  - Added custom OAuth 2.0 provider support in `~/.blitz/.env.toml` under `[oauth.providers.<id>]` with HTTPS validation for all endpoints.
  - Prohibited project/workspace-level OAuth provider declarations (`.blitz/settings.toml`) to prevent untrusted repositories from hijacking authorization handshakes or redirect targets.
- **PKCE Handshake, Loopback Callback & Token Lifecycle (`OAUTH-05`–`OAUTH-08`).**
  - Enforced PKCE with `S256` code challenges (`oauth2.GenerateVerifier()`) across all built-in flows, pairing handshakes with cryptographically random single-use state tokens with a strict 5-minute TTL.
  - Added an ephemeral loopback HTTP listener bound strictly to `127.0.0.1:<port>` (with configurable `redirect_port` for providers requiring fixed callback ports) and user confirmation rendered via secure `pkg/signedin` HTML with strict CSP headers.
  - Enforced OS keychain persistence (`pkg/secrets.Store`) for compact JSON records (refresh token, account, scopes, update timestamps) while keeping sensitive access tokens strictly in volatile daemon memory.
  - Added thread-safe, singleflight-coalesced proactive token refresh when within 60 seconds of expiration, automatic refresh token rotation, and clean credential purging returning `ErrReauthRequired` on `invalid_grant` or HTTP 401.
- **Plugin Manifest Declarations & Trust Review Surfacing (`OAUTH-09`, `OAUTH-10`).**
  - Enabled plugins to declare OAuth requirements in `plugin.toml` via `[[oauth]]` entries (`provider`, `scopes`, `required`, and `reason`), referenced in sub-manifests (`cli.toml`, `hooks.toml`, `mcp.toml`).
  - Micro-CLIs and hooks declaring `oauth` strictly require `network = true` in sandbox policy.
  - Surfaced requested OAuth providers, scopes, and author-supplied justification reasons in the Plugin Install Preview, Review & Trust dialog, and plugin status cards prior to installation or approval.
- **Runtime Token Delivery, Loopback TokenBroker & Secret Redaction (`OAUTH-11`, `OAUTH-12`).**
  - Injected fresh short-lived access tokens via `BLITZ_OAUTH_TOKENS` JSON for plugin micro-CLIs and hooks right before execution.
  - Added a scoped loopback `TokenBroker` listening on `127.0.0.1:<port>` with `BLITZ_OAUTH_TOKEN_URL` and constant-time validated `BLITZ_OAUTH_BROKER_TOKEN` bearer leases for long-running MCP servers and networked micro-CLIs, revoking leases immediately upon plugin exit.
  - Added automatic `{oauth:<provider>}` template placeholder resolution in HTTP MCP server headers on every outbound request.
  - Enforced automatic secret redaction (`pkg/redact.Remember`) across all access tokens and broker lease tokens, guaranteeing tokens never leak into chat history, terminal outputs, or system logs.
- **Desktop UI: Settings › AI Providers › OAuth (`OAUTH-14`).**
  - Added a dedicated OAuth management view in Desktop Settings under **AI Providers › OAuth** (`OAuthSettings.tsx`), displaying built-in and custom provider cards, connection status chips (`Connected`, `Re-auth required`, `Needs client ID`, `Not connected`), account identifiers, granted scopes, secret store backend badges, and referencing plugins.
  - Flow initiation launches the system browser exclusively via `openURL` / Electron `shell.openExternal`, preventing embedded `<webview>` credential theft.
  - Included interactive modal dialogs for adding custom providers, overriding preset credentials, and providing write-only input for client secrets.
- **CLI Parity: `blitz oauth` Commands (`OAUTH-15`).**
  - `blitz oauth list`: Formats a table of configured providers, types, connection statuses, authenticated accounts, scopes, and referencing plugins.
  - `blitz oauth login <provider> [--scope ...] [--no-browser]`: Initiates loopback authorization in the browser, with automatic headless and SSH detection printing the authorization URL for remote workflows.
  - `blitz oauth logout <provider>`: Disconnects the provider and purges stored credentials from the OS keychain and volatile memory.
  - `blitz oauth add <id>`: Registers custom providers or preset overrides (`--auth-url`, `--token-url`, `--client-id`, `--client-secret-stdin`, `--scope`, `--redirect-port`, `--no-pkce`).
  - `blitz oauth remove <id>`: Deletes custom providers or preset overrides with interactive confirmation.
- **Connect RPC Protocol Contracts (`OAUTH-13`).**
  - Extended `ConfigService` in `proto/blitz/v1/config.proto` with `ListOAuthProviders`, `SaveOAuthProvider`, `RemoveOAuthProvider`, `OAuthConnect` (server-streaming URL emission and completion status), and `OAuthDisconnect`.
  - Added `PluginOAuthRequirement` protobuf fields across plugin metadata and status definitions.
- **Engine Loop Protection & Root-Agent Tier Promotion (`TIER-05`, `TIER-11`, `HE-07a`).**
  - Added duplicate pure-lookup tool call detection and circuit breaking (`search_workspace`, `grep`, `glob`, `list_files`, `read_file`, `inspect_table`, etc.): warns on the 2nd identical call in unchanged workspace state, refuses on the 3rd, and feeds churn directly into two-stage waterfall escalation (Stage 1 Frontier Advisor → Stage 2 live Frontier promotion), plus a hard consecutive-refusal safety stop.
  - Wired `escalatingModel` live promotion for the root `conductor` and tree agents (not only sub-agents), with per-agent pricing/tier isolation across `transfer_to_agent` handoffs and race-safe parallel batch escalation.
  - Fixed a split-editor focus race where a delayed tab-load `useEffect` could steal focus back from another split group (`DESK-14`).

### Good to know

- Custom OAuth 2.0 providers must be defined in your global configuration (`~/.blitz/.env.toml`); project-level configuration files (`.blitz/settings.toml`) cannot register OAuth providers.
- Refresh tokens are never exposed to plugins, hooks, or MCP servers. Sandboxed processes receive access tokens through ephemeral environment variables or scoped leases through the loopback `TokenBroker`.
- See the new [OAuth 2.0 guide](../guide/oauth.md) for full configuration examples, preset scopes, and plugin integration patterns.
