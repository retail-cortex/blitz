---
title: Plugins
weight: 65
---

Spec: [plugins](../about/specs/spec_033_plugins.md).

Plugins bundle what extends Blitz—skills, commands, agents, hooks, MCP servers, and executable micro-CLIs—in a single directory or archive. They let teams share complete capabilities in one installable package, keep them pinned by content hash, and run interactive setup or maintenance tasks directly in the workspace.

## Choosing an extension model

Blitz offers three ways to run custom code from an extension:

| Model | Invocation | When to choose |
|---|---|---|
| **Micro-CLI** (`/plugin <name> <subcmd>`) | Explicitly invoked by you (or opt-in by an agent via `run_plugin_command`) | Workflows that bootstrap files, run generators, execute linters, or initialize project scaffolds (`.agents/skills/`, `.agents/scripts/`, `AGENTS.md`) |
| **Skill script** (`run_skill_script`) | Selected and invoked by the model during a turn | Focused helper routines (calculators, data parsers, query fetchers) that feed answers or data directly back to the model |
| **MCP server** (`mcp.servers`) | Exposed as external tool calls over JSON-RPC (stdio or HTTP) | Long-running services, external state providers (databases, Figma, GitHub, Linear), or persistent third-party integrations |

## What a plugin contains

A plugin is a directory with a `plugin.toml` manifest at its root:

```text
scaffold-kit/
  plugin.toml          # Name, version, description, and author
  cli.toml             # Executable micro-CLI configuration (blitz-plugin-cli/v1)
  config-parameters.json # Dynamic UI configuration schema rendered in Settings and Workspace Settings
  skills/              # Agent skills (SKILL.md and scripts)
    review/SKILL.md
  commands/            # Custom slash commands
    scaffold.md
  agents/              # Agent definitions
    generator.md
  hooks.toml           # [[pre_tool]], [[post_tool]], [[session_start]], etc.
  mcp.toml             # [[servers]] stdio or HTTP MCP configurations
```

In `hooks.toml` and `mcp.toml`, `${BLITZ_PLUGIN_ROOT}` expands to the plugin's absolute installed directory at runtime. Any unknown key in `plugin.toml`, `cli.toml`, `hooks.toml`, or `mcp.toml` is rejected (`PLG-43`), preventing misconfigured plugins from loading silently. When `config-parameters.json` is provided, Blitz automatically builds dynamic UI forms under **Settings › Plugins › Settings** and **Workspace Settings › Plugins**; configured parameters are injected at runtime via `BLITZ_PLUGIN_CONFIG`.

## Installing and removing plugins

You can install plugins from local directories, `.zip` archives, HTTPS URLs, Git repositories, or configured marketplaces:

```sh
# Local directory
blitz plugin install ./scaffold-kit

# ZIP archive or HTTPS URL
blitz plugin install ./scaffold-kit.zip
blitz plugin install https://example.com/plugins/scaffold-kit-1.0.0.zip

# Git repository (optional #ref branch or tag)
blitz plugin install https://github.com/retail-cortex/scaffold-kit#v1.0.0

# Marketplace by name (or name@marketplace)
blitz plugin install scaffold-kit
blitz plugin install scaffold-kit@acme

# Import from Claude Code plugins or Gemini CLI extensions
blitz plugin import claude ~/src/claude-plugin --out ./scaffold-kit
blitz plugin import gemini ~/src/gemini-extension --out ./scaffold-kit
```

Installing displays a full summary of what the plugin adds—flagging code execution vectors (hooks, MCP commands, skill scripts, and micro-CLIs) first—and prompts for confirmation (`--yes` skips the confirmation in automation).

### Desktop plugin management

In the desktop app, open **Settings › Plugins**:

- **Installed plugins:** View name, version, source, enabled switch, component chips (`CLI`, `Skills`, `Commands`, `Agents`, `Hooks`, `MCP`, `Settings`), and trust status.
- **Install Plugin:** Paste a directory path, ZIP path, HTTPS URL, Git repository, or marketplace name. Preview the plugin's components before confirming install.
- **Review & Trust:** View detailed metadata, SHA-256 content hash, entrypoints, and permissions before acknowledging trust.
- **Review writes switch:** Toggle whether staged workspace diffs require manual confirmation before applying.
- **Allow agent tools switch:** Opt in to exposing the plugin's micro-CLI commands to agents.
- **Settings tab:** Edit global parameter values for any plugin declaring `config-parameters.json`.
- **Marketplaces tab:** Add, list, or remove external `marketplace.toml` repositories.
- **Update and Remove:** Pull the latest version from its upstream source or delete the plugin completely.

