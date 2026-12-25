---
title: Blitz 1.8.0
weight: 1
---

Blitz 1.8.0 delivers **in-app toolchain & LSP management (including Starlark `starpls`)**, **orthogonal 6-agent consolidation and progressive skills with execution-tree validation**, **Gemini Nano Banana 3 (8K) & model deprecation indicators**, **Desktop Settings, MenuBar, About & Studio refinements (SIFT run deletion, dynamic plugin parameters, pane ordering)**, a **workspace-wide `pkg/` modularity pass**, **circuit-breaker and backoff observability hooks**, and **PTY terminal `-race` hardening**.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.8.0).
2. Restart the Blitz service when prompted so the updated daemon and runtime take effect.

### What's new & better

- **In-App Toolchain & LSP Management (Spec 021) + Starlark LSP.**
  - Added native toolchain management (`pkg/toolchain/`) supporting 8 developer tools with version-pin detection (`.tool-versions`, `.nvmrc`, `.node-version`, `.python-version`, `rust-toolchain.toml`, `package.json`, `go.mod`), isolated installs to `~/.blitz/tools` and `~/.blitz/bin` with SHA-256 verification and atomic promotion, and `[toolchain]` configuration.
  - Added Connect RPC `EnvironmentService` (`proto/blitz/v1/environment.proto`), `blitz env` CLI commands, `blitz doctor` integration, Desktop `EnvironmentCard`, `EditorLspBar`, status bar server pill, `LanguageServers` toolchain list, and `en-US`/`es`/`fr-CA` translations.
  - Added Starlark LSP (`starpls`) support in the backend LSP engine and CodeMirror syntax highlighting in the Desktop editor.
- **Orthogonal 6-Agent Architecture, Progressive Skills & Execution-Tree Harness.**
  - Consolidated built-in agents into 6 non-overlapping specialists (`conductor` default orchestrator, `architect`, `sentinel`, `fabricator`, `seeker`, and `arbiter`) with strict least-privilege tool boundaries, `{agency_instructions}`, and frontmatter `skills:` linkages, converting sequential workflows (`planning`, `project-setup`, `spec-writer`, `agent-creator`, `harness-maintain`) and merged stacks (`python` with `uv`, `sql` with connector queries, `blitz-config`) into progressive in-context skills (`skill:` and `tier:` slash-command frontmatter).
  - Expanded built-in skills (`go`, `python`, `typescript`, `react`, `r`, `sql`, `playwright`, `testing-tdd`, `code-review`, `git-workflow`, `mermaid`, `agent-creator`, `planning`) with deep testability seam patterns, stack test framework references (`r/references/testing.md`, `playwright/references/patterns-and-fixtures.md`, `testing-tdd/references/testability-and-frameworks.md`), a compiled `playwright.audit` analyzer, `testthat` state/branching checks in `r.audit`, and `--help` support in `skillaudit`.
  - Added `pkg/engine/treeeval` (`//pkg/engine/treeeval:treeeval_test`) to validate multi-agent execution-tree trajectories, progressive skill loading, and `skillaudit` output quality hermetically and live against `gemini/gemini-3.8-flash` or `BLITZ_EVAL_MODEL`.
- **Gemini Nano Banana 3, Helium Pricing & Model Deprecation Indicators.**
  - Added `gemini-nano-banana-3` with 8K image generation support, Gemini Helium default pricing, and catalog deprecation dates with visual deprecation badges across CLI and Desktop model pickers.
- **Desktop Settings, Studio, SIFT Run Deletion & Dynamic Plugin Settings.**
  - Refined the Desktop MenuBar (workspace name and `mdiTuneVariant` Studio toggle), reorganized Settings into 10 vertical tabs with 5 Appearance cards and reordered Permissions (including Windows/PowerShell read-only sandbox commands), moved Secrets under Guardrails and Plugins under Resources in Studio, placed AI **Draft** at the top of Agent/Skill editors, added SIFT run deletion (`DeleteSelfImproveRun`) with worktree cleanup, added `PaneOrderControl` for customizable pane ordering, updated the About page with `blitz-droid.png` in a two-column Info | Image layout, and added dynamic plugin `config-parameters.json` schema forms and `BLITZ_PLUGIN_CONFIG` runtime propagation.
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
