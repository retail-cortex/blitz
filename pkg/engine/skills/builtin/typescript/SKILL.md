---
name: typescript
description: Write, test, and refactor TypeScript code cleanly (modular files, LSP AST navigation, strict types & discriminated unions, testable structural ports, DRY/KISS helper reuse, declarative Vitest/Jest + MSW + fast-check tests, tsc and lint)
tags: [typescript, javascript, node, vitest, testing, development]
version: "2.2.0"
author: "Blitz"
category: development
agents: [conductor, architect, sentinel, arbiter]
trigger_phrases:
  - write this in typescript
  - change the typescript code
  - fix the typescript tests
  - add a typescript module
  - refactor typescript
execution_hints:
  hitl_tier: TIER_1_AUTO_READ
scripts:
  - name: audit
    description: Analyze TypeScript files for monolithic size, deep nesting, unsafe any/casts, repeated long strings (DRY), and brute-force test branching
    language: builtin
    entry_point: typescript.audit
---
# TypeScript Engineering & Testability

## 1. Look First (`lsp` AST & Project Conventions)

- Read `package.json` (scripts, runtime, test runner Vitest/Jest, package manager from `pnpm-lock.yaml`/`yarn.lock`/`package-lock.json`), `tsconfig.json` (`strict`, `noUncheckedIndexedAccess`, path aliases, ESM/CJS module target), and nearby modules.
- **Navigate with `lsp` (`typescript-language-server`) and `graph_workspace` first:** use `lsp` `outline` to inspect exported symbols and line ranges before reading large files; use `symbols`, `definition`, `references`, and `graph_workspace` to reuse existing utilities and types safely. Fall back to `search_workspace`/`grep` if the server isn't available.
- Load progressive references via `read_skill_file`:
  - `references/architecture.md`: modular file decomposition, testable structural ports, strict discriminated unions, boundary schema validation, and async/resource hygiene.
  - `references/testing.md`: Vitest and Jest patterns, `it.each` declarative tables, `expectTypeOf`, MSW boundary interception, fake timers, and `fast-check` property testing.
  - (For React UI components and hooks, activate `react` too; for browser E2E suites, activate `playwright`.)

## 2. Design for Testability & Clean Architecture

- **Modular files & zero load-time side effects:** keep files focused (~300–450 lines max) with one cohesive responsibility; separate pure domain logic and data transformations from HTTP, DB, filesystem, and process-env adapters so unit tests never require `vi.mock()` module-hoisting hacks.
- **Narrow structural ports & DI:** pass narrow interface dependencies (`{ fetch, now, clock, logger }`) into factories or functions rather than importing global singletons directly.
- **DRY, KISS & flat functions:** search for existing workspace helpers first; keep functions short with early returns; extract shared helpers, typed constants, or template builders instead of repeating call chains or long inline strings/queries.
- **Strict typing without ceremony:** prefer discriminated unions, `satisfies`, `readonly` data, and `unknown` narrowed via type guards or schema validators (Zod/Valibot at untrusted JSON/HTTP/env boundaries) over `any`, unsafe `as` casts, or unexplained `@ts-ignore` / `@ts-expect-error`.

## 3. Test & Audit (Vitest / Jest, MSW, `fast-check`)

- Use the project's test runner (Vitest preferred for new projects, or Jest) with rich matchers (`toEqual`, `toStrictEqual`, `toMatchObject`, `rejects.toThrowError`), `it.each` typed object tables, shared factory builders, MSW (`msw/node`) at HTTP boundaries, and `expectTypeOf` / `fast-check` where valuable — with zero `if`/`else` branching inside test bodies. Read `references/testing.md`.
- Run `run_skill_script` (`skill: "typescript", script: "audit"`, optional `args: ["<dir>"]`) when authoring, reviewing, or refactoring TypeScript code.

## 4. Check It (SDLC Gates)

Before calling work done:
1. `tsc --noEmit` (or project typecheck script) and `lsp` `diagnostics` pass with zero errors.
2. Linter and formatter (Biome / ESLint / Prettier) pass cleanly.
3. Full Vitest/Jest test suite passes with coverage meeting the project's threshold.