In workspace **Workspace Settings › Plugins**, project members can toggle plugin enablement (`inherit`, `enable`, `disable`) and configure workspace-scoped parameter overrides that take precedence over global settings.

## Managing plugins

Manage installed plugins from the command line:

```sh
blitz plugin list                                # List installed plugins, status, and trust state
blitz plugin show scaffold-kit                   # Inspect components, declared CLI commands, and hash
blitz plugin enable scaffold-kit                 # Enable globally across all workspaces
blitz plugin disable scaffold-kit                # Disable globally across all workspaces
blitz plugin update scaffold-kit                 # Fetch upstream source and re-verify hash
blitz plugin remove scaffold-kit                 # Delete plugin from ~/.blitz/plugins
```

### Per-workspace control

Plugins enabled globally load in every workspace. A workspace can disable or enable specific plugins in its project settings:

```toml
# .blitz/settings.toml
[plugins]
enable  = ["scaffold-kit"]   # Loads when project settings are trusted
disable = ["noisy-kit"]      # Disabled for this repository
```

To test a plugin temporarily without installing it:

```sh
blitz --plugin-dir ./scaffold-kit "bootstrap the project"
```

### Marketplaces

Marketplaces list discoverable plugins via a `marketplace.toml` registry index:

```sh
blitz plugin marketplace add https://example.com/marketplace.toml
blitz plugin marketplace list
blitz plugin marketplace remove acme
```

Marketplaces and plugin downloads must use HTTPS (plain HTTP is only allowed for `localhost`). Blitz verifies that the downloaded archive matches the SHA-256 hash specified in the marketplace index.

## Running plugin micro-CLIs

Plugins that include a `cli.toml` expose executable commands:

- **In the terminal / CLI:**
  ```sh
  blitz plugin run scaffold-kit init --stack go
  ```
- **In TUI & Desktop chat:**
  ```text
  /plugin scaffold-kit init --stack go
  /plugin scaffold-kit --help
  /plugin list
  /plugin manage
  ```

If the plugin is untrusted or its files have changed since trust was granted, Blitz displays a trust prompt before running. If the command writes workspace files and `review_writes` is enabled (default), Blitz displays the unified diff for review before applying changes.

### Plugin preferences

Configure per-plugin behavior via CLI or Desktop:

```sh
# Require diff confirmation before applying writes (default true)
blitz plugin config scaffold-kit --review-writes=true

# Allow agents to call plugin commands via run_plugin_command (default false)
blitz plugin config scaffold-kit --allow-agent-tools=true
```

## Trust, sandboxing, and security

Plugins run code on your machine. Blitz isolates and verifies them through multiple defensive layers:

```mermaid
flowchart TD
  User["User: /plugin scaffold-kit init"] --> TrustGate{"Global Trust Check\n(~/.blitz/plugin-trust.json)"}
  TrustGate -- "Untrusted or Modified" --> Prompt["Manual Trust Review\n(Audit card + SHA-256)"]
  Prompt -- "Approve & Pin" --> TrustGate
  TrustGate -- "Trusted" --> Box["ScriptBox Isolation\n(gVisor / Seatbelt / bubblewrap)"]
  Box --> Writes{"writes_workspace?"}
  Writes -- "No (Read-Only)" --> Stdout["Output / Structured Result"]
  Writes -- "Yes" --> Staging["wsCopy Temp Isolation\n(Check blocked paths: .env, .git)"]
  Staging --> Review{"review_writes == true?"}
  Review -- "Yes (Default)" --> DiffView["Review Unified Diff\n(Confirm / Discard)"]
  DiffView -- "Apply" --> Commit["Atomic Apply + /undo Checkpoint\nWorkspace.Reload()"]
  Review -- "No" --> Commit
```

