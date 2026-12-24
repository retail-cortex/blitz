---
name: code-review
description: Architecture and code quality review guidelines enforcing modularity, DRY, KISS/YAGNI, SOLID, low complexity, test quality, security, and resource hygiene
tags: [review, solid, dry, kiss, security, architecture]
version: "2.1.0"
author: "Blitz"
---
# Code Review & Architecture Hygiene Guidelines

When reviewing or refactoring code across any stack (Go, Python, TypeScript/React, SQL):

1. **Navigate with AST & Workspace Graph first:** use `graph_workspace` (`neighbors`/impact radius), `lsp` `outline` (and `symbols`/`references`), or `grep` before reading large files or modifying symbols, and run the matching language skill's compiled `audit` script (`run_skill_script` on `go`, `python`, `typescript`, `react`, or `sql`) when available to surface structural smells quickly.
2. **Graph & Reference Integrity:** never delete, rename, or alter the signature of a function, type, or constant without first checking `graph_workspace` and cross-repo `references`/`grep`. Never remove a symbol that is still referenced anywhere in the codebase; only delete dead code once zero callers are confirmed across all packages and apps.
3. **Modularity & Low Complexity:** flag monolithic files (> ~450–500 lines), oversized functions, and deep nesting; recommend splitting by cohesive responsibility with early returns.
4. **DRY, KISS & YAGNI:** flag duplicated call chains, copy-pasted blocks, and repeated long inline strings/queries that belong in a shared helper, constant, or template—while avoiding premature abstractions before real reuse exists.
5. **Best-in-Breed Tests:** flag brute-force `if`/`else` branching in test loops, hand-rolled assertion boilerplate, missing `t.Helper()`/fixtures, and internal-only mocks; prefer declarative assertions, parameterized tables, and boundary fakes.
6. **SOLID, Resources & Error Handling:** verify focused responsibilities, consumer-side small interfaces, explicit resource cleanup (`defer Close()`, `with`, `try/finally`), bounded goroutines/async tasks, parameterized SQL, and contextualized error wrapping without silent swallows.
7. **Downstream Build & Test Verification:** after any refactor, build and test not only the edited package but also its reverse dependencies (`rdeps`) across the codebase (with `--config=race` and coverage meeting the project's floor) to prove no cross-package callers were broken.

Read `references/checklist.md` (`read_skill_file`) for the detailed per-category audit checklist.
