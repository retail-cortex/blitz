# Blitz for JetBrains IDEs

Blitz, the coding agent, beside your code in IntelliJ Platform IDEs (`2024.3+`). The plugin attaches to the local `blitzd` service over Connect RPC (or via `blitz acp`) and embeds the shared `apps/desktop/web` UI inside a JCEF tool window without duplicating engine logic.

- **Blitz Tool Window**: the same conversation, approvals, plans, and background tasks as the desktop app and VS Code extension.
- **Approvals**: **Show in the editor** opens each proposed change in JetBrains' native side-by-side diff viewer.
- **Context**: **Blitz: Add Selection to Chat** (⌘⌥B, or Ctrl+Alt+B) sends the selected code range to the composer; **Blitz: Add File to Chat** mentions the current file.
- **Links**: file links in chat open directly in the IDE at their line and column.

## Building and Verifying

Requires JDK 21 (IntelliJ Platform `2024.3+`) and Gradle `8.x` (or `./gradlew`).

```bash
bazel build //apps/jetbrains:web_bundle
cd apps/jetbrains
./gradlew check verifyPlugin buildPlugin
```

During development, you can override the bundled web assets directory with `-PblitzWebBundleDir=/path/to/dist` or `BLITZ_WEB_DIR`.