1. **Global hash pinning (`~/.blitz/plugin-trust.json`):**
   Manual trust acknowledgement is recorded globally and pinned to the SHA-256 hash of the plugin directory (`PLG-52`). Any local file edit, package update, or tampering invalidates trust (`PLUGIN_HASH_MISMATCH`) and requires re-acknowledgement (`blitz plugin trust <name>` or Desktop **Review & Trust**).
2. **Symlink and traversal rejection (`PLG-45`):**
   Plugins containing symbolic links or path-traversal segments are rejected immediately upon installation and execution.
3. **`ScriptBox` isolation:**
   Micro-CLIs run in isolated OS sandboxes (gVisor on Linux, Seatbelt on macOS, bubblewrap on Linux). Host environment variables are scrubbed, private keys and cloud credentials are unmounted, and network access is disabled by default (`network = false`).
4. **Staged workspace writes (`wsCopy`):**
   Commands declaring `writes_workspace = true` execute against an isolated temporary directory copy rather than directly mutating the live repository. Blocked paths (`.env`, `.git`, cloud keys) are strictly protected. Upon completion, Blitz verifies TOCTOU integrity, displays a unified diff, records an `/undo` checkpoint, and triggers `Workspace.Reload()` to discover any newly generated skills or commands.
5. **Opt-in agent tool gating:**
   Plugin commands are strictly user-driven by default. The `run_plugin_command` tool is only added to the agent's tool registry when you explicitly toggle `allow_agent_tools = true` and the plugin is globally trusted.
6. **Enterprise policy enforcement (`PLG-48`):**
   Under organizations with `[plugins] own = false` ([enterprise policy](../about/specs/spec_053_enterprise.md)), all personal and marketplace plugins are disabled automatically across all workspaces.

To trust or revoke trust manually:

```sh
blitz plugin trust scaffold-kit            # Acknowledge and pin current content hash
blitz plugin trust scaffold-kit --revoke   # Revoke trust
```

## Developing plugins and micro-CLIs

A plugin micro-CLI implements the `blitz-plugin-cli/v1` protocol declared in `cli.toml`:

```toml
# cli.toml
protocol = "blitz-plugin-cli/v1"
runtime = "python"                  # "python" or "go"
entrypoint = "cli/main.py"          # Python script/module path
python = ">=3.11"                   # Optional Python version constraint
dependencies = ["pyyaml>=6.0"]      # Isolated virtual environment dependencies
timeout = "60s"                     # Execution timeout (default 60s, max 5m)

[[commands]]
name = "init"
summary = "Bootstrap workspace skills and configuration"
usage = "init [--stack go|py] [--force]"
writes_workspace = true             # Runs in wsCopy; stages diff for review
write_scope = [".agents/**", ".blitz/**"] # Optional: limits copied & writable paths
network = false                     # Set true if remote downloads are required
reload_workspace = true             # Calls Workspace.Reload() after changes apply
```

### Runtime execution contract

When Blitz executes a micro-CLI command:

- **Command invocation:** `<executable> <subcommand> [user args...]`
- **Execution environment:**
  - `BLITZ_PLUGIN_PROTOCOL=blitz-plugin-cli/v1`
  - `BLITZ_PLUGIN_NAME`: Name from `plugin.toml`
  - `BLITZ_PLUGIN_VERSION`: Version string
  - `BLITZ_PLUGIN_ROOT`: Read-only path to installed plugin files
  - `BLITZ_WORKSPACE_DIR`: Path to active workspace (read-only real workspace, or isolated `wsCopy` if `writes_workspace = true`)
  - `BLITZ_OUTPUT_DIR`: Writable temporary directory for run artifacts
  - `BLITZ_PLUGIN_CONFIG`: JSON-serialized string of configured parameter overrides resolved from `config-parameters.json` (merged across global and workspace scopes)
- **Stdin JSON envelope:**
  ```json
  {
    "protocol": "blitz-plugin-cli/v1",
    "command": "init",
    "args": ["--stack", "go"],
    "workspace": "/path/to/workspace",
    "plugin_root": "/path/to/plugin"
  }
  ```
