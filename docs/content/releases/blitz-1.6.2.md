---
title: Blitz 1.6.2
weight: 1
---

Blitz 1.6.2 introduces **budget-constrained SIFT recursive self-improvement (`/si`)** (`SIFT-01`–`SIFT-16`), combining pairwise full-file LLM judging with regularized Bradley–Terry ranking, a disaggregated worktree search loop, workspace habit and prompt-template optimization, and shared `code-review` skill and `/tiers verify` feedback integration.

### What's new & better

- **SIFT recursive self-improvement (`/si`) & disaggregated worktree loop (`SIFT-01`–`SIFT-05`).**
  - Added `pkg/engine/sift/` implementing SIFT (*Self Improvement via Fast Tree-search*, arXiv:2609.19526v1): regularized Bradley–Terry Minorization–Maximization aggregation (`FitBradleyTerry`), rank-based parent sampling with visit-count exploration (`SampleParent`), top-$K$ target selection (`SelectTargets`), easy-gate pre-filtering, priority-queued full evaluations, and atomic disk checkpoints (`checkpoint.json`).
  - Supports **Harness & Prompt-Template Mode** (evolving `.agents/AGENTS.md`, `.agents/EXPERIENCE.md`, `.agents/rules/**`, `.agents/skills/**/SKILL.md`, `.agents/agents/*.md`, and `.agents/commands/*.md` against `.agents/evals/*.md`, `skill:<name>` scenarios, or synthesized `habits`/`prompts` consistency suites) and **Code-Benchmark Mode** (evolving user-declared `allow_paths` evaluated via sandboxed `easy_cmd` and `eval_cmd`).
  - Candidate patches execute inside isolated `blitz/si-*` git worktrees and never mutate the working tree until explicitly reviewed (`/si results`, `/si diff <node>`) and applied (`/si apply <node>`).
- **Cost governance, role-based models & pre-flight recommendations (`SIFT-09`–`SIFT-12`).**
  - Added user-only `[self_improve]` configuration (`pkg/config/selfimprove.go`), ignored in repository `.blitz/settings.toml` (`neverFromProject`), defaulting to `enabled = false`, `max_cost_usd = 5.00`, `allow_unpriced = false`, `nudge = true`, and `schedule = ""` (off).
  - Users can assign distinct models or tier aliases (`lightweight|mid|frontier`) per role (`coding`, `expand`, `judge`, and optional `frontier_judge`), inspect phase USD projections and presets via `/si recommend` or `blitz` (`si recommend`, `si status`), and rely on `BudgetGuard` for atomic pre-call reservations and immediate cancellation at the cap.
- **Workspace habits, prompt consistency, `code-review` skill & `/tiers verify` bridge (`SIFT-06`–`SIFT-08`, `SIFT-14`).**
  - `BuildHabitProfile` aggregates workspace stack markers, `remember` preferences, `.agents/EXPERIENCE.md`, patterned `HarnessEvidence`, and repeated `/tiers verify` (`verifyDiff`) critical review findings logged as `audit.KindReview`.
  - `PairwiseJudge` renders diff-filtered full files (`RenderDiffFiles`) alongside active `code-review` and matching language/stack skill rubrics (`go`, `python`, `typescript`, `react`, `sql`, `testing-tdd`, `playwright`, and custom `.agents/skills/`), scoring cross-template consistency, habit alignment, and conciseness.
  - Added throttled, zero-spend post-turn nudges (`offerSelfImprove`) when `/si on` is active and recurring failures or review issues cross threshold, plus full CLI, Desktop, Connect RPC, and `pkg/client` parity.
