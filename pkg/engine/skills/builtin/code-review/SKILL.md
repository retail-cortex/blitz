---
name: code-review
description: Evidence-based architecture, testability, security, and code quality review guidelines enforcing blast-radius integrity, modularity, DRY, KISS/YAGNI, SOLID, declarative test suites, and resource hygiene
tags: [review, solid, dry, kiss, testability, security, architecture]
version: "2.2.0"
author: "Blitz"
category: quality
trigger_phrases:
  - review this code
  - audit these changes
  - security review
  - check architecture and code quality
  - review the diff
---
# Code Review, Testability & Security Audit Guidelines

When reviewing diffs, pull requests, or refactoring packages across any stack (Go, Python, TypeScript, React, R, SQL, Playwright):

1. **Navigate with AST, Workspace Graph & Compiled Audits First:**
   - Use `graph_workspace` (`neighbors`/impact radius), `lsp` `outline` (plus `symbols`/`references`), or `grep` before reading large files or altering symbols.
   - Run the matching stack skill's compiled `audit` script via `run_skill_script` (`go`, `python`, `typescript`, `react`, `r`, `sql`, `playwright`) to surface monolithic files, high complexity, DRY violations, unsafe patterns, and brute-force test branching immediately.
2. **Graph, Wire & Reference Integrity:**
   - Never delete, rename, or alter the signature of a function, type, constant, proto field, or DB column without verifying cross-repo callers via `graph_workspace` and `lsp` `references` / `grep`.
   - Confirm **zero** remaining callers across all packages and apps before removing dead code, and check wire/schema backwards compatibility (protobuf field numbers, JSON tags, expand-and-contract DB migrations).
3. **Modularity, Low Complexity & DRY/KISS:**
   - Flag monolithic files (> ~450–500 lines; > ~250 lines for `.tsx` components), long functions, and deep nesting; recommend cohesive splits with guard clauses and early returns.
   - Flag duplicated call sequences and repeated long inline strings/SQL/templates that belong in an existing workspace helper or constant — while rejecting premature abstractions or speculative indirection (YAGNI).
4. **Testability & High-Signal Test Suites:**
   - Flag untestable global mutable state, hardcoded clocks/URLs/paths, brute-force `if`/`else` branching inside test loops, missing helper markers (`t.Helper()`, `@pytest.fixture`, `withr::local_*`), and brittle mocks of private internals; require declarative parameterized tables, boundary fakes/real engines, and regression tests covering error and race paths.
5. **SOLID, Concurrency, Resources & Security:**
   - Verify consumer-side narrow interfaces, contextualized single-point error handling (no silent swallows or bare `except:`), deterministic resource cleanup (`defer Close()`, `with`, `try/finally`), bounded goroutines/async tasks with cancellation/timeouts, parameterized SQL/commands, path confinement (`os.Root`), authn/authz tenant checks, and zero secret/PII leakage.
6. **Evidence-Backed Findings & Downstream Verification:**
   - Report every finding with exact `file:line`, severity (`critical`, `high`, `medium`, `nit`), concrete failure scenario, and minimal fix. After refactors, build and test both the modified package and its reverse dependencies (`rdeps`, with `--config=race` and coverage floor verification).

Read `references/checklist.md` (`read_skill_file`) for the complete per-category audit checklist.