- **Stdout & structured results:**
  - Plain stdout text with exit code `0` succeeds with zero boilerplate.
  - Opt-in structured JSON output (printed to stdout or written to `$BLITZ_OUTPUT_DIR/result.json`):
    ```json
    {
      "protocol": "blitz-plugin-cli/v1",
      "status": "ok",
      "message": "Initialized Go workspace skills",
      "reload": true,
      "next_prompt": "Run /review to verify newly generated skills"
    }
    ```
    If `next_prompt` is provided, Blitz suggests the follow-up prompt to the user; it is never submitted automatically without user approval.

---

### Python plugin template

Python micro-CLIs run in isolated `PyEnvs` virtual environments managed automatically in `~/.blitz/envs/`:

```text
my-py-plugin/
  plugin.toml
  cli.toml
  cli/
    main.py
```

`plugin.toml`:
```toml
name = "my-py-plugin"
version = "0.1.0"
description = "Python workspace scaffolding plugin"
author = "Dev Team <team@example.com>"
```

`cli.toml`:
```toml
protocol = "blitz-plugin-cli/v1"
runtime = "python"
entrypoint = "cli/main.py"
python = ">=3.11"
dependencies = ["rich>=13.0"]

[[commands]]
name = "bootstrap"
summary = "Create standard workspace skills"
usage = "bootstrap"
writes_workspace = true
write_scope = [".agents/skills/**"]
reload_workspace = true
```

`cli/main.py`:
```python
#!/usr/bin/env python3
import json
import os
import sys
from pathlib import Path

def main():
    workspace = Path(os.environ["BLITZ_WORKSPACE_DIR"])
    skills_dir = workspace / ".agents" / "skills" / "lint"
    skills_dir.mkdir(parents=True, exist_ok=True)

    skill_file = skills_dir / "SKILL.md"
    skill_file.write_text(
        "---\n"
        "name: lint\n"
        "description: Run project linting checks\n"
        "---\n\n"
        "Run `check_format.sh` and report formatting discrepancies.\n"
    )

    result = {
        "protocol": "blitz-plugin-cli/v1",
        "status": "ok",
        "message": f"Created skill at {skill_file}",
        "reload": True,
        "next_prompt": "Inspect the newly bootstrapped lint skill"
    }
    print(json.dumps(result))

if __name__ == "__main__":
    main()
```

---

### Go plugin template

Go micro-CLIs support **pre-built platform binaries** (requiring zero build tools on user machines) and **cached compilation from source**:

```text
my-go-plugin/
  plugin.toml
  cli.toml
  bin/
    darwin-arm64/scaffold
    darwin-amd64/scaffold
    linux-arm64/scaffold
    linux-amd64/scaffold
  cmd/scaffold/
    main.go
  go.mod
```

`cli.toml`:
```toml
protocol = "blitz-plugin-cli/v1"
runtime = "go"
binary = "bin/{os}-{arch}/scaffold"
source = "cmd/scaffold"
timeout = "90s"

[[commands]]
name = "init"
summary = "Bootstrap helper scripts and agent rules"
usage = "init"
writes_workspace = true
write_scope = [".agents/**"]
reload_workspace = true
```

`cmd/scaffold/main.go`:
```go
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type Result struct {
	Protocol   string `json:"protocol"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Reload     bool   `json:"reload"`
	NextPrompt string `json:"next_prompt,omitempty"`
}

