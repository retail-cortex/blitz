---
name: testing-tdd
description: Language-agnostic Test-Driven Development (TDD), testability architecture, test doubles taxonomy, and verification protocol enforcing declarative assertions, parameterized tables, boundary fakes, and regression guarantees
tags: [testing, tdd, testability, unit-tests, integration-tests, quality]
version: "2.2.0"
author: "Blitz"
category: quality
trigger_phrases:
  - write tests first
  - use tdd
  - add regression tests
  - improve testability
  - increase test coverage
  - test edge cases
---
# Test-Driven Development (TDD) & Testability Protocol

Read `references/testability-and-frameworks.md` (`read_skill_file`) for the cross-language testability seam playbook, the stack framework/matcher matrix (Go, Python, TypeScript, React, R, SQL, Playwright), and the systematic edge-case taxonomy. Activate the touched stack's skill (`go`, `python`, `typescript`, `react`, `r`, `sql`, `playwright`) alongside `testing-tdd` to load its `references/testing.md` idioms and run its compiled `audit` script.

## 1. Architect for Testability First (Seams & Pure Cores)

- **Functional core, imperative shell:** keep validation, domain calculations, parsers, and state transitions pure (immutable inputs -> deterministic outputs) so core invariants test in microseconds without I/O.
- **Inject non-determinism & external boundaries:** pass clocks, random/ID generators, filesystems/streams, and HTTP/DB ports into constructors or functions via narrow consumer-defined interfaces/protocols — never rely on mutable module globals, singletons, or import-time side effects.

## 2. Execute the Red -> Green -> Refactor Cycle

1. **Red Phase (Failing Behavioral Test First)**
   - For every new capability or bug fix, write a minimal test through the public API that **reproduces the missing behavior or defect** before changing production code.
   - Use **declarative assertions** (`testify`/`go-cmp`, `pytest` plain `assert`/`pytest.raises`, Vitest/Jest `expect`, Testing Library `getByRole`, `testthat` `expect_equal`/`expect_error`) and **parameterized tables** (`t.Run` slices/maps, `@pytest.mark.parametrize`, `it.each`, `patrick::with_parameters_test_that`) — never brute-force `if`/`else` or `try`/`except` branching inside test bodies.
   - Extract repeated setup into hermetic helpers/fixtures (`t.Helper()`, `@pytest.fixture` factories, `renderWithProviders`, `withr::local_*`).
   - Run the test and confirm it fails **for the expected assertion reason** (not a syntax or wiring error).

2. **Green Phase (Minimal Compliant Implementation)**
   - Write the smallest, clearest code that satisfies the test and preserves existing contracts — no speculative generalization (KISS/YAGNI).

3. **Refactor Phase (Structural Hygiene & Full Verification)**
   - Eliminate duplication across production and test code, verify boundary fakes over brittle internal mocks, run the stack skill's `audit` script (`run_skill_script`), and execute the full test suite (with `-race` in Go, real engines in SQL, `--repeat-each=3` in Playwright, typechecks/linters, and coverage floor verification).
