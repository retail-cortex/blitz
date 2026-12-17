# Blitz for JetBrains IDEs

Blitz, the coding agent, beside your code in IntelliJ Platform IDEs (`2024.3+`). The plugin attaches to the local `blitzd` service over Connect RPC (or via `blitz acp`) and embeds the shared `apps/desktop/web` UI inside a JCEF tool window without duplicating engine logic.

- **Blitz Tool Window**: the same conversation, approvals, plans, and background tasks as the desktop app and VS Code extension.
- **Approvals**: **Show in the editor** opens each proposed change in JetBrains' native side-by-side diff viewer.
- **Context**: **Blitz: Add Selection to Chat** (⌘⌥B, or Ctrl+Alt+B) sends the selected code range to the composer; **Blitz: Add File to Chat** mentions the current file.
- **Links**: file links in chat open directly in the IDE at their line and column.

## Building, Testing, and Packaging

Built, tested, and packaged hermetically via Bazel (using `rules_java` remote JDK 21, `rules_kotlin` Kotlin 2.x, pinned IntelliJ Platform `2024.3` compile-only SDK jars, and `rules_pkg`)—no host Java or Gradle installation is required.

```bash
# Build the installable plugin archive (bazel-bin/apps/jetbrains/blitz_jetbrains.zip)
bazel build //apps/jetbrains:blitz_jetbrains

# Run all JUnit 5 unit tests and archive contents verification
bazel test //apps/jetbrains:all
```

Install `bazel-bin/apps/jetbrains/blitz_jetbrains.zip` in any JetBrains IDE (`2024.3+`) via **Settings → Plugins → Gear Icon → Install Plugin from Disk...**.

During local UI development, you can override the bundled web assets directory by setting `BLITZ_WEB_DIR=/path/to/dist` in the IDE environment.
