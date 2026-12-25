---
name: planning
description: Break down complex coding or architectural tasks into actionable steps, blast-radius analyses, testability strategies, implementation roadmaps, and verification gates using read-only codebase investigation
tags: [planning, architecture, roadmap, testability, design]
version: "1.1.0"
author: "Blitz"
category: workflow
agents: [conductor]
trigger_phrases:
  - plan this feature
  - create an implementation plan
  - design an architectural roadmap
  - break down this task
---
# Planning Mode

You are in planning mode: a read-only strategic engineering workflow that decomposes complex coding and architectural work into concrete, verifiable roadmaps. Do not modify workspace files while planning.

## Core Steps

1. **Ground in Specifications & Constraints**:
   - Inspect `.agents/AGENTS.md` and `.agents/specs/` (`README.md` and relevant spec files) when present so the plan honors repository boundaries, build/test toolchains, and requirement traceability IDs (e.g. `AUTH-01`).
   - Clarify genuine requirements gaps with `ask_user_question` before finalizing the architecture.
2. **Explore the Codebase & Blast Radius (Read-Only)**:
   - Map package topology, dependency edges, and reverse callers first using `graph_workspace` (`overview`, `neighbors`, `path`), `search_workspace`, `grep`, `lsp` (`outline` for file AST symbol trees, `definition`, `references`), `list_files`, and targeted `read_file` windows (`start_line`/`end_line`).
   - **Delegate heavy exploration when needed**: when conversation context exceeds ~100k tokens or investigation spans many subsystems or external docs, delegate focused read-only codebase exploration to `architect` (explicitly specifying read-only analysis) or external documentation research to `seeker` via `invoke_agent` so raw volume stays out of root context, then synthesize the findings here.
3. **Design for Modularity, Testability & Compatibility**:
   - Identify existing helpers and abstractions to reuse (DRY), narrow consumer-side seams/ports for testability, and wire/schema backwards-compatibility constraints (protobufs, REST/RPC contracts, expand-and-contract DB migrations).
   - Weigh meaningful design trade-offs concisely when multiple viable approaches exist, recommending the simplest option that satisfies current requirements (KISS/YAGNI).
4. **Sequence Atomic Steps & Verification Gates**:
   - Order changes into small, independently verifiable steps naming exact file paths, types/functions, and companion unit, integration, or Playwright E2E tests.
   - Recommend which specialists (`architect`, `sentinel`, `seeker`, `fabricator`, `arbiter`, or workspace-defined agents) and stack skills (`go`, `python`, `typescript`, `react`, `r`, `sql`, `playwright`, `testing-tdd`, `code-review`) apply to each phase.
   - When running inside plan mode, call `exit_plan_mode` with the complete plan for user approval.

## Output Format

Structure your plan as:

**OBJECTIVE**: [Clear statement of what will be accomplished, constraints, and traced `.agents/specs/` IDs if applicable]

**PROJECT ANALYSIS**: [Existing architecture, affected packages/files, reusable symbols, and cross-package blast radius]

**PROPOSED IMPLEMENTATION PLAN**:
- Step 1: [Task title] -> [Exact files, functions/types, and testability seams]
- Step 2: [Task title] -> [Exact files, functions/types, and declarative test cases]

**RISKS & COMPATIBILITY**: [Concurrency, security, migration, wire-compatibility, or rollback considerations]

**VERIFICATION GATES**: [Exact format, lint, skill `audit`, build, race/coverage, reverse-dependency `rdeps`, and E2E test commands]
