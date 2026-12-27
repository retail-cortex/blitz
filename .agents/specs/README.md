# Blitz Specifications

Blitz is a zero-gimmick, high-performance Go coding agent (kind: software) comprising a fast CLI, a local background daemon, and an Electron desktop IDE.

## Index

- [001-overview.md](001-overview.md) — Purpose, target audience, performance targets, execution isolation, and shared project quality gates.
- [002-monorepo-toolchain.md](002-monorepo-toolchain.md) — Bazel build system, workspace structure, dependency isolation rules, licensing, and CI gates.
- [003-security-sandboxing.md](003-security-sandboxing.md) — OS sandboxing (Bubblewrap/Seatbelt), interactive approval broker, filesystem boundaries, and OS keychain credential storage.
- [004-engine-core.md](004-engine-core.md) — Agent engine, multi-provider model routing (Gemini, Anthropic, OpenAI, Ollama), turn lifecycle, and context compaction.
- [005-service-daemon.md](005-service-daemon.md) — Background daemon (`blitzd`), Connect RPC protocol, multi-client session coordination, and scheduled workers.
- [006-cli-tui.md](006-cli-tui.md) — Terminal interactive REPL (`blitz`), one-shot execution, slash commands, and streaming JSON scriptability.
- [007-desktop-app.md](007-desktop-app.md) — Electron desktop IDE environment, file tree navigation, diff inspection, and session integration.
- [008-prompt-optimizer.md](008-prompt-optimizer.md) — Per-session prompt and tool-output optimizer: coding and general profiles, request-time pruning, savings telemetry, `/optimize`.
- [009-model-tiering.md](009-model-tiering.md) — Opt-in complexity-based model tiering and Hub-and-Spoke escalation: agent `tier` frontmatter, provider tier resolution, waterfall/budget escalation, edge compression, asymmetric review, cache-key isolation, `/tiers`.
- [010-inline-review-comments.md](010-inline-review-comments.md) — Inline review comments on `/plan` outputs, visual Markdown documents, and `.agents/specs/`, persisted in `.agents/.ledger/`.
- [011-spec-pr-steward.md](011-spec-pr-steward.md) — Spec-aware PR Steward (`blitz spec steward`) combining spec traceability, AST+LSP impact scan, and Frontier diff critique with inline PR comments.
- [012-knowledge-distillation.md](012-knowledge-distillation.md) — Automatic background cross-session knowledge distillation at compaction/session end with human-gated `.agents/EXPERIENCE.md` proposals.
- [013-remote-control-bridge.md](013-remote-control-bridge.md) — Scoped remote control over Slack Socket Mode and mTLS/org-relay (no Tailscale) with connectivity- and sleep-aware exponential backoff.
- [014-jetbrains-plugin.md](014-jetbrains-plugin.md) — Thin Kotlin/JVM JetBrains IDE plugin (`apps/jetbrains/`) hosting `apps/desktop/web` in JCEF and talking to `blitzd` over Connect RPC / ACP.
- [015-tabular-data-viz.md](015-tabular-data-viz.md) — Tabular data display, inline editing, Excel export, and Vega-Lite data visualization across engine, RPC, Desktop, and CLI.
- [016-sift-self-improvement.md](016-sift-self-improvement.md) — SIFT recursive self-improvement (`/si`), prompt/habit optimization, `code-review` skill & `verifyDiff` bridge, budget controls, and disaggregated worktree event loop.
- [017-skill-evals-parity.md](017-skill-evals-parity.md) — Skill Evals parity: AI eval & scenario drafting for skills, Studio coverage discovery, and post-run skill instruction refinement.
- [018-sift-artifact-targets.md](018-sift-artifact-targets.md) — SIFT artifact-wide targets (`agent:`, `skill:`, `script:`, `eval:`, `scenarios:`, `rule:`, `guardrail:`, `workflow:`, `worker:`, `command:`), Meta-Eval anti-reward-hacking, and quote-aware `/si` parsing.
- [019-sift-studio-and-events.md](019-sift-studio-and-events.md) — Daemon-owned background SIFT runs (`WatchSelfImproveRun`), live Desktop eventing (`SelfImproveCard`, Status Bar pill), SIFT Configuration Panel, and Studio integration.
- [020-scratch-pad.md](020-scratch-pad.md) — Persistent, typed scratch files scoped to workspace or global, served via `ScratchService` with Desktop, CLI, and sandboxed agent integration.
- [021-environment-toolchain.md](021-environment-toolchain.md) — Workspace environment detection, isolated `~/.blitz` toolchain/LSP installation (Go, Node.js, pnpm, TypeScript, Python, Rust, R, Starlark), per-workspace version management, and in-app setup UX.
- [022-oauth-providers.md](022-oauth-providers.md) — First-class OAuth 2.0 presets and custom providers with PKCE loopback flows, OS keychain persistence, automatic refresh, plugin token broker injection, Connect RPC, Desktop UI, and CLI parity.
- [023-urn-plugin-indexing.md](023-urn-plugin-indexing.md) — URN-namespaced plugin indexing (`urn:blitz:plugins:<name>`), CPU-safe phased indexing governor, schema v3 graph FTS5 optimization, scoped `PluginIndexBroker`, and federated search/graph routing.
