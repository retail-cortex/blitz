---
title: Configure the desktop app
weight: 2
---

The desktop app's Settings drawer gives you full control over AI models, provider credentials, appearance, assistant personalities, global tools, and system services.

To open Settings in the desktop app, click the gear icon in the top right, or press `⌘,` (`Ctrl+,` on Windows and Linux).

> **Keychain Security**: Every API key and credential stored in Settings stays in your OS keychain (macOS Keychain, Linux Secret Service / Keyring, Windows Credential Manager). Credentials never touch disk in plaintext.

## Settings Sections

Explore the configuration options by area:

- [**AI Providers & Keys**](ai-providers.md) — Configure Gemini, Anthropic, OpenAI, Custom Gateways, Model Tiering, and OAuth 2.0.
- [**AI Personalization**](personalization.md) — Customize assistant personality profiles, tone, and speech/voice synthesizers.
- [**Appearance**](appearance.md) — Choose light/dark themes (Material 3, One Dark Pro, One Light), fonts, and layout densities.
- [**Resources**](resources.md) — Manage global agents, skills, evals, and database connectors & MCP servers.
- [**Plugins & Marketplaces**](plugins.md) — Install trusted plugins, configure OAuth tokens, and browse remote marketplaces.
- [**Browser Profiles**](browser.md) — Manage isolated browser profiles, cookies, and website authentication for tools.
- [**Scheduled Jobs**](jobs.md) — Review scheduled background tasks, concurrency limits, and execution quotas.
- [**Permissions & Secrets**](permissions.md) — Audit tool permission rules and manage workspace and global keychain secrets.
- [**System & About**](system.md) — Inspect background daemon health, tray controls, log files, and licenses.
- [**Workspace Settings**](workspace-settings.md) — Per-workspace overrides, language server toolchains, external directories, and .env.toml.

## The "Show advanced" Toggle

At the top right of the Settings drawer is the **Show advanced** toggle. When switched off, Settings presents a streamlined set of daily options. When switched on, advanced sections such as custom HTTP header injection, low-level process parameters, and direct `.env.toml` code editing become accessible.
