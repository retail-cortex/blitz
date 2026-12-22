# Formatting, Linting, Testing, and SDLC

## Formatting with `air`

`air` is a fast, opinionated Rust-based R formatter. Place an `air.toml` at the repository root:

```toml
[format]
line-width = 100
indent-width = 2
indent-style = "space"
```

Commands:

```sh
air format .          # Format all R files in place
air format --check .  # CI check: fail if any file needs formatting
```

## Linting with `lintr`

Configure `.lintr` at the repository root to catch logic smells, unused variables, and style issues:

```r
linters: linters_with_defaults(
    line_length_linter(100),
    object_usage_linter()
  )
```

Run locally or in CI:

```r
lintr::lint_package()   # For R packages
lintr::lint_dir("R")    # For non-package projects / targets pipelines
```

## Testing with `testthat` (Edition 3)

Initialize Edition 3 in `DESCRIPTION` (`Config/testthat/edition: 3`) via `usethis::use_testthat(3)`.

- Place tests in `tests/testthat/test-<module>.R`.
- Keep tests independent and deterministic; use `withr::local_*()` for temporary files, env vars, and options.
- Run tests and measure coverage:

```r
devtools::test()
covr::package_coverage()
```

## Documentation and `R CMD check`

- Document every exported function with `roxygen2` (`@param`, `@return`, `@export`, `@examples`).
- Regenerate `man/` and `NAMESPACE`:

```r
devtools::document()
```

- Run full package checks before merge and require **0 errors, 0 warnings, 0 notes**:

```r
devtools::check()
```

## SDLC, Versioning, and CI/CD

- **Semantic Versioning:** Use `MAJOR.MINOR.PATCH` in `DESCRIPTION` (`Version: 0.1.0`). Use `.9000` suffix (e.g., `0.1.0.9000`) for active development between releases.
- **`NEWS.md`:** Record user-facing changes under version headings (`# mypkg 0.2.0`).
- **Pre-commit:** Use the `precommit` R package or `.pre-commit-config.yaml` to run `air format --check` and `roxygen2` checks before commits.
- **GitHub Actions:** Scaffold standard multi-OS CI with `usethis::use_github_action("check-standard")` (uses `r-lib/actions/setup-r`, `setup-r-dependencies`, and `check-r-package`).