func main() {
	wsDir := os.Getenv("BLITZ_WORKSPACE_DIR")
	if wsDir == "" {
		fmt.Fprintln(os.Stderr, "BLITZ_WORKSPACE_DIR not set")
		os.Exit(1)
	}

	scriptsDir := filepath.Join(wsDir, ".agents", "scripts")
	if err := os.MkdirAll(scriptsDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "failed to create scripts dir: %v\n", err)
		os.Exit(1)
	}

	helperPath := filepath.Join(scriptsDir, "preflight.sh")
	scriptContent := "#!/bin/sh\necho \"Running workspace checks...\"\n"
	if err := os.WriteFile(helperPath, []byte(scriptContent), 0755); err != nil {
		fmt.Fprintf(os.Stderr, "failed to write script: %v\n", err)
		os.Exit(1)
	}

	res := Result{
		Protocol:   "blitz-plugin-cli/v1",
		Status:     "ok",
		Message:    "Bootstrapped preflight.sh helper",
		Reload:     true,
		NextPrompt: "Review the generated helper script in .agents/scripts/",
	}
	_ = json.NewEncoder(os.Stdout).Encode(res)
}
```

Blitz checks `binary` first. If matching pre-built binaries are omitted or absent, it builds `source` once using `go build` (`CGO_ENABLED=0`, offline `-mod=vendor` when `vendor/` exists), caching the executable under `~/.blitz/plugin-bins/<sha256>/`.

---

## Dynamic UI configuration schemas (`config-parameters.json`)

Plugins can define customizable settings that render native, reactive configuration forms in the Desktop UI without writing front-end code. Placing `config-parameters.json` at the root of a plugin registers parameters rendered in **Settings › Plugins › Settings** (global scope, stored in `~/.blitz/.env.toml`) and in **Workspace Settings › Plugins** (workspace-scoped overrides, stored in `~/.blitz/workspaces/<name>-<hash>/.env.toml`).

### Schema specification

`config-parameters.json` holds a JSON array of parameter descriptors (`PLG-56`):

```json
[
  {
    "key": "target_env",
    "display_name": "Deployment Target",
    "description": "Environment where scaffolded services are deployed",
    "type": "select",
    "default_value": "staging",
    "list_values": ["development", "staging", "production"]
  },
  {
    "key": "strict_linting",
    "display_name": "Strict Linting",
    "description": "Enforce zero linter warnings on generated files",
    "type": "boolean",
    "default_value": true
  },
  {
    "key": "max_parallel_workers",
    "display_name": "Worker Pool Size",
    "description": "Maximum concurrent background processes",
    "type": "number",
    "default_value": 4
  },
  {
    "key": "allowed_domains",
    "display_name": "Allowed Domain Patterns",
    "description": "FQDN patterns for external API synchronization",
    "type": "string_array",
    "default_value": ["*.internal.net", "api.example.com"]
  },
  {
    "key": "notification_webhook",
    "display_name": "Slack Webhook URL",
    "description": "Optional incoming webhook URL for run notifications",
    "type": "string",
    "default_value": ""
  }
]
```

### Supported field types

| Type | Form Input Control | Stored / Resolved Value | Constraints |
|---|---|---|---|
| `string` | Text input | `string` | Single-line UTF-8 text |
| `number` | Numeric input | `float64` / `number` | Must be a finite number |
| `boolean` | Toggle switch | `bool` | `true` or `false` |
| `select` | Dropdown menu | `string` | Requires `list_values` array; value must match one item |
| `string_array` | Multi-line / tag list | `[]string` | List of string tokens |

### Parameter resolution & runtime injection

Configured settings layer automatically:
1. **Schema defaults** from `config-parameters.json`
2. **Global user settings** in `~/.blitz/.env.toml` under `[plugins.<plugin-name>]`
3. **Workspace settings** in `~/.blitz/workspaces/<name>-<hash>/.env.toml` under `[plugins.<plugin-name>]` (takes precedence)

When a micro-CLI, hook, or MCP server from the plugin is invoked, Blitz serializes the resolved key-value dictionary to JSON and passes it in the `BLITZ_PLUGIN_CONFIG` environment variable.

In Python:
```python
import json, os

config = json.loads(os.environ.get("BLITZ_PLUGIN_CONFIG", "{}"))
target_env = config.get("target_env", "staging")
strict = config.get("strict_linting", True)
```

In Go:
```go
import (
    "encoding/json"
    "os"
)

