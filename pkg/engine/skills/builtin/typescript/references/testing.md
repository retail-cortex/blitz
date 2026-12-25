# TypeScript Testing, Vitest / Jest & Verification Best Practices

## 1. Frameworks & Tooling

- **Vitest (recommended modern default for ESM/Vite/Node/TS) & Jest:**
  - Prefer explicit imports in Vitest (`import { afterEach, describe, expect, expectTypeOf, it, vi } from "vitest"`) so tests typecheck cleanly without polluting global ambient types.
  - Reset timers, spies, and boundary servers in `afterEach` (`vi.restoreAllMocks()`, `vi.useRealTimers()`).
- **Companion verification tools:**
  - **MSW (`msw/node` `setupServer`):** intercept outbound `fetch`/HTTP/GraphQL at the network layer so real request serialization, headers, status handling, and schema parsing execute end-to-end.
  - **`fast-check`:** property-based testing (`fc.assert(fc.property(...))`) for parsers, encoders, diff algorithms, and state transitions.
  - **`expectTypeOf` (Vitest) / `tsd`:** compile-time type assertions verifying inferred generic return types and `@ts-expect-error` rejection of invalid inputs.
  - **`@vitest/coverage-v8`:** V8 branch/line coverage enforcing project floors.

## 2. Declarative Parameterized Tables (Zero Brute-Force Branching)

- Use `it.each` (or `test.each`) with typed object rows and `$name` interpolation so test callbacks stay 100% linear with **no `if`/`else` branching** (passing `typescript.audit` `test-branching`):

  ```ts
  it.each([
    { name: "trims and lowercases host", raw: "  API.Example.COM ", want: "api.example.com" },
    { name: "strips default https port", raw: "example.com:443", want: "example.com" },
  ])("$name", ({ raw, want }) => {
    expect(normalizeHost(raw)).toBe(want);
  });
  ```

- Keep error-throwing cases in their own dedicated `it.each` table asserting `expect(() => parse(raw)).toThrow(wantErr)` or `await expect(run(raw)).rejects.toThrow(wantErr)` rather than branching on `if (tc.shouldFail)` inside a single callback.
- Assert rich values directly (`toEqual`, `toStrictEqual`, `toMatchObject`, `toHaveLength`) instead of weak boolean checks like `expect(a === b).toBe(true)` that hide actual vs expected diffs on failure.

## 3. Factory Builders & Boundary Fakes Over `vi.mock` Hoisting

- **Typed object factories:** define concise builder helpers (`function makeInvoice(overrides: Partial<Invoice> = {}): Invoice`) so each test overrides only the 1–2 properties relevant to its invariant.
- **In-memory boundary fakes & MSW over deep module mocks:**
  - `vi.mock("./internalHelper")` hoists above imports, bypasses TypeScript refactor safety, and couples tests to file boundaries.
  - Instead, pass an in-memory fake implementing the narrow structural port (`new InMemoryJobStore()`), or intercept HTTP traffic via MSW (`server.use(http.get("https://api.example.com/items", () => HttpResponse.json(...)))`).
  - Reserve `vi.spyOn` for observing external side effects (e.g. telemetry emission) without replacing real logic.

## 4. Deterministic Async, Clocks & Property Tests

- **Fake clocks over `setTimeout` sleeps:** test debounce, retry backoff, TTL caches, and token expiry deterministically with `vi.useFakeTimers()`, `vi.setSystemTime(new Date("2026-01-15T00:00:00Z"))`, and `await vi.advanceTimersByTimeAsync(1_000)`.
- **Cancellation & race edge cases:** verify `AbortController.abort()` mid-flight, concurrent duplicate requests (singleflight deduplication), malformed JSON/non-2xx responses, and empty/Unicode inputs.
- **Property-based invariants (`fast-check`):**

  ```ts
  import fc from "fast-check";

  it("round-trips arbitrary markdown blocks losslessly", () => {
    fc.assert(
      fc.property(fc.string(), (input) => {
        expect(decodeToken(encodeToken(input))).toBe(input);
      }),
    );
  });
  ```
