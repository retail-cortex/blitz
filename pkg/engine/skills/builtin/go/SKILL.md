---
name: go
description: Write and change Go code cleanly (standard project/package layouts, modular files, LSP/gopls AST navigation, DRY/KISS helper reuse, errors, concurrency, declarative table-driven tests with -race, gofmt, go vet, golangci-lint, govulncheck, and full SDLC)
tags: [go, golang, development]
version: "2.1.0"
author: "Blitz"
category: development
agents: [blitz, coder]
trigger_phrases:
  - write this in go
  - change the go code
  - add a go package
  - fix the go tests
  - golang
execution_hints:
  hitl_tier: TIER_1_AUTO_READ
scripts:
  - name: audit
    description: Analyze Go files for monolithic size, high function complexity, repeated long literals (DRY), and brute-force test branching
    language: builtin
    entry_point: go.audit
---
# Go

## 1. Look first (`lsp` AST & existing helpers)

- Read `go.mod` (module path, `go` directive, existing dependencies) and the build setup (`go`, Bazel, Makefile, `.golangci.yml`).
- **Navigate with `lsp` (`gopls`) first:** run `lsp` `outline` on large files to see their AST/symbol tree and line ranges before `read_file`; use `symbols`, `definition`, `references`, and `hover` to find existing helpers, interfaces, and call sites so you reuse instead of duplicating. Fall back to `search_workspace`/`grep` if `gopls` isn't available.
- Read `references/architecture.md` (`read_skill_file`) for directory layouts, modularity, DRY/KISS, error (`%w`), context, and concurrency rules; read `references/testing.md` before writing or refactoring tests; read `references/sdlc.md` for formatting, linting, `govulncheck`, coverage, and release gates.

## 2. Write it cleanly

- **Enterprise layout & cohesive files:** follow `golang-standards/project-layout` (`cmd/<app>/main.go`, `internal/` for private app/shared code, `pkg/` only for public libraries, `api/`, `configs/`, `build/`, `deployments/`, `test/`, `tools/` — never `/src`), one domain-named package per directory (no `utils`/`common`/`helpers`), and focused files (~300–500 lines) with doc comments on all exported symbols.
- **Flat functions & DRY/KISS:** keep functions short with early returns; search the repo for existing utilities first and extract shared helpers, constants, or `//go:embed` templates instead of duplicating call chains or long inline strings.
- **Idiomatic & safe Go:** wrap errors with context (`fmt.Errorf("...: %w", err)`) and handle once; define small interfaces at the consumer; pass `ctx context.Context` first; bound every goroutine (`WaitGroup`/`errgroup`); `defer` cleanup; configure explicit timeouts on `http.Client`/`http.Server`.

## 3. Test & Audit

- Write declarative table-driven tests (`t.Run`) using the project's assertion library (`testify/require` + `assert`, or `go-cmp`) without `if`/`else` branching in test loops, and always call `t.Helper()` in test helpers. See `references/testing.md`.
- Run `run_skill_script` (`skill: "go", script: "audit"`, optional `args: ["<dir>"]`) when refactoring or reviewing Go packages to catch monolithic files, high complexity, DRY smells, and test branching.

## 4. Check it (SDLC Gates)

Before saying it's done (using the project's wrapper if configured, e.g., Bazel/Makefile):

1. `gofmt -l .` is clean and `go mod tidy` leaves `go.mod`/`go.sum` unchanged.
2. `go vet ./...` (and `golangci-lint run` if configured) passes, and `lsp` `diagnostics` reports no errors.
3. `go test -race ./...` passes with coverage meeting the project's bar.
4. `govulncheck ./...` passes with no unaddressed vulnerabilities (especially when `go.mod`/`go.sum` changed or before release).
