---
name: go
description: Write, test, and refactor Go code cleanly (standard project/package layouts, modular files, LSP/gopls AST navigation, testable consumer-side interfaces, DRY/KISS helper reuse, errors, concurrency, declarative table-driven tests with testify/go-cmp/-race/fuzzing, gofmt, go vet, golangci-lint, govulncheck, and full SDLC)
tags: [go, golang, testing, testify, development]
version: "2.2.0"
author: "Blitz"
category: development
agents: [conductor, architect, sentinel, fabricator, arbiter]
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
    description: Analyze Go files for monolithic size, high function complexity, repeated long literals (DRY), missing t.Helper(), and brute-force test branching
    language: builtin
    entry_point: go.audit
---
# Go Engineering & Testability

## 1. Look First (`lsp` AST & Existing Helpers)

- Read `go.mod` (module path, `go` directive, existing dependencies such as `stretchr/testify` or `google/go-cmp`) and the build wrapper (`go`, Bazel, Makefile, `.golangci.yml`).
- **Navigate with `lsp` (`gopls`) and `graph_workspace` first on non-trivial repos:** run `lsp` `outline` on large files (`>200` lines) to inspect their AST/symbol tree and line ranges before `read_file`; use `symbols`, `definition`, `references`, and `graph_workspace` (`neighbors`) to reuse existing helpers, interfaces, and call sites without breaking reverse dependencies. Skip `lsp` on tiny packages (`<5` files) or fall back to `search_workspace`/`grep` if `gopls` isn't available.
- Load progressive references via `read_skill_file` (only the ones needed for your task):
  - `references/architecture.md`: enterprise directory layout, modularity, testability seams, error (`%w`), context, concurrency, and security rules.
  - `references/testing.md`: `testing` stdlib, `testify`/`go-cmp`, declarative table-driven tests, `httptest`/`fstest`, concurrency/race testing, fuzzing, and benchmarks.
  - `references/sdlc.md`: formatting, `golangci-lint`, `govulncheck`, race/coverage gates, and reproducible builds.

## 2. Design for Testability & Clean Architecture

- **Enterprise layout & cohesive files:** follow `golang-standards/project-layout` (`cmd/<app>/main.go`, `internal/` for private app/shared code, `pkg/` only for public libraries, `api/`, `configs/`, `build/`, `deployments/`, `test/`, `tools/` — never `/src`), one domain-named package per directory (no `utils`/`common`/`helpers`), and focused files (~300–500 lines) with doc comments on all exported symbols.
- **Explicit testability seams:** define small (1–3 method) interfaces in the **consuming** package; accept interfaces and return concrete structs. Inject clocks (`func() time.Time`), ID/random generators, `io.Reader`/`io.Writer`/`fs.FS` streams, and HTTP/DB dependencies via constructors — never rely on `init()` side effects or mutable package-level globals so tests run deterministically with `t.Parallel()`.
- **Flat functions & DRY/KISS:** keep functions short with guard clauses and early returns; search the workspace for existing utilities first and extract shared helpers, constants, or `//go:embed` templates instead of duplicating call chains or long inline strings.
- **Idiomatic & safe Go:** wrap errors with context (`fmt.Errorf("...: %w", err)`) and handle each error once; pass `ctx context.Context` first; bound every goroutine (`sync.WaitGroup`/`errgroup.Group`) with a clear shutdown path; `defer` cleanup immediately; configure explicit timeouts on `http.Client`/`http.Server` and confine paths via `os.Root`.

## 3. Test & Audit (`testing`, `testify`, `go-cmp`, `-race`, Fuzzing)

- Write declarative table-driven tests (`t.Run`) using `testify/require` (fatal preconditions) + `testify/assert` or `go-cmp` (`cmp.Diff`) when already in `go.mod` — or stdlib `t.Fatalf`/`t.Errorf` in stdlib-only modules without adding third-party dependencies unasked — using early-return error guards (`if tc.wantErr != nil { ...; return }`) with zero `if`/`else` branching inside loop bodies, and always call `t.Helper()` in test helpers. Prefer lightweight in-memory boundary fakes, `httptest.NewServer`, `fstest.MapFS`, and `t.TempDir()` over reflection-heavy mock generators. Read `references/testing.md` before writing or refactoring tests.
- Run `run_skill_script` (`skill: "go", script: "audit"`, optional `args: ["<dir>"]`) **once after completing edits** (not before writing or after each individual file) to catch monolithic files, high cyclomatic complexity, DRY smells, missing `t.Helper()`, and brute-force test branching.

## 4. Check It (SDLC Gates)

Before calling work done (using the project's wrapper when configured, e.g., Bazel/Makefile, or batching `gofmt -l . && go vet ./... && go test -race ./...` into one command):

1. `gofmt -l .` is clean and `go mod tidy` leaves `go.mod`/`go.sum` unchanged.
2. `go vet ./...` (and `golangci-lint run` if configured) passes, and `lsp` `diagnostics` reports no errors.
3. `go test -race ./...` (including reverse dependencies `rdeps` of modified packages) passes with coverage meeting the project's floor.
4. `govulncheck ./...` passes when installed and `go.mod`/`go.sum` changed or before release.
