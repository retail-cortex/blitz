---
title: Blitz 1.8.0
weight: 1
---

Blitz 1.8.0 delivers a **workspace-wide `pkg/` modularity and code-quality pass**, **circuit-breaker and backoff observability hooks**, **PTY terminal `-race` hardening**, **graph-verified `code-review` skill checks**, and **94.9% Linux race-enabled test coverage**.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.8.0).
2. Restart the Blitz service when prompted so the updated daemon and runtime take effect.

### What's new & better

- **Package Modularity & Static Audit Across `pkg/`.**
  - Audited and refactored 39+ Go and TypeScript/React packages under `pkg/` against `go.audit`, `typescript.audit`, and `react.audit` while preserving all public package APIs and `@blitz/webui` barrel exports (`0` breaking signature changes across `apps/`).
  - Split oversized source files into smaller, focused modules across `pkg/webui` (`buttons.tsx`, `dialog.tsx`, `menu.tsx`, `floating.tsx`, `menuMath.ts`, `Drawer.tsx`), `pkg/service/server` (`server_workspace.go`, `session_*.go`, `connectors_query.go`, `enterprise_catalog.go`, `files_table.go`, `orgjobs_runs.go`, `worker_runs.go`, `workspace_git_*.go`), `pkg/enterprise/enterprisetest` (`provider.go`, `service_*.go`), `pkg/config` (`providers_edit.go`, `settings_values.go`), `pkg/docx` (`inline.go`, `math_lex.go`), `pkg/plugins` (`archive.go`, `importer_gemini.go`), `pkg/service` (`runjob_env.go`, `runjob_io.go`), `pkg/terminal` (`manager.go`), `pkg/images` (`store_expand.go`), `pkg/orgsync` (`git.go`), `pkg/packages` (`add.go`), `pkg/remote` (`errors.go`, `status.go`), and `pkg/i18n` (`localizer.go`).
- **Breaker & Backoff Lifecycle Telemetry.**
  - Added additive lifecycle hooks and state/counter snapshots to `pkg/engine/breaker` (`Hooks`, `NewWithHooks`, `State`, `Stats`, `String`) and `pkg/remote` (`BackoffHooks`) using Blitz's existing lightweight primitives with zero new external dependencies.
- **Graph-Verified `code-review` & Coverage Skill Updates.**
  - Updated `pkg/engine/skills/builtin/code-review` (`SKILL.md` and `references/checklist.md`) to require workspace knowledge graph neighbor inspection (`graph_workspace`) and Bazel reverse-dependency (`rdeps`) verification before and after edits, ensuring dead or orphaned functions are cleanly removed.
  - Updated `.agents/skills/verify-coverage/SKILL.md` to enforce per-package `--config=race` coverage verification alongside the global CI floor.

### Fixes & hardening

- **PTY Terminal Data Race Fix (`pkg/terminal`).**
  - Fixed a `-race` data race in `Terminal.finish()` and refactored session lifecycle management into `pkg/terminal/manager.go`, verified across macOS and Linux PTY execution.
- **Test Coverage & Cross-Platform Verification.**
  - Closed unit-test and edge-case coverage gaps across `pkg/acp`, `pkg/api`, `pkg/client`, `pkg/config`, `pkg/enterprise`, `pkg/images`, `pkg/jobspec`, `pkg/loginitem`, `pkg/orgsync`, `pkg/remote`, `pkg/service`, `pkg/service/server`, `pkg/service/servicetest`, `pkg/terminal`, `pkg/webui`, `pkg/wininstall`, and `pkg/xlsx`.
  - Verified full Linux `--config=race` test and coverage execution in Colima Ubuntu 24.04 (`136 / 137` targets passing, `1` macOS-only packaging test skipped and verified on macOS), achieving **94.9% line coverage** across `133,318` lines in `104` packages (above the `94.0%` floor).
