# SQL Design, Indexing, Concurrency & Zero-Downtime Migrations

## 1. Modularity, DRY & Expressive Query Structure

- **Named CTEs over nested subqueries:** decompose multi-stage filtering, windowing, and aggregation into linear, self-documenting CTE stages (`WITH eligible_accounts AS (...), monthly_rollup AS (...) SELECT ...`). Note: PostgreSQL 12+ inlines single-reference non-recursive CTEs automatically (`AS MATERIALIZED` / `AS NOT MATERIALIZED` when controlling planner fences explicitly).
- **Centralize queries (single source of truth):** store queries in `.sql` files (`sqlc`, embedded `.sql`, or dedicated repository modules) — never copy-paste multi-line inline SQL across handlers (`sql.audit` flags `dry-repeated-query`).
- **Explicit projections & ANSI joins:** always list projected columns explicitly (never `SELECT *`, which breaks positional scanners on schema changes and blocks index-only scans) and write explicit `INNER JOIN` / `LEFT JOIN ... ON ...` (never comma-separated `FROM a, b` joins).
- **Window functions over self-joins:** use `ROW_NUMBER() OVER (PARTITION BY ... ORDER BY ...)`, `SUM(...) OVER (...)`, and `LAG`/`LEAD` (plus `QUALIFY` in BigQuery/DuckDB) instead of correlated subqueries or N+1 application loops.

## 2. Parameterization, Three-Valued `NULL` Logic & Pagination

- **Bind every variable:** use dialect placeholders (`$1` in Postgres/SQLite, `?` in MySQL/SQLite, `@param` in BigQuery) — never string concatenation or format interpolation (`sql.audit` flags `sql-string-concat`). For dynamic identifier lists (e.g. `ORDER BY` column), map user enum tokens through a strict hardcoded allowlist map in code.
- **Intentional `NULL` semantics:** `col != 'archived'` silently excludes rows where `col IS NULL`! Use `IS [NOT] DISTINCT FROM` (Postgres, SQLite 3.39+, DuckDB, BigQuery), `COALESCE(SUM(amount), 0)` (since `SUM` over zero rows returns `NULL`, whereas `COUNT(*)` returns `0`), and `NOT EXISTS` (never `NOT IN (SELECT nullable_col ...)` which returns zero rows if any `NULL` exists!).
- **Keyset (cursor) pagination over deep `OFFSET`:** `OFFSET 50000` still scans and discards 50,000 rows. For hot feeds/lists, paginate with a deterministic composite cursor (`WHERE (created_at, id) < ($1, $2) ORDER BY created_at DESC, id DESC LIMIT $3`) backed by a matching `(created_at DESC, id DESC)` index.

## 3. Indexing, Sargability & Query Plans

- **Keep predicates sargable:** never wrap indexed or partitioned columns in functions (`WHERE DATE(created_at) = $1` or `LOWER(email) = $1` defeats standard B-tree indexes). Rewrite as half-open ranges (`created_at >= $1 AND created_at < $2`) or create a matching expression/citext index (`CREATE INDEX ... ON users (LOWER(email))`).
- **Composite index column order:** place equality filter columns first, then sort (`ORDER BY`) or range columns, and optionally `INCLUDE (...)` payload columns for covering index-only scans. Index every foreign key column that participates in `JOIN`s or `ON DELETE CASCADE` parent deletes.
- **Specialized indexes (Postgres):** partial indexes (`WHERE deleted_at IS NULL` or `WHERE status = 'pending'`) shrink index size dramatically; `GIN` indexes accelerate `JSONB` (`@>`), array, and `tsvector` searches.
- **Verify with `EXPLAIN`:** inspect query plans (`EXPLAIN (ANALYZE, BUFFERS)` on Postgres, `EXPLAIN QUERY PLAN` on SQLite) to confirm index usage and catch unexpected sequential scans or high row-estimate skews.

## 4. Concurrency, Locking & Zero-Downtime Migrations

- **Deterministic lock ordering & queue patterns:** update multi-row batches in primary-key sorted order to prevent deadlocks; use `SELECT ... FOR UPDATE SKIP LOCKED` for concurrent job queues; use `INSERT ... ON CONFLICT (...) DO UPDATE` (upsert) instead of racy read-then-insert application checks.
- **Expand-and-contract migrations:**
  - Never combine heavy backfills with DDL locks in one transaction.
  - Set `SET lock_timeout = '3s'; SET statement_timeout = '30s';` in production Postgres migrations so a blocked lock fails fast rather than queueing every incoming request behind an `ACCESS EXCLUSIVE` lock.
  - On large Postgres tables: add nullable columns first, backfill in small batched transactions, validate constraints with `ADD CONSTRAINT ... NOT VALID` followed by `VALIDATE CONSTRAINT`, and build indexes with `CREATE INDEX CONCURRENTLY` (outside a transaction block).