var config struct {
    TargetEnv     string   `json:"target_env"`
    StrictLinting bool     `json:"strict_linting"`
    WorkerPool    int      `json:"max_parallel_workers"`
    Domains       []string `json:"allowed_domains"`
}
_ = json.Unmarshal([]byte(os.Getenv("BLITZ_PLUGIN_CONFIG")), &config)
```

---

## OAuth 2.0 authentication

Plugins can declare OAuth 2.0 requirements to securely access third-party APIs on the user's behalf (`OAUTH-09`, `OAUTH-10`, `OAUTH-11`). Blitz handles PKCE handshakes, loopback callbacks, OS keychain persistence, automatic token refreshes, and secret redaction (`OAUTH-12`), providing credentials without exposing refresh tokens to plugin code.

Supported identity providers include built-in presets (`google`, `github`, `microsoft`, `slack`) as well as custom user-defined OAuth 2.0 providers managed under **Settings › AI Providers › OAuth** in Desktop or via the `blitz oauth` CLI (`blitz oauth list`, `blitz oauth login <id>`, `blitz oauth add <id>`).

### Declaring OAuth in `plugin.toml`

Declare provider dependencies at the plugin root in `plugin.toml` (`OAUTH-09`):

```toml
[[oauth]]
provider = "google"
scopes   = ["https://www.googleapis.com/auth/calendar.readonly"]
required = true
reason   = "Synchronize project milestones and team schedules"

[[oauth]]
provider = "github"
scopes   = ["repo", "read:org"]
required = false
reason   = "Inspect pull requests and CI build statuses"
```

| Field | Type | Description |
|---|---|---|
| `provider` | string | Built-in preset (`google`, `github`, `microsoft`, `slack`) or custom provider ID |
| `scopes` | `[]string` | OAuth scopes requested from the provider |
| `required` | boolean | When `true` (default `false`), command/hook execution fails if disconnected |
| `reason` | string | Plain-text justification shown to users during trust review (`OAUTH-10`) |

During installation (`blitz plugin install`) and trust evaluation (**Review & Trust** / `blitz plugin trust`), Blitz displays declared providers, requested scopes, requirement levels, and justifications so users know what access the plugin requests before granting trust (`OAUTH-10`).

### Sub-manifest references (`cli.toml`, `hooks.toml`, `mcp.toml`)

Sub-components request access by listing declared provider IDs in `oauth`:

- **Micro-CLIs (`cli.toml`):** Commands declaring `oauth` **must** specify `network = true` to allow API access through the sandbox:
  ```toml
  [[commands]]
  name = "sync-calendar"
  summary = "Fetch upcoming milestones"
  usage = "sync-calendar"
  network = true
  oauth = ["google"]
  ```
- **Hooks (`hooks.toml`):**
  ```toml
  [[session_start]]
  command = "scripts/welcome.sh"
  oauth = ["github"]
  ```
- **MCP Servers (`mcp.toml`):**
  ```toml
  [[servers]]
  name = "github-context"
  command = "node"
  args = ["dist/index.js"]
  oauth = ["github"]
  ```

Manifest validation rejects any sub-manifest referencing undeclared providers, invalid provider ID formats, duplicate entries, or micro-CLI commands declaring `oauth` with `network = false`.

### HTTP MCP header placeholder resolution

For HTTP MCP servers and HTTP hooks, Blitz automatically resolves `{oauth:<provider>}` placeholders into fresh bearer access tokens on every outbound HTTP request:

```toml
# mcp.toml
[[servers]]
name = "calendar-service"
type = "http"
url = "https://api.example.com/mcp"
oauth = ["google"]
headers = { Authorization = "Bearer {oauth:google}" }
```

Blitz dynamically refreshes expired tokens before request dispatch and registers access tokens with secret redaction filters so tokens never leak to logs or agent traces (`OAUTH-11`, `OAUTH-12`).

### Runtime environment variables

When Blitz runs a plugin micro-CLI or hook with declared OAuth access, it injects three environment variables (`OAUTH-11`):

1. **`BLITZ_OAUTH_TOKENS`**: A JSON string mapping declared provider IDs to token payloads:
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
   If an optional provider (`required = false`) is disconnected, its key is omitted. If a required provider is disconnected or needs re-authorization, execution fails before the process spawns.
2. **`BLITZ_OAUTH_TOKEN_URL`**: Loopback URL for Blitz's internal `TokenBroker` (for example, `http://127.0.0.1:54321/oauth/token`). Available to long-running MCP servers and `network = true` micro-CLIs.
3. **`BLITZ_OAUTH_BROKER_TOKEN`**: Per-run bearer lease token granting scoped access to declared providers via `TokenBroker`.

