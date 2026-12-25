# TypeScript Architecture, Testability & Strict Type Design

## 1. Module Decomposition & Testability Seams

- **One responsibility per file (~300–450 lines ceiling):** separate pure domain types/rules, stateless formatters/parsers, external I/O adapters (HTTP, DB, storage), and CLI/server composition roots.
- **Pure core + structural dependency injection:** avoid top-level `process.env` reads, module-global caches, or hardcoded `fetch` singletons inside business modules. Accept narrow structural options (`interface Clock { now(): number }`, `fetchFn: typeof fetch = fetch`) so tests inject deterministic fakes directly without brittle module-level `vi.mock("./client")` wiring.
- **Acyclic explicit exports:** keep import graphs strictly DAG-ordered (types/domain at the bottom, adapters in the middle, entrypoints at the top) and avoid barrel `index.ts` files that pull heavy side-effecting dependencies into every test.

## 2. Strict Types Without Over-Engineering

- **Make illegal states unrepresentable:** model state machines and outcomes with discriminated unions rather than bags of optional booleans:

  ```ts
  export type ParseResult<T> =
    | { readonly ok: true; readonly value: T }
    | { readonly ok: false; readonly error: string; readonly line: number };
  ```

  Pair `switch (state.kind)` with an exhaustive `default: { const _exhaustive: never = state; return _exhaustive; }` check so adding a union variant fails compilation everywhere it isn't handled.
- **Eliminate `any` and unsafe casts:** accept `unknown` at every untrusted boundary (`JSON.parse`, `Response.json()`, `process.env`, webhook payloads, IPC) and narrow via type predicates (`x is User`) or the repository's schema parser (`zod`, `valibot`, `typebox`). Never paper over type mismatches with `as unknown as T` or unexplained `@ts-ignore`.
- **Leverage `satisfies` and `as const`:** validate configuration tables against an interface with `satisfies Record<Role, Permission[]>` while preserving narrow literal inference.
- **Compiler strictness baseline:** favor `"strict": true`, `"noUncheckedIndexedAccess": true`, `"noImplicitOverride": true`, and `"verbatimModuleSyntax": true` in `tsconfig.json`.

## 3. DRY, Control Flow & Async Hygiene

- **Guard clauses & flat functions (~40–70 lines):** handle null/empty/invalid states with early returns at the top of the function so the happy path stays unindented.
- **Extract repeated pipelines & literals:** reuse existing project utilities (`lsp` `symbols`) and lift repeated call sequences, error normalizers, or long inline SQL/prompt/URL templates into shared typed helpers or constants.
- **Cancellation, backpressure & cleanup:** thread `AbortSignal` through async I/O (`fetch(url, { signal: AbortSignal.timeout(10_000) })`), never leave floating unhandled promises, use `Promise.allSettled` when partial failure must be inspected, and release timers, file handles, or event listeners in `finally` (or `using` / `Symbol.dispose`).
