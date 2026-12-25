---
name: sql
description: Write, modularize, migrate, and test SQL in application codebases, or draft parameterized read-only SQL queries for Blitz database connectors from their schema (named CTEs, centralized parameterized queries, schema hygiene, indexing, locking/concurrency, real-engine & pgTAP tests)
tags: [sql, databases, migrations, connectors, query, testing, development]
version: "2.2.0"
author: "Blitz"
category: development
agents: [conductor, architect, sentinel, fabricator, arbiter]
trigger_phrases:
  - write sql
  - add a database migration
  - optimize this sql query
  - refactor sql queries
  - sql schema
  - write a sql query for a database connector
  - draft a connector query
execution_hints:
  hitl_tier: TIER_1_AUTO_READ
scripts:
  - name: audit
    description: Analyze SQL files and inline SQL for SELECT *, implicit joins, deeply nested subqueries, unbounded reads, repeated inline queries (DRY), and string concatenation
    language: builtin
    entry_point: sql.audit
---
# SQL & Database Engineering

*(For drafting a single read-only Blitz connector query from a connector schema, read `references/connector-query.md` with `read_skill_file`.)*

## 1. Look First (Schema, Dialect & Existing Queries)

- Inspect existing schema definitions, migrations (`migrations/`, Goose/golang-migrate/Alembic/Prisma/Drizzle/Flyway), query definitions (`sqlc`, `.sql`), and target dialect (`PostgreSQL`/`AlloyDB`, `SQLite`, `BigQuery`, `DuckDB`, `MySQL`).
- Check existing views, CTEs, indexes, and repository ports so new queries reuse established joins and predicates instead of duplicating SQL across handlers or services.
- Load progressive references via `read_skill_file`:
  - `references/design-and-performance.md`: named CTEs, window functions, keyset pagination, sargable predicates, composite/partial indexing, locking/concurrency, and zero-downtime expand/contract migrations.
  - `references/testing.md`: real-engine testing (ephemeral SQLite/Postgres/DuckDB/Testcontainers), transaction-rollback isolation, `pgTAP`/`dbt`/`sqlc` verification, RLS tenant isolation, and `NULL`/boundary matrices.
  - `references/connector-query.md`: drafting safe, parameterized read-only queries for Blitz database connectors.

## 2. Design for Testability, Safety & Performance

- **Repository/query boundary seams:** isolate data-access queries behind narrow repository interfaces or `sqlc`-generated typed queriers (accepting a `db/tx` handle and `ctx`) rather than scattering inline SQL strings across HTTP/RPC handlers.
- **Modular & DRY SQL:** decompose multi-step transformations into small, named CTEs (`WITH active_orders AS (...)`) or views instead of deeply nested subqueries; centralize queries in `.sql` files or a single repository module.
- **Safe, sargable & deterministic:** always use bound parameters (`$1`, `?`, `@name` — never string concatenation or `fmt.Sprintf`/f-strings); list explicit columns (never `SELECT *`); use explicit ANSI `JOIN ... ON`; keep indexed/partitioned columns bare in `WHERE` predicates; pair `LIMIT` / keyset cursors with deterministic tie-breaking `ORDER BY`; and design migrations to be small, idempotent/reversible, and lock-safe.

## 3. Test & Audit (Real Engines, `pgTAP`, `sqlc`, Boundary Matrices)

- Verify migrations, constraints, triggers, RLS policies, and queries against a **real database engine** (in-memory/temp SQLite or DuckDB, ephemeral Postgres / Testcontainers, or per-test rolled-back transactions) using seed builders and declarative case tables covering empty sets, `NULL` three-valued logic, duplicates, pagination cursors, and constraint/concurrency races — never brittle SQL-string regex assertions. Read `references/testing.md`.
- Run `run_skill_script` (`skill: "sql", script: "audit"`, optional `args: ["<dir>"]`) when authoring, reviewing, or refactoring `.sql` files and application data-access code.

## 4. Check It (SDLC Gates)

Before calling work done:
1. Migrations apply cleanly forward (and down/rollback where supported) from an empty schema.
2. `sqlc` / ORM schema codegen and host language typechecks pass cleanly.
3. `sql` `audit` script reports zero unresolved findings and hot queries are checked with `EXPLAIN`.
4. Real-engine query and migration tests pass (with `-race` in Go).