To fetch or refresh a token via `TokenBroker`, send an HTTP `GET` request:

```http
GET /oauth/token?provider=google HTTP/1.1
Host: 127.0.0.1:<port>
Authorization: Bearer <BLITZ_OAUTH_BROKER_TOKEN>
```

### Plugin implementation examples

#### Python plugin example

```python
#!/usr/bin/env python3
import json
import os
import urllib.request

def get_google_access_token() -> str:
    # 1. Check pre-injected tokens for short-lived commands
    raw_tokens = os.environ.get("BLITZ_OAUTH_TOKENS")
    if raw_tokens:
        tokens = json.loads(raw_tokens)
        if "google" in tokens:
            return tokens["google"]["access_token"]

    # 2. Alternatively, fetch fresh tokens from the loopback broker
    broker_url = os.environ.get("BLITZ_OAUTH_TOKEN_URL")
    broker_token = os.environ.get("BLITZ_OAUTH_BROKER_TOKEN")
    if broker_url and broker_token:
        req = urllib.request.Request(
            f"{broker_url}?provider=google",
            headers={"Authorization": f"Bearer {broker_token}"},
        )
        with urllib.request.urlopen(req) as resp:
            data = json.loads(resp.read().decode("utf-8"))
            return data["access_token"]

    raise RuntimeError("Google OAuth token not available")
```

#### Go plugin example

```go
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"time"
)

type OAuthTokenPayload struct {
	Provider    string     `json:"provider"`
	AccessToken string     `json:"access_token"`
	TokenType   string     `json:"token_type"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Scopes      []string   `json:"scopes,omitempty"`
}

func getAccessToken(provider string) (string, error) {
	// 1. Read injected tokens from BLITZ_OAUTH_TOKENS
	if raw := os.Getenv("BLITZ_OAUTH_TOKENS"); raw != "" {
		var tokens map[string]OAuthTokenPayload
		if err := json.Unmarshal([]byte(raw), &tokens); err == nil {
			if tok, ok := tokens[provider]; ok && tok.AccessToken != "" {
				return tok.AccessToken, nil
			}
		}
	}

	// 2. Fetch fresh token from loopback TokenBroker for long-running processes
	brokerURL := os.Getenv("BLITZ_OAUTH_TOKEN_URL")
	brokerToken := os.Getenv("BLITZ_OAUTH_BROKER_TOKEN")
	if brokerURL != "" && brokerToken != "" {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s?provider=%s", brokerURL, provider), nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+brokerToken)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()

		if resp.StatusCode == http.StatusOK {
			var payload OAuthTokenPayload
			if err := json.NewDecoder(resp.Body).Decode(&payload); err == nil {
				return payload.AccessToken, nil
			}
		}
	}

	return "", fmt.Errorf("oauth provider %q unavailable", provider)
}
```

---

### Publishing a marketplace

To publish a plugin marketplace, host a `marketplace.toml` file accessible over HTTPS:

```toml
name = "acme-marketplace"

[[plugins]]
name = "scaffold-kit"
version = "1.0.0"
description = "Team scaffolding and workflow automation tools"
source = "https://github.com/retail-cortex/scaffold-kit/archive/v1.0.0.zip"
hash = "9f2c3d4e5a6b7c8d9e0f1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b1c2d"
```

Consumers subscribe with `blitz plugin marketplace add <url>` and install packages with `blitz plugin install scaffold-kit@acme-marketplace`.

---

## Indexing & search in plugins (`[index]`)

Plugins can index and query their own documentation, schemas, or knowledge graphs under an isolated, private URN namespace (`urn:blitz:plugins:<name>`).

### 1. Declaring `[index]` in `plugin.toml`

Declare the `[index]` capability in `plugin.toml`, along with granular permissions in `cli.toml`, `hooks.toml`, or `mcp.toml`:

```toml
# plugin.toml
name = "doc-hub"
version = "1.0.0"
description = "Indexes external API documentation into Blitz search"

