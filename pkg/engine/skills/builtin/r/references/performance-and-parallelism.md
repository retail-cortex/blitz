# Performance, Threading, and Parallelism

## Profile and Benchmark First

Never guess where time or memory is spent:

```r
# Interactive flame graph of time and memory allocations
profvis::profvis({
  result <- run_pipeline(input_data)
})

# Microbenchmarking with memory allocation tracking
bench::mark(
  vapply_impl = vapply(xs, fn, numeric(1)),
  loop_impl = prealloc_loop(xs),
  check = TRUE
)
```

## Vectorization and Pre-allocation

- **Pre-allocate** output vectors/lists before loops (`vector("list", n)`, `numeric(n)`) instead of growing with `c()`, `rbind()`, or `append()`.
- **Vectorize** operations using base R primitives (`rowSums()`, `colMeans()`, `ifelse()` / `dplyr::if_else()`).
- **Use type-safe iteration:** Prefer `vapply(x, fn, FUN.VALUE = numeric(1))` over `sapply()`, and `seq_along(x)` over `1:length(x)`.

## Scaling Tabular Workloads

For datasets that exceed comfortable `data.frame` copy overhead:

- **`data.table`:** In-place modification (`:=`), fast grouping, and keyed joins with minimal memory copies.
- **`arrow` / `duckdb`:** Out-of-core / columnar SQL and Parquet processing without loading full datasets into R's heap.

## Parallelism and Async (`mirai` and `future`)

- **Default to `mirai`** for low-overhead async tasks and parallel mapping:

```r
# Application / script code: configure daemons
mirai::daemons(4)
on.exit(mirai::daemons(0), add = TRUE)

results <- mirai::mirai_map(items, \(x) process_item(x))[]
```

- **Package-author rule:** Never call `mirai::daemons()` (or `future::plan()`) inside package functions. Call `mirai::mirai_map()` directly and let the end-user configure daemons.
- **CRAN 2-core compliance:** In package tests and examples, never hardcode `parallel::detectCores()`. Cap workers at 2 (or skip parallel tests on CRAN with `testthat::skip_on_cran()`), and always tear down daemons (`mirai::daemons(0)`).

## Compiled Code (`cpp11`, `Rcpp`, `extendr`) and OpenMP

Drop to compiled code for tight, non-vectorizable loops:

- **`cpp11`** (preferred for new C++): Header-only, UTF-8 safe, protects R objects cleanly.
- **`Rcpp`**: Mature ecosystem with `RcppArmadillo` / `RcppEigen` for linear algebra.
- **`extendr`**: Rust bindings for memory-safe native extensions.

### OpenMP Thread-Safety Rules

R's runtime and garbage collector are **single-threaded**:

1. **Never** call R's C API (`Rf_*`, `SEXP` allocation, `Rprintf`, `R_CheckUserInterrupt`) inside `#pragma omp parallel` regions.
2. Copy R vector data into plain C++ (`std::vector`, raw pointers) or Rust slices **before** entering the parallel region.
3. Write results back to R objects **after** the parallel region completes.
