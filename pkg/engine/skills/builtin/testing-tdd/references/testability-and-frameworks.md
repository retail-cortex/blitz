# Testability Architecture, Cross-Language Frameworks & Edge-Case Taxonomy

## 1. Breaking Hard Dependencies (Testability Seam Playbook)

| Hard Dependency | Untestable Smell | Testable Seam |
|---|---|---|
| **Wall clock & timers** | Direct `time.Now()` / `datetime.now()` / `Date.now()` + real sleeps | Inject `now()` clock function or use `vi.useFakeTimers()` / `time-machine` / `page.clock` |
| **Randomness & IDs** | Inline `uuid.New()` / `Math.random()` / unseeded RNG | Inject ID generator / seeded RNG (`withr::local_seed`, `rand.New`) |
| **Filesystem paths** | Hardcoded `/tmp/...`, `os.Chdir` / `setwd()`, raw path strings everywhere | Accept `io.Reader`/`fs.FS` streams or confine writes to `t.TempDir()` / `tmp_path` / `withr::local_tempdir()` |
| **Environment & globals** | Reading `os.Getenv` / `process.env` / `options()` deep inside business logic | Parse typed config at startup and inject it; scope test overrides with `t.Setenv` / `monkeypatch` / `withr::local_envvar` |
| **HTTP & third-party APIs** | Global HTTP clients without timeouts; deep mocks of private helper functions | Inject base URL / transport; test against `httptest.NewServer`, `respx`/`httpx.MockTransport`, MSW (`msw/node`), `webfakes`, or `page.route` |
| **Databases & SQL** | String-matching mocked SQL text (`EXPECT().Query("SELECT...")`) | Narrow repository port + real ephemeral engine (`:memory:` SQLite/DuckDB, Testcontainers Postgres, rolled-back tx, `pgTAP`) |

## 2. Test Doubles Discipline (Fakes > Stubs > Spies >> Internal Mocks)

- **Prefer boundary fakes & real ephemeral engines:** an in-memory `FakeUserStore` implementing a 2-method consumer interface (or an in-memory SQLite / `httptest` server) tests real state transitions and survives internal refactors.
- **Avoid interaction-heavy internal mocks:** asserting `mockHelper.EXPECT().formatRow(gomock.Any()).Times(2)` locks tests to private implementation structure, producing false-positive failures during cleanup and false-negative passes when real data contracts drift.
- **Trace specification requirements:** when testing requirements from `.agents/specs/` (e.g. `AUTH-01`), cite the ID in the test comment or description so `blitz spec verify` links requirement coverage directly to executable proof.

## 3. Cross-Language Test Framework & Tooling Matrix

| Stack (`skill`) | Runner & Assertions | Parameterized Tables | Boundary Fakes & Isolation | Quality & Audit Gates |
|---|---|---|---|---|
| **Go** (`go`) | `go test`, `testify/require` + `assert`, `google/go-cmp`, `*testing.F` fuzzing | `cases := []struct{...}` + `t.Run(tc.name, ...)` | Consumer interfaces, `httptest`, `fstest.MapFS`, `iotest`, `t.TempDir()`, `t.Helper()` | `go test -race ./...`, `-coverprofile`, `go.audit` |
| **Python** (`python`) | `pytest` plain `assert`, `pytest.raises(..., match=...)`, `hypothesis` | `@pytest.mark.parametrize(..., [pytest.param(..., id=...)])` | `typing.Protocol` fakes, `respx` / `httpx.MockTransport`, `tmp_path`, `monkeypatch`, `time-machine` | `uv run pytest --cov`, `ruff check`, `pyright`/`mypy`, `python.audit` |
| **TypeScript** (`typescript`) | Vitest (or Jest), `expect`, `expectTypeOf`, `fast-check` | `it.each([{ name, ... }])("$name", ...)` | Structural interface fakes, MSW (`msw/node`), `vi.useFakeTimers()` | `tsc --noEmit`, Vitest coverage, Biome/ESLint, `typescript.audit` |
| **React** (`react`) | `@testing-library/react`, `@testing-library/user-event`, `jest-dom`, `jest-axe` | `it.each` across empty / loading / error / populated states | `getByRole` / `getByLabelText`, `userEvent.setup()`, `renderWithProviders`, MSW | `tsc --noEmit`, Vitest, `browser` live check, `react.audit` |
| **R** (`r`) | `testthat` Edition 3 (`waldo` diffs), `expect_snapshot`, `vdiffr` | `patrick::with_parameters_test_that()` | `withr::local_*` (`tempdir`, `envvar`, `options`, `seed`), `webfakes`/`httptest2`, `shiny::testServer` | `devtools::test()`, `covr::package_coverage()`, `devtools::check()`, `r.audit` |
| **SQL** (`sql`) | Host runner + real DB engine, `pgTAP` (`pg_prove`), `dbt test` | Table-driven seed + query assertions | `:memory:` SQLite/DuckDB, Testcontainers Postgres, per-test rolled-back transactions | Migration up/down, `sqlc`, `EXPLAIN`, `sql.audit` |
| **Web E2E** (`playwright`) | `@playwright/test` web-first `await expect(locator)` | Outer `for (const tc of cases) { test(...) }` | `test.extend` typed fixtures, `storageState`, `APIRequestContext` seeding, `@axe-core/playwright` | `npx playwright test --repeat-each=3`, zero console errors, `playwright.audit` |

## 4. Systematic Edge-Case Hunting Checklist

Before declaring any test suite complete, probe:
1. ** Cardinality & Empty Boundaries:** `nil` / `None` / `null` / `undefined` / `NA`, empty string `""`, whitespace-only `"   "`, `0`-element collections, single-element collections, and `maxLimit` / `maxLimit + 1` pagination boundaries.
2. **Numeric & Encoding Extremes:** `0`, `-1`, `math.MinInt64`/`MaxInt64`, `NaN`/`Inf`, floating-point precision, multi-byte UTF-8 / emoji grapheme clusters, BOMs, CRLF vs LF line endings, and embedded delimiters/quotes.
3. **Time & Ordering:** leap years, DST transitions, UTC vs local offsets, identical timestamps requiring tie-breaker sort keys, and out-of-order / duplicate event delivery.
4. **Failure, Cancellation & Concurrency:** mid-stream I/O errors, context cancellation / `AbortSignal` timeouts, HTTP `429`/`500`/malformed payloads, partial batch failures, idempotent retry safety, and concurrent read/write races (`-race`).
5. **Security & Authorization:** cross-tenant ID access (tenant A requesting tenant B's resource), path traversal (`../`, symlinks), SQL/shell metacharacters, and secret redaction in error/log output.