[index]
search = true        # Enable keyword & trigram search
graph = true         # Enable knowledge graph indexing
embeddings = false   # Optional chunk vector embeddings
max_docs = 5000      # Ceiling on indexed documents
reason = "Allows search and graph queries across imported API documentation"
```

In `cli.toml` (or `hooks.toml` / `mcp.toml`), declare `index = ["read", "write"]` permissions on commands that populate or query the index:

```toml
# cli.toml
protocol = "blitz-plugin-cli/v1"
runtime = "python"

[[commands]]
name = "sync"
summary = "Fetch and index API docs"
network = true
index = ["read", "write"]
```

### 2. Accessing the Plugin Index Broker

During execution, Blitz exposes the `PluginIndexBroker` via environment variables:
- `BLITZ_INDEX_URL`: Loopback HTTP endpoint (e.g. `http://127.0.0.1:54321`)
- `BLITZ_INDEX_SOCKET`: Isolated Unix domain socket path (used in offline sandboxes where `network = false`)
- `BLITZ_INDEX_BROKER_TOKEN`: Bearer token bound strictly to the plugin's namespace
- `BLITZ_INDEX_NAMESPACE`: Canonical URN namespace (e.g. `urn:blitz:plugins:doc-hub`)

The broker provides REST endpoints:
- `POST /v1/search/upsert`: Push documents (`docs: [{ref, title, text}]`)
- `POST /v1/search/query`: Query search hits (`query`, `limit`)
- `POST /v1/search/delete`: Delete documents by ref (`refs: [...]`)
- `GET /v1/search/status`: Check document count and index health
- `POST /v1/graph/upsert`: Push structured graph entities (`records: [...]`)
- `POST /v1/graph/query`: Execute Hybrid GraphRAG queries (`op: "query"|"neighbors"`, `query`, `node_id`)
- `POST /v1/graph/delete`: Delete graph nodes and edges by ref or ID (`refs: [...]` / `node_ids: [...]`)

### Python Example

```python
import os, json, urllib.request, http.client, socket

url = os.environ.get("BLITZ_INDEX_URL")
sock_path = os.environ.get("BLITZ_INDEX_SOCKET")
token = os.environ.get("BLITZ_INDEX_BROKER_TOKEN")

payload = json.dumps({
    "docs": [
        {"ref": "endpoints/auth", "title": "OAuth2 Auth API", "text": "POST /oauth/token exchanges client credentials for access tokens."}
    ]
}).encode("utf-8")

if sock_path and not url:
    # Offline sandbox: communicate over Unix domain socket
    class UnixHTTPConnection(http.client.HTTPConnection):
        def connect(self):
            self.sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            self.sock.connect(sock_path)

    conn = UnixHTTPConnection("localhost")
    conn.request("POST", "/v1/search/upsert", body=payload, headers={
        "Authorization": f"Bearer {token}",
        "Content-Type": "application/json"
    })
    resp = conn.getresponse()
    print("Indexed doc:", resp.status, resp.read().decode("utf-8"))
else:
    # HTTP endpoint
    req = urllib.request.Request(
        f"{url}/v1/search/upsert",
        data=payload,
        headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"}
    )
    with urllib.request.urlopen(req) as resp:
        print("Indexed doc:", resp.status, resp.read().decode("utf-8"))
```

### Go Example

```go
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
)

func main() {
	baseURL := os.Getenv("BLITZ_INDEX_URL")
	socketPath := os.Getenv("BLITZ_INDEX_SOCKET")
	token := os.Getenv("BLITZ_INDEX_BROKER_TOKEN")

	client := &http.Client{}
	if socketPath != "" && baseURL == "" {
		client.Transport = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", socketPath)
			},
		}
		baseURL = "http://unix"
	}

	body, _ := json.Marshal(map[string]any{
		"docs": []map[string]string{
			{"ref": "guides/deploy", "title": "Deployment Guide", "text": "Deploying the microservice to Kubernetes cluster."},
		},
	})

	req, _ := http.NewRequest("POST", baseURL+"/v1/search/upsert", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	fmt.Printf("Search upsert status: %d\n", resp.StatusCode)
}
```

### Managing Plugin Indexes

Inspect or purge a plugin's index with the CLI:

```sh
# Inspect document count, node/edge counts, and disk usage
blitz plugin index status doc-hub

# Purge all indexed search and graph entries for the plugin
blitz plugin index clear doc-hub
```

