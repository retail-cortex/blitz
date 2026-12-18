# 014. Native JetBrains Plugin

Status: draft
Depends on: 001-overview.md, 002-monorepo-toolchain.md, 005-service-daemon.md, 007-desktop-app.md

## Context
Blitz currently supports JetBrains IDEs via `blitz acp`, whereas `apps/vscode/` provides a thin webview-proxy extension sharing live `blitzd` sessions and diff views. A native JetBrains plugin (`apps/jetbrains/`) should reuse `apps/desktop/web` and `blitzd` Connect RPC / ACP without duplicating engine logic in Java/Kotlin or violating `apps/` isolation rules.

## Goals
- Deliver a thin Kotlin/JVM JetBrains plugin (`apps/jetbrains/`, IntelliJ Platform `2024.3+`, JDK 17/21) hosting `apps/desktop/web` in a JCEF panel.
- Generalize `apps/desktop/web/src/host.ts` so the same web bundle runs in Electron, VS Code, and JetBrains.

## Non-goals
- Rewriting Blitz engine, spec, or tool logic in Java/Kotlin.
- Importing `pkg/engine` or violating `bazel run //tools:check_deps`.

## Requirements
- `JB-01`: `apps/desktop/web/src/host.ts` must abstract host-specific bridge calls so VS Code and JetBrains JCEF hosts share the same web bundle without regressing `apps/vscode/`.
- `JB-02`: `apps/jetbrains/` must implement a thin Kotlin/JVM IntelliJ Platform (`2024.3+`) plugin that embeds the `apps/desktop/web` bundle in a JCEF tool window and communicates with `blitzd` via Connect RPC / `blitz acp`.
- `JB-03`: `apps/jetbrains/` must build, test, and package hermetically via Bazel (`bazel build //apps/jetbrains:blitz_jetbrains`, `bazel test //apps/jetbrains:all`, no host JDK or Gradle required) and pass `bazel run //tools:check_deps` isolation checks.

## Done when
`bazel build //apps/jetbrains:blitz_jetbrains` and `bazel test //apps/jetbrains:all` pass hermetically, `apps/desktop/web` works in both VS Code and JetBrains JCEF, and `tools/check_deps` passes.
