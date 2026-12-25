---
name: r
description: Production R language engineering standards covering virtual environments (renv, rig, pak), code formatting (Air, lintr), SDLC and CI/CD, project and package directory structures, R package development and building (devtools, usethis, roxygen2, testthat Edition 3, withr, patrick, covr), performance optimization, compiled code (cpp11, Rcpp, extendr), threading (OpenMP), and parallelism (mirai, future). Use whenever writing, reviewing, testing, refactoring, packaging, optimizing, parallelizing, or setting up R code, R packages, Shiny apps, or data pipelines.
tags: [r, rlang, testthat, development]
version: "1.1.0"
author: "Blitz"
category: development
agents: [conductor, architect, sentinel, arbiter]
trigger_phrases:
  - write this in r
  - change the r code
  - add an r package
  - fix the r tests
  - optimize r code
  - rstats
execution_hints:
  hitl_tier: TIER_1_AUTO_READ
scripts:
  - name: audit
    description: Analyze R files for monolithic size, long functions, deep nesting, library()/setwd() in package code, sapply()/1:length() hazards, detectCores(), T/F shorthand, unscoped test state, test branching, and repeated long literals (DRY)
    language: builtin
    entry_point: r.audit
---

# R Engineering Best Practices

Production-grade standards for modern R development across environments, formatting, directory layout, packaging, performance, parallelism, and the full SDLC.

## When to Use

- Setting up a new R project, analysis pipeline, or R package
- Managing R versions and isolated package environments (`renv`, `rig`, `pak`)
- Configuring formatting, linting, testing, and CI/CD for R codebases
- Structuring directories for packages, `targets` pipelines, or Shiny applications
- Optimizing slow R code, reducing memory allocations, or integrating C++/Rust
- Implementing multithreading (OpenMP) or parallel/async execution (`mirai`, `future`)
- Building, checking, and releasing R packages (`R CMD check`, CRAN, internal repos)

## Core Defaults

Use one modern default per concern unless project constraints require an alternative:

- **R version manager:** `rig`
- **Virtual environment:** `renv` (lockfile-pinned per project)
- **Package installer:** `pak` (fast, parallel, resolves system dependencies)
- **Formatter:** `air` (Rust-based formatter with `air.toml`)
- **Linter:** `lintr` (static analysis for bugs and smells)
- **Package scaffolding:** `usethis` + `devtools` + `roxygen2`
- **Testing:** `testthat` (Edition 3) + `covr`
- **Pipelines:** `targets` (for non-package analytical workflows)
- **Parallelism / Async:** `mirai` (default) or `future` + `furrr`
- **Compiled extensions:** `cpp11` (preferred for new C++), `Rcpp`, or `extendr` (Rust)
- **Pipe operator:** Base R native pipe `|>` (requires R >= 4.1; `_` placeholder requires R >= 4.2)

## Workflow

### 1. Environment and Structure

Choose the right project archetype before writing code:

- **Reusable library or internal tool:** Standard R package (`usethis::create_package()`).
- **Reproducible analysis / ML pipeline:** `targets` project with helper functions in `R/` and `renv` lockfile.
- **Production Shiny app:** Package-backed app (`golem` or `rhino`) with `renv`.

Read `references/environments-and-structure.md` (`read_skill_file`) for full directory trees, `renv` workflows, `DESCRIPTION`/`NAMESPACE` rules, and Docker/Rocker patterns.

### 2. Formatting, Linting, and SDLC

Enforce automated quality gates locally and in CI:

1. Add an `air.toml` at the repo root and format with `air format .`.
2. Run `lintr::lint_package()` (or `lintr::lint_dir()`) to catch logic smells and unused variables.
3. Document every exported function with `roxygen2` (`devtools::document()`).
4. Write deterministic, pure-core unit and integration tests in `tests/testthat/` using Edition 3 (`usethis::use_testthat(3)`), `withr::local_*()` state scoping, `patrick::with_parameters_test_that()` declarative tables (zero `if`/`else` branching in `test_that()`), and `covr::package_coverage()`. Read `references/testing.md` (`read_skill_file`) before writing or refactoring R tests.
5. Run `run_skill_script` (`skill: "r", script: "audit"`, optional `args: ["<dir>"]`) when writing, testing, or refactoring R code to catch monolithic files, package `library()`/`setwd()` hazards, `sapply()`/`1:length()` bugs, `detectCores()` usage, unscoped `Sys.setenv()`/`options()` in tests, and `test_that()` branching.
6. Run `devtools::check()` and require 0 errors, 0 warnings, 0 notes before merge.
7. Automate checks via `r-lib/actions` on GitHub Actions (`usethis::use_github_action("check-standard")`).

Read `references/formatting-and-sdlc.md` (`read_skill_file`) for `air.toml` configuration, pre-commit hooks, semantic versioning, `NEWS.md`, and build/release commands, and `references/testing.md` for `testthat` Edition 3, `withr`, `patrick`, HTTP/DB boundary fakes, and Shiny testing.

### 3. Performance, Threading, and Parallelism

Always measure before optimizing:

1. **Profile first:** Use `profvis::profvis()` to find hotspots and `bench::mark()` to compare implementations.
2. **Vectorize and pre-allocate:** Replace growing objects in loops with pre-allocated vectors or vectorized primitives.
3. **Scale tabular workloads:** Use `data.table`, `arrow`, or `duckdb` for large datasets instead of base `data.frame` copies.
4. **Parallelize I/O or coarse-grained compute:** Use `mirai::mirai_map()` (or `future.apply`/`furrr`). Leave `mirai::daemons()` configuration to end-users when authoring packages.
5. **Drop to compiled code for tight loops:** Use `cpp11`, `Rcpp`, or `extendr` (Rust), and add OpenMP pragmas only for CPU-bound, thread-safe numeric loops (never call R's C API from OpenMP worker threads).

Read `references/performance-and-parallelism.md` (`read_skill_file`) for profiling recipes, `mirai` package-author rules, OpenMP safety, and CRAN 2-core compliance.

## Gotchas

- **Never call `library()` inside package code (`R/`):** Declare dependencies in `DESCRIPTION` (`Imports`) and call them with `pkg::fn()` or `@importFrom`.
- **Never use `setwd()` or hardcoded absolute paths:** Use `here::here()` for projects and `system.file()` for installed package assets.
- **Never call R's C API inside OpenMP threads:** R's runtime and garbage collector are single-threaded; copy data to plain C++/Rust structures before entering parallel regions.
- **Never spawn unbounded cores in package tests or examples:** CRAN enforces a 2-core limit; always tear down `mirai::daemons(0)` and avoid hardcoding `parallel::detectCores()`.
- **Do not commit `renv/library/`:** Commit `renv.lock`, `.Rprofile`, and `renv/activate.R`; keep the local library gitignored.
- **Avoid `sapply()` and `1:length(x)` in production code:** Use `vapply()` for type-safe output and `seq_along(x)` to avoid empty-vector bugs.