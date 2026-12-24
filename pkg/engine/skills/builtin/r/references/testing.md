# R Testing, Testability & `testthat` Edition 3 Best Practices

## 1. Designing Testable R Code

- **Pure functional cores:** accept data frames, vectors, connections, paths, clocks, and seeds as explicit function arguments and return new values rather than mutating `.GlobalEnv`, reading implicit `getOption()`, or relying on current working directory state.
- **Fail fast with classed conditions (`rlang::abort`):** signal structured errors with `rlang::abort("...", class = "mypkg_invalid_input")` so callers and tests assert exact condition classes (`expect_error(..., class = "mypkg_invalid_input")`) rather than brittle prose substrings.
- **Type-stable return contracts:** prefer `vapply()` over `sapply()`, `drop = FALSE` when subsetting matrices/data frames, and `seq_along(x)` / `seq_len(n)` over `1:length(x)` so empty (`0`-row / `0`-length) inputs behave predictably.

## 2. `testthat` Edition 3 Foundations

Enable Edition 3 in `DESCRIPTION` (`Config/testthat/edition: 3` via `usethis::use_testthat(3)`), placing focused test files at `tests/testthat/test-<module>.R` alongside shared helpers in `tests/testthat/helper-*.R`.

- **High-signal expectations (`waldo`-backed diffs):**
  - `expect_equal(got, want)` (numeric tolerance) and `expect_identical(got, want)` (exact type/attribute equality — e.g. `integer` vs `double`).
  - `expect_s3_class(obj, "tbl_df")` / `expect_type(x, "character")` / `expect_named(x, c("id", "score"))`.
  - `expect_error(fn(), class = "mypkg_bad_arg")` and `expect_no_error(fn())`.
  - `expect_snapshot()` / `expect_snapshot_error()` for CLI formatting and user-facing diagnostic messages; `vdiffr::expect_doppelganger()` for `ggplot2` visual regression plots.
  - Avoid low-signal `expect_true(a == b)` or `expect_true(inherits(x, "foo"))` that hide `waldo` structural diffs on failure.

## 3. Hermetic State Scoping with `withr` (Never Bare `Sys.setenv` / `options` / `setwd`)

Every side effect inside a `test_that()` block must clean up automatically on exit — even when an expectation fails mid-test (`r.audit` flags bare `Sys.setenv()` and `options()` in `tests/`):

```r
test_that("loader reads isolated config and respects seed", {
  tmp <- withr::local_tempdir()
  withr::local_envvar(MYPKG_CACHE_DIR = tmp)
  withr::local_options(mypkg.strict = TRUE)
  withr::local_seed(42)

  cfg_path <- file.path(tmp, "config.yml")
  writeLines("threshold: 0.95", cfg_path)

  got <- load_settings(cfg_path)
  expect_equal(got$threshold, 0.95)
})
```

## 4. Declarative Parameterized Tables (Zero `if`/`else` Branching in `test_that`)

Never put `if (...) ... else` trees inside `test_that()` callbacks (`r.audit` `test-branching`). Use **`patrick::with_parameters_test_that()`** (or `Map` / `purrr::pwalk` over declarative case rows) for case matrices:

```r
patrick::with_parameters_test_that(
  "normalize_rate handles boundary inputs:",
  {
    expect_equal(normalize_rate(raw), want)
  },
  patrick::cases(
    zero = list(raw = 0, want = 0),
    unit = list(raw = 1, want = 1),
    clamped_high = list(raw = 1.5, want = 1),
    missing_na = list(raw = NA_real_, want = NA_real_)
  )
)
```

## 5. Boundary Fakes, HTTP/DB Testing, Shiny & Coverage

- **Boundary mocking & HTTP/DB seams:**
  - Prefer injecting connection/client objects (`con`, `base_url`) tested against real ephemeral engines: in-memory `DBI::dbConnect(RSQLite::SQLite(), ":memory:")` or `duckdb::duckdb()` (closed via `withr::defer(DBI::dbDisconnect(con))`), and `webfakes` (local ephemeral HTTP server) or `httptest2` (recorded HTTP fixtures) for `httr2` API clients.
  - Use `testthat::local_mocked_bindings()` only at thin system edges (e.g. simulating interactive prompts or OS platform checks).
- **Shiny & `targets` testing:**
  - Test Shiny module server logic deterministically without a browser via `shiny::testServer(myModuleServer, args = list(...), { session$setInputs(n = 5); expect_equal(filtered_rows(), 5L) })`, and full browser flows with `shinytest2::AppDriver`.
  - Test `targets` pipeline node functions directly as pure R functions in `tests/testthat/`, plus a small smoke pipeline in `withr::local_tempdir()` via `targets::tar_make()`.
- **CRAN & CI verification gates:**
  - Respect CRAN's 2-core ceiling (`mirai::daemons(2); withr::defer(mirai::daemons(0))`), guard network/long suites with `skip_on_cran()` / `skip_if_offline()`, verify line coverage with `covr::package_coverage()`, and pass `devtools::check()` with 0 errors, 0 warnings, 0 notes.
