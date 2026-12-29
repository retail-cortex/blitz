---
title: Blitz 1.6.0
weight: 11
---

Blitz 1.6.0 adds **inline review comments on specs, visual Markdown files, and plans** (`REV-01`–`REV-04`), a **spec-aware GitHub PR Steward** (`STWD-01`–`STWD-03`), **automatic cross-session knowledge distillation** (`MEM-01`–`MEM-03`), **scoped remote control via Slack Socket Mode and direct mTLS / org relay** (`REM-01`–`REM-03`), and a **native JetBrains IDE plugin** (`JB-01`–`JB-03`).

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it (including `blitz-jetbrains.zip`) from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.6.0).
2. Restart the Blitz service when prompted so the updated daemon and runtime take effect.
3. For JetBrains IDEs (`2024.3+`), install the Blitz plugin and ensure `blitzd` is running (`blitz service start`).

### What's new & better

- **Inline review comments tied to specs & plans (`REV-01`–`REV-04`).**
  - Leave line- and selection-anchored inline comments inside the visual Markdown editor (`VisualEditor.tsx`), Studio's Specs pane (`SpecsPane.tsx`), and interactive `/plan` reviews (`PlanReviewBox.tsx`) before execution.
  - Unresolved `/plan` comments automatically flow back into the next agent turn for revision prior to `CarryOutPrompt` execution.
  - Spec review comments persist in `.agents/.ledger/` via `WorkspaceService` (`ListSpecComments`, `AddSpecComment`, `ResolveSpecComment`), and unresolved blocking comments surface in `SpecsPane` and `blitz spec verify`.
- **Spec-aware PR Steward (`STWD-01`–`STWD-03`).**
  - Added `blitz spec steward --base <ref> --format json`, combining read-only spec drift and requirement ID traceability verification, AST+LSP change-impact scanning, and optional capped Frontier diff critique.
  - Updated `action/action.yml` and `action/blitz-action.sh` with `steward` mode to post diff-anchored inline PR review comments and fail CI on spec drift or untraced requirements.
- **Automatic cross-session knowledge distillation (`MEM-01`–`MEM-03`).**
  - Background distillation hooks into context compaction and session end on the workspace background workGroup (using the `lightweight` tier when tiering is enabled), deduplicating extracted facts and preferences against existing `remember` notes and `.agents/EXPERIENCE.md` and surfacing human-gated proposals in `/reflect`.
- **Remote control, Slack Socket Mode & mTLS / org relay (`REM-01`–`REM-03`).**
  - Added `pkg/remote/` with SHA-256 hashed scoped bearer tokens (`observe`, `approve`, `run`), strict fail-closed procedure checks, and `DECISION_ALWAYS` disabled remotely by default.
  - Supports outbound-only **Slack Socket Mode** (strict `user_id` allowlist) and direct **mTLS** / outbound org-relay streaming without Tailscale or third-party mesh VPNs.
  - Connectivity- and sleep-aware exponential backoff with full jitter pauses offline dials, stops immediately on `401`/`403`/revoked-cert errors, and surfaces remote status in `blitzd`, `blitz-tray`, Desktop Studio, and `blitz service status`.
- **Native JetBrains plugin (`JB-01`–`JB-03`).**
  - Generalized `apps/desktop/web/src/host.ts` so VS Code and JetBrains JCEF hosts share the same web bundle.
  - Added `apps/jetbrains/`—a thin Kotlin/JVM IntelliJ Platform (`2024.3+`) plugin built, tested, and packaged hermetically via Bazel (`bazel build //apps/jetbrains:blitz_jetbrains`, `bazel test //apps/jetbrains:all`) hosting the Blitz web UI in a JCEF tool window with live Look & Feel theme sync, native diff previews, file navigation, and `blitzd` Connect RPC / `blitz acp` bridging.
