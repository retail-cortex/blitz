# SQL & Database Testing, Frameworks & Verification Best Practices

## 1. Real-Engine Verification Over Mocked SQL Strings

- **Never assert raw SQL text equality in unit tests:** mocking `db.Query("SELECT ...")` with exact string matchers breaks on harmless whitespace/CTE refactors while letting invalid syntax, missing foreign-key indexes, `NULL` traps, and type mismatches ship to production.
- **Match the test engine to the dialect:**
  - **SQLite / DuckDB projects:** open an isolated `:memory:` or temp-dir (`t.TempDir()` / `tmp_path` / `withr::local_tempdir()`) database per test, apply all migrations up front, and enable foreign keys (`PRAGMA foreign_keys = ON;` in SQLite).
  - **PostgreSQL / MySQL projects:** run against a real engine via **Testcontainers** (`testcontainers-go`, Python `testcontainers`, Node `@testcontainers/postgresql`) or a CI service container. Apply migrations once to a template database, then isolate each parallel test inside either a **rolled-back transaction** (`tx.Rollback()` on cleanup), a fresh lightweight per-test schema, or `CREATE DATABASE test_xyz TEMPLATE migrated_base`.
  - **Compile-time schema/query checks:** when using `sqlc`, Prisma, or Drizzle, run codegen + compiler checks in CI so column renames and nullability changes fail compilation immediately.

## 2. Native SQL & Analytical Test Frameworks

- **`pgTAP` (PostgreSQL unit testing):** for stored procedures, triggers, custom constraints, and **Row-Level Security (RLS)** policies, author transactional SQL TAP suites (`BEGIN; SELECT plan(N); SELECT results_eq(...); SELECT throws_ok(...); SELECT * FROM finish(); ROLLBACK;`) executed via `pg_prove`.
- **`dbt test` / Warehouse data assertions (BigQuery, DuckDB, Snowflake, Postgres):** enforce schema invariants (`not_null`, `unique`, `accepted_values`, `relationships`) and custom singular SQL assertions (returning 0 offending rows) against seeded fixture tables.

## 3. Reusable Seed Builders & Declarative Edge-Case Matrices

- **Composable fixture builders:** create terse helper functions (`seedAccount(t, db, AccountOpts{...})`) with sensible defaults so each test specifies only the columns relevant to its invariant instead of repeating 15-column `INSERT` statements.
- **Mandatory SQL Edge-Case Checklist (parameterize via table tests, zero `if`/`else` branching):**
  1. **Empty sets & zero matches:** verify `COALESCE` behavior on `SUM`/`MIN`/`MAX` (`NULL` vs `0`) and empty `IN` / array parameters (`= ANY($1)`).
  2. **`NULL` three-valued logic:** `NULL` in optional filter columns, `LEFT JOIN` unmatched right-hand rows, `COUNT(nullable_col)` vs `COUNT(*)`, and unique index behavior with `NULL`s (`NULLS NOT DISTINCT` in Postgres 15+).
  3. **Pagination & tie-breaking:** two rows sharing identical `created_at` timestamps across page 1 and page 2 boundaries (verifying zero skipped or duplicated rows).
  4. **Constraint & integrity errors:** unique violations, foreign-key violations, `CHECK` constraints, and cascading deletes.
  5. **Concurrency & locking:** two concurrent workers racing on upsert (`ON CONFLICT`), optimistic version checks (`WHERE version = $2`), or `FOR UPDATE SKIP LOCKED` job claiming (verified under `-race`).
  6. **Multi-tenant / RLS isolation:** seed rows for `tenant_a` and `tenant_b` in every query test so missing `WHERE tenant_id = $1` or broken RLS policies immediately fail row-count assertions.
