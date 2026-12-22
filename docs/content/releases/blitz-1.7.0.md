---
title: Blitz 1.7.0
weight: 1
---

Blitz 1.7.0 introduces **Scratch Pad & Typed Scratch Files** (`SCR-01`–`SCR-13`, Spec 020), **Full R Language Support** across LSP, Knowledge Graph, Desktop IDE, and the built-in `r` skill with `r.audit`, **Go Built-in Skill v2.1.0** with enterprise project layouts and SDLC checks, **Dynamic Sub-Agent Routing** in the Blitz router, relicensing to the **MIT + NO CLAUDE License (`MITNC-1.0`)**, and a fix for **per-tab source scroll position isolation** in the Desktop editor.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.7.0).
2. Restart the Blitz service when prompted so the updated daemon, protobuf `ScratchService`, and runtime take effect.

### What's new & better

- **Scratch Pad & Typed Scratch Files (`SCR-01`–`SCR-13`, Spec 020).**
  - **Workspace & Global Scratches**: Create, edit, list, rename, promote, and delete typed scratch files (`txt`, `md`, `sql`, `go`, `py`, `ts`, `tsx`, `js`, `sh`, `json`, `yaml`, `toml`, `r`, `rmd`, `qmd`, and more) stored under `~/.blitz/workspaces/<workspace-id>/scratches/` (workspace scope) or `~/.blitz/scratches/` (global scope) with strict `0700`/`0600` permissions, atomic `O_CREATE|O_EXCL` sequential naming (`scratch[_N].<ext>`), and rotating quick buffers (`buffer_1.txt`–`buffer_5.txt`).
  - **Connect RPC, Daemon Watcher & CLI**: Added `ScratchService` (`proto/blitz/v1/scratch.proto`) with live directory watching (`pkg/scratch`), auth/authz and fail-closed remote token guards (`pkg/service/server/scratch.go`), client helpers (`pkg/client/scratch.go`), and `blitz scratch list|new|path` CLI commands (`apps/cli/scratch.go`).
  - **Desktop UI & Agent Context**: Added the **Scratches** section in the Files explorer (`ScratchesSection.tsx`, `GlobalScratchDrawer.tsx`), typed scratch creation and language/type switcher (`ScratchTypePicker.tsx`), **Create from Selection**, scratch tab badges (`scratchTabs.ts`), `@scratch:` / `@global-scratch:` composer mentions (`scratchMentions.ts`), and a soft confirmation warning when attaching scratches larger than 5 MiB.
  - **Sandbox Isolation**: Global scratches are never mounted into the OS sandbox (Seatbelt / bubblewrap); workspace scratches stay unmounted by default and can be explicitly mounted read-only per turn via the per-tab sandbox toggle (`pkg/engine/addedscratch.go`, `ossandbox*.go`).
- **R Language Support & Built-in `r` Skill (`FS-61`, `FS-61a`, `VE-43a`, `VE-44`, `VE-53`).**
  - **R Language Server & Trust Gating**: Configured `R --slave --no-save --no-restore -e languageserver::run()` for `.r`, `.rmd`, `.qmd`, and `.rprofile` with root marker discovery (`*.Rproj`, `DESCRIPTION`, `renv.lock`, `packrat.lock`, `_quarto.yml`), `renv`/`packrat` `R_LIBS_USER` propagation, startup missing-package hints, and `--no-init-file` enforcement on untrusted repos (`VE-43a`) so `.Rprofile` / `renv/activate.R` never execute automatically without trust.
  - **Knowledge Graph, Exclusions & Stack Detection**: Implemented pure-Go extraction for R functions, classes, imports (`library`, `require`, `box::use`), `source()`, `DESCRIPTION`, `NAMESPACE`, Rmd/Qmd code chunks, and IRkernel notebooks (`pkg/engine/graph/extract_r.go`), plus workspace exclusions for `.Rproj.user`, `.quarto`, `_freeze`, `renv/`, `packrat/`, `.RData`, and `.Rhistory`, `testthat` spec evidence matching, and R stack detection in SIFT (`sift_schedule.go`).
  - **Desktop IDE & `r` Skill + `r.audit`**: Added R file icons, CodeMirror `{r ...}` chunk highlighting/LSP integration, file-tree nesting rules, expanded `r` skill references (`environments-and-structure.md`, `formatting-and-sdlc.md`, `performance-and-parallelism.md`), and the built-in `r.audit` analyzer (`pkg/engine/tools/skillaudit/r_audit.go`).
- **Go Built-in Skill v2.1.0 & Dynamic Sub-Agent Routing.**
  - **Go Skill v2.1.0**: Updated `pkg/engine/skills/builtin/go/` with enterprise `golang-standards/project-layout` conventions (`cmd/`, `internal/app/`, `internal/pkg/`, `pkg/`, `api/`), modern Go 1.21+ stdlib patterns, and `references/sdlc.md` covering `gofmt`, `go vet`, `golangci-lint`, `govulncheck`, `-race`, fuzzing, and release hygiene.
  - **Dynamic Sub-Agent Routing**: Updated `pkg/engine/agents/builtin/blitz.md` to discover and route tasks to dynamically loaded workspace, user, and plugin sub-agents via `list_agents` in addition to built-in specialists.
- **MIT + NO CLAUDE License (`MITNC-1.0`).**
  - Relicensed the repository, source headers (`tools/license_header.txt`), packaging metadata, docs, and specs to **MITNC-1.0** (`Copyright (c) 2026 Ryan McGuinness`), added Anthropic crawler exclusions (`docs/layouts/robots.txt`, `docs/static/.well-known/tdmrep.json`), and added contributor licensing confirmation in `.github/PULL_REQUEST_TEMPLATE.md`.
- **Desktop Editor Scroll Isolation Fix.**
  - Fixed a regression in `apps/desktop/web/src/files/EditorPane.tsx` where opening a new source tab inherited the previous tab's CodeMirror scroll offset instead of starting at the top of the file; each tab now keeps its own saved `scrollTop`/`scrollLeft` across switches and resets cleanly when reopened after closing.
