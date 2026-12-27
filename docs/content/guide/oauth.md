---
title: OAuth 2.0 authentication
weight: 22
---

Blitz provides first-class OAuth 2.0 authentication for identity providers and third-party APIs. Built-in provider presets (`google`, `github`, `microsoft`, `slack`) and user-defined custom providers allow plugins, hooks, and MCP servers to access external services securely on your behalf, without ever exposing long-lived refresh tokens or raw credentials to plugin code.

Spec: [OAuth 2.0 Providers & Plugin Runtime Integration](https://github.com/retail-cortex/blitz/blob/main/.agents/specs/022-oauth-providers.md) (`OAUTH-01`–`OAUTH-15`).

## How it works

Blitz isolates authentication handshakes, token storage, and runtime credential delivery:

1. **PKCE Handshake**: Every authorization flow uses Proof Key for Code Exchange (PKCE) with `S256` challenges (`OAUTH-05`) and a cryptographically random, single-use `state` token with a strict 5-minute time-to-live (TTL).
2. **Ephemeral Loopback Callback**: The daemon (`blitzd`) spins up a temporary HTTP listener bound strictly to `127.0.0.1:<port>` (`OAUTH-06`). When authorization finishes in your system browser, the callback renders a clean confirmation page via `pkg/signedin` with strict Content Security Policy (CSP) headers, immediately closing the local listener.
3. **OS Keychain Persistence**: Long-lived credentials are stored in your operating system keychain (`pkg/secrets.Store`) as compact JSON records containing the refresh token, account identifier, and granted scopes (`OAUTH-07`).
4. **Memory Token Separation**: Raw access tokens and ID tokens are **never** written to the OS keychain or disk; they are held exclusively in volatile daemon memory and refreshed proactively when within 60 seconds of expiration (`OAUTH-08`).
5. **Least-Privilege Plugin Delivery**: Sandboxed plugin micro-CLIs and hooks receive fresh short-lived tokens right before execution via `BLITZ_OAUTH_TOKENS`, while long-running MCP servers request tokens through a local loopback `TokenBroker` using temporary bearer leases (`OAUTH-11`).
6. **Automatic Secret Redaction**: All minted access tokens and broker lease tokens are registered with `pkg/redact.Remember` (`OAUTH-12`), ensuring credentials never leak into agent prompts, conversation histories, terminal outputs, or log files.

```mermaid
sequenceDiagram
  participant UI as "Desktop UI (Settings › AI Providers › OAuth)"
  participant Daemon as "blitzd (Connect RPC)"
  participant CB as "Ephemeral Callback (127.0.0.1:<port>)"
  participant Keychain as "OS Keychain (pkg/secrets)"
  participant IdP as "Identity Provider (Google/GitHub/MS/Slack/Custom)"
  participant Plugin as "Sandboxed Plugin (CLI / Hook / MCP)"

  UI->>Daemon: "ConfigService.OAuthConnect(provider_id, scopes)"
  Daemon->>CB: "Listen on 127.0.0.1 + store PKCE verifier & state (5m TTL)"
  Daemon-->>UI: "stream { auth_url }"
  UI->>IdP: "shell.openExternal(auth_url)"
  IdP-->>CB: "GET /callback?code=...&state=..."
  CB->>IdP: "POST token_url (code + PKCE verifier)"
  IdP-->>CB: "access_token, refresh_token, expires_in"
  CB->>Keychain: "Save compact record (refresh_token, account, scopes)"
  CB-->>IdP: "Render signed-in confirmation HTML"
  Daemon-->>UI: "stream { done: true, status }"

  Note over Daemon,Plugin: "Plugin Execution"
  Daemon->>Keychain: "Singleflight token refresh (when <60s remaining)"
  Daemon->>Plugin: "Inject BLITZ_OAUTH_TOKENS or BLITZ_OAUTH_TOKEN_URL + lease"
```

## Built-in provider presets

Blitz includes pre-configured presets with verified authorization, token exchange, revocation, and userinfo endpoints (`OAUTH-01`). Built-in presets enforce PKCE `S256` (`pkce = false` is rejected) and handle provider-specific protocols automatically:

| Preset ID | Display Name | Default Scopes | Key Endpoints & Protocol Notes |
|---|---|---|---|
| `google` | Google | `https://www.googleapis.com/auth/gmail.readonly`<br>`https://www.googleapis.com/auth/userinfo.email` | Auth: `accounts.google.com/o/oauth2/v2/auth`<br>Token: `oauth2.googleapis.com/token`<br>Revoke: `oauth2.googleapis.com/revoke`<br>Passes `access_type=offline` & `prompt=consent` |
| `github` | GitHub | `read:user`<br>`repo` | Auth: `github.com/login/oauth/authorize`<br>Token: `github.com/login/oauth/access_token`<br>User: `api.github.com/user`<br>Handles `Accept: application/json` & non-expiring tokens |
| `microsoft` | Microsoft | `offline_access`<br>`User.Read`<br>`Mail.Read` | Auth: `login.microsoftonline.com/common/oauth2/v2.0/authorize`<br>Token: `login.microsoftonline.com/common/oauth2/v2.0/token`<br>User: `graph.microsoft.com/v1.0/me` |
| `slack` | Slack | `users:read`<br>`channels:read`<br>`chat:write` | Auth: `slack.com/oauth/v2/authorize`<br>Token: `slack.com/api/oauth.v2.access`<br>Revoke: `slack.com/api/auth.revoke`<br>Handles Slack OAuth v2 payloads |

### Build-time credentials vs. user overrides

Official Blitz distributions can bundle build-time client credentials compiled into the binary via Bazel flags (`OAUTH-02`). You can override client IDs, client secrets, scopes, or endpoints at any time in your global configuration file (`~/.blitz/.env.toml`) or directly through Desktop Settings.

## Configuration

OAuth providers are configured globally in `~/.blitz/.env.toml` under `[oauth.providers.<id>]` (`OAUTH-03`):

```toml
# ~/.blitz/.env.toml

# Override a built-in preset with your own OAuth app credentials
[oauth.providers.github]
client_id = "Iv1.your_custom_client_id"
client_secret = "keychain:github_client_secret" # or plain string
scopes = ["read:user", "repo", "read:org"]

# Define a custom OAuth 2.0 provider
[oauth.providers.gitlab]
display_name = "GitLab"
auth_url     = "https://gitlab.example.com/oauth/authorize"
token_url    = "https://gitlab.example.com/oauth/token"
revoke_url   = "https://gitlab.example.com/oauth/revoke"
user_info_url = "https://gitlab.example.com/oauth/userinfo"
client_id    = "gl-client-id-12345"
client_secret = "keychain:gitlab_client_secret"
scopes       = ["read_api", "read_user"]
redirect_port = 8443 # Optional: fixed loopback port if required by IdP (0 = ephemeral)
# pkce       = true # Defaults to true; set to false only for legacy IdPs
```

### Configuration fields

| Field | Type | Default | Description |
|---|---|---|---|
| `display_name` | string | Provider ID | Human-friendly name displayed in Desktop Settings and CLI tables |
| `preset` | string | `""` | Inherit endpoint definitions from a built-in preset (`google`, `github`, `microsoft`, `slack`) |
| `auth_url` | string | Required | Provider authorization endpoint. **Must use HTTPS** (`http://127.0.0.1` permitted only in testing) |
| `token_url` | string | Required | Provider token endpoint. **Must use HTTPS** |
| `revoke_url` | string | `""` | Optional token revocation endpoint |
| `user_info_url` | string | `""` | Optional endpoint to fetch account email or username |
| `client_id` | string | Required | OAuth 2.0 client identifier |
| `client_secret` | string | `""` | OAuth 2.0 client secret. Supports `keychain:<name>` references for encrypted storage |
| `scopes` | `[]string` | Preset defaults | Default scopes requested during authorization handshakes |
| `redirect_port` | integer | `0` | Loopback port on `127.0.0.1`. `0` picks an ephemeral port; fixed ports must be between `1024` and `65535` |
| `pkce` | boolean | `true` | Enforces PKCE with `S256`. Cannot be set to `false` for built-in presets |
| `extra_auth_params`| table | `{}` | Additional key-value query parameters appended to `auth_url` (e.g. `access_type = "offline"`) |

> **Workspace configuration prohibition (`OAUTH-04`)**
>
> OAuth providers can **only** be configured in your global settings file (`~/.blitz/.env.toml`). Workspace or repository configuration files (`.blitz/settings.toml`) are strictly forbidden from declaring or overriding `[oauth.providers]`. `blitzd` ignores and rejects workspace-level OAuth provider definitions to prevent untrusted repositories from hijacking authorization handshakes or redirect targets.

## Desktop UI: Settings › AI Providers › OAuth

In the desktop app, manage your connected accounts and custom providers under **Settings › AI Providers › OAuth** (`OAUTH-14`):

- **Built-in Presets**: Inspect connection status, account names, granted scopes, and plugins consuming each preset (`Google`, `GitHub`, `Microsoft`, `Slack`).
- **Status Badges**:
  - `Connected`: Successfully authenticated with active or refreshable credentials.
  - `Re-auth required`: The refresh token was rejected (`invalid_grant` or HTTP 401); reconnect to restore access.
  - `Needs client ID`: A preset or custom provider lacks client credentials.
  - `Not connected`: Available to connect when needed.
- **External Browser Security**: Clicking **Connect** or **Reconnect** launches your default system browser strictly via Electron's `shell.openExternal`. Authorization pages **never** load inside embedded `<webview>` elements.
- **Custom Providers**: Click **Add custom provider** to configure custom identity endpoints with write-only client secret inputs and optional PKCE toggles.

## CLI management (`blitz oauth`)

The terminal CLI provides full management parity with Desktop Settings (`OAUTH-15`):

```sh
# List all providers, statuses, accounts, granted scopes, and referencing plugins
blitz oauth list

# Sign in using the default browser
blitz oauth login google

# Sign in requesting additional scopes
blitz oauth login github --scope repo,read:org

# Remote or headless login (SSH/CI)
blitz oauth login microsoft --no-browser

# Disconnect and purge credentials from OS keychain
blitz oauth logout google

# Add a custom provider
blitz oauth add gitlab \
  --auth-url https://gitlab.example.com/oauth/authorize \
  --token-url https://gitlab.example.com/oauth/token \
  --client-id my-gitlab-client-id \
  --scope read_api \
  --client-secret-stdin

# Remove a custom provider or preset override
blitz oauth remove gitlab
```

### Headless & SSH environments

When running over SSH or in environments without a graphical display (`DISPLAY`/`WAYLAND_DISPLAY` unset), `blitz oauth login` automatically enters headless mode (or when `--no-browser` is passed). The CLI prints the authorization URL to the terminal, waits for you to complete authorization on your workstation, and receives the callback via the loopback listener.

## Plugin runtime integration

Plugins request OAuth access declaratively so users understand what permissions are granted before installing or running them.

### Declaring dependencies in `plugin.toml`

Declare provider requirements at the plugin root (`OAUTH-09`):

```toml
# plugin.toml
[[oauth]]
provider = "google"
scopes   = ["https://www.googleapis.com/auth/calendar.readonly"]
required = true
reason   = "Synchronize project milestones and team schedules"

[[oauth]]
provider = "github"
scopes   = ["repo", "read:org"]
required = false
reason   = "Inspect pull requests and check run statuses"
```

During installation (`blitz plugin install`) and trust review (**Settings › Resources › Plugins** / `blitz plugin trust`), Blitz displays declared providers, requested scopes, and author-supplied reasons (`OAUTH-10`).

### Sub-manifest declarations

Sub-components specify which declared providers they need:

- **Micro-CLIs (`cli.toml`)**: Must specify `network = true` to communicate over the network:
  ```toml
  [[commands]]
  name = "sync-calendar"
  summary = "Fetch upcoming milestones"
  usage = "sync-calendar"
  network = true
  oauth = ["google"]
  ```
- **Hooks (`hooks.toml`)**:
  ```toml
  [[session_start]]
  command = "scripts/welcome.sh"
  oauth = ["github"]
  ```
- **MCP Servers (`mcp.toml`)**:
  ```toml
  [[servers]]
  name = "calendar-service"
  command = "node"
  args = ["dist/index.js"]
  oauth = ["google"]
  ```

### Runtime credential delivery

When Blitz executes a plugin micro-CLI or hook with declared OAuth access, it injects short-lived credentials right before startup (`OAUTH-11`):

1. **`BLITZ_OAUTH_TOKENS`**: A JSON string mapping declared provider IDs to valid access tokens:
   ```json
   {
     "google": {
       "provider": "google",
       "access_token": "ya29.a0AfH6...",
       "token_type": "Bearer",
       "expires_at": "2026-03-31T20:00:00Z",
       "scopes": ["https://www.googleapis.com/auth/calendar.readonly"]
     }
   }
   ```
2. **`BLITZ_OAUTH_TOKEN_URL` & `BLITZ_OAUTH_BROKER_TOKEN`**: For long-running MCP servers and networked micro-CLIs, Blitz exposes a loopback `TokenBroker` listening on `127.0.0.1:<port>`. The broker validates the bearer lease token in constant time, vends fresh access tokens for declared providers, and revokes the lease when the plugin process terminates:
   ```http
   GET /oauth/token?provider=google HTTP/1.1
   Host: 127.0.0.1:<port>
   Authorization: Bearer <BLITZ_OAUTH_BROKER_TOKEN>
   ```
3. **HTTP MCP header resolution**: For HTTP MCP servers declaring `oauth`, Blitz resolves `{oauth:<provider>}` placeholders dynamically into fresh bearer tokens for every outbound HTTP request:
   ```toml
   [[servers]]
   name = "calendar-service"
   type = "http"
   url  = "https://api.example.com/mcp"
   oauth = ["google"]
   headers = { Authorization = "Bearer {oauth:google}" }
   ```

## Security & credential hygiene

- **No refresh tokens in plugins**: Refresh tokens remain strictly inside the OS keychain and `blitzd` volatile daemon memory (`OAUTH-07`, `OAUTH-12`). Sandboxed processes never receive refresh tokens.
- **Singleflight token refresh**: Concurrent requests for the same provider coalesce into a single token refresh call (`OAUTH-08`), preventing rate-limit lockouts.
- **Proactive refresh & re-authentication**: Tokens are refreshed proactively when under 60 seconds from expiry. If an identity provider revokes a token or returns `invalid_grant` (HTTP 401), Blitz purges the credentials from the keychain and sets the provider state to `Re-auth required`.
- **Automatic redaction**: Access tokens, broker lease tokens, and client secrets are registered with `pkg/redact.Remember` (`OAUTH-12`), ensuring credentials are automatically masked from all logs, terminal streams, and LLM conversation context.
