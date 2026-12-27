---
title: JetBrains
weight: 36
---

The Blitz plugin for JetBrains IDEs brings the coding agent beside your code in IntelliJ Platform IDEs (`2024.3+`, `since-build="243"`). It attaches to the local [`blitzd`](service.md) service over Connect RPC (or via `blitz acp`) and embeds the shared `apps/desktop/web` UI inside a JCEF tool window without duplicating engine logic. Source: `apps/jetbrains`.

## Install

Build the installable plugin archive hermetically with Bazel:

```bash
bazel build //apps/jetbrains:blitz_jetbrains
```

This produces `bazel-bin/apps/jetbrains/blitz_jetbrains.zip` (using `rules_java` remote JDK 21, `rules_kotlin`, pinned IntelliJ Platform `2024.3` compile-only SDK jars, and `rules_pkg`). Install it in any JetBrains IDE (`2024.3+`) via **Settings → Plugins → Gear Icon → Install Plugin from Disk...**.

To run all JUnit 5 unit tests and archive verification checks:

```bash
bazel test //apps/jetbrains:all
```

During local UI development, you can override the bundled web assets directory by setting `BLITZ_WEB_DIR=/path/to/dist` in the IDE environment.

## Using it

- **Blitz Tool Window.** Opens on the right anchor (`id="Blitz"`, `com.retailcortex.blitz.BlitzToolWindowFactory`) and renders the same conversation, approvals, plans, and background tasks as the [desktop app](desktop/_index.md) and [VS Code extension](vscode.md).
- **Approvals.** **Show in the editor** opens each proposed change in JetBrains' native side-by-side diff viewer (`PatchApplier`).
- **Context & Actions.** Available from **EditorPopupMenu** and **ProjectViewPopupMenu**:
  - **Open Blitz Chat** (`com.retailcortex.blitz.OpenChat`): focus the Blitz tool window.
  - **Blitz: Add Selection to Chat** (`com.retailcortex.blitz.AddSelection`, `⌘⌥B` on macOS / `Ctrl+Alt+B` elsewhere): send the selected code range to the composer.
  - **Blitz: Add File to Chat** (`com.retailcortex.blitz.AddFile`): mention the current file in the composer.
- **Links.** File links in chat open directly in the IDE at their line and column.
- **Settings.** Configured under **Settings → Tools → Blitz** (`com.retailcortex.blitz.settings`).
