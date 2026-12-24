# Detailed Code Review, Testability & Security Checklist

## 1. Graph, Contract & Cross-Package Integrity

- [ ] Were `graph_workspace` (`neighbors`/impact radius) and cross-repo `lsp` `references` / `grep` checked before deleting, renaming, or changing any symbol?
- [ ] Are all deleted functions/types/assets confirmed to have **zero** remaining callers across every package, app, test, and build file?
- [ ] Are wire, proto, JSON, and DB schema contracts backwards-compatible (expand-and-contract migrations, field numbers preserved)?
- [ ] Do downstream reverse dependencies (`rdeps`) compile and pass tests (`-race` in Go) and the coverage floor?
- [ ] Are `.agents/specs/` requirement IDs (`AUTH-01`, etc.) cited in code, proving tests, and commits?

## 2. Modularity, Complexity & DRY/KISS

- [ ] Are files modular (~300–500 lines max; ~200–250 lines for `.tsx` components) and functions short (~40–80 lines, flat early returns, complexity <= 12)?
- [ ] Did the change reuse existing workspace utilities (`lsp` `symbols` / `search_workspace`) instead of duplicating helpers or long inline strings/SQL?
- [ ] Is the design minimal (KISS/YAGNI) with no speculative interfaces, dead flags, or premature generics?
- [ ] Does the stack skill's compiled `audit` script (`go`, `python`, `typescript`, `react`, `r`, `sql`, `playwright`) pass cleanly?

## 3. Testability & Test Suite Quality

- [ ] Are pure domain rules separated from I/O adapters, with clocks, RNG/IDs, HTTP/DB ports, and filesystems injectable without global mutable state?
- [ ] Do tests verify public behavior via boundary fakes or real ephemeral engines (`httptest`, `:memory:` SQLite, Testcontainers, MSW, `webfakes`) rather than brittle internal mocks?
- [ ] Are case matrices declarative (`t.Run` tables, `@pytest.mark.parametrize`, `it.each`, `patrick::with_parameters_test_that`) with **zero** `if`/`else` branching in test bodies?
- [ ] Do helpers use `t.Helper()`, `t.TempDir()`, `@pytest.fixture` + `tmp_path`/`monkeypatch`, `withr::local_*`, or `renderWithProviders`, covering errors, boundaries, and `-race` without hard sleeps?

## 4. Concurrency, Resources & Security

- [ ] **Errors & resources:** contextualized (`%w`, `raise ... from err`) and handled once (no bare `except:`); files/streams/bodies/timers closed on every path (`defer`, `with`, `finally`).
- [ ] **Concurrency & timeouts:** goroutines/tasks bounded (`WaitGroup`, `errgroup`, `TaskGroup`) with `ctx.Done()`/`AbortSignal` cancellation, explicit HTTP timeouts, and `io.LimitReader` caps.
- [ ] **Security boundaries:** parameterized SQL (`$1`, `?`, `@name`), `shell=False`/`exec.Command` arrays, `os.Root` path confinement, SSRF checks, authn/authz tenant isolation, and zero hardcoded/logged secrets.
