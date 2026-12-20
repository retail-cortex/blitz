# 016 — SIFT Self-Improvement (`/si`), Prompt/Habit Optimization & Disaggregated Event Loop

## Overview
Add budget-constrained, opt-in recursive self-improvement to Blitz based on **SIFT** (*Self Improvement via Fast Tree-search*, arXiv:2609.19526v1). SIFT pairs cheap full-file pairwise LLM-as-a-judge comparisons aggregated via a regularized Bradley–Terry (BT) model with a disaggregated asynchronous expansion/evaluation loop in isolated git worktrees, supporting both workspace harness/prompt evolution and code-benchmark evolution while sharing rubrics with Blitz's `code-review` skill and `/tiers verify`.

## Requirements

### Core SIFT Algorithm & Disaggregated Event Loop
- **SIFT-01**: `pkg/engine/sift` MUST implement a regularized Bradley–Terry Minorization–Maximization solver (`FitBradleyTerry`) with symmetric pseudo-count $\lambda > 0$, skipping self-comparisons, normalizing $\sum_i \gamma_i = n$, and stopping at tolerance $10^{-6}$ or max iterations.
- **SIFT-02**: `pkg/engine/sift` MUST sample parent nodes via $P(i) \propto \exp(-\alpha r_b(i) - \beta r_a(i) - \eta \log(1 + v_i))$, inheriting parent accuracy $a_p$ temporarily while full evaluation is pending, and selecting up to $K \le 10$ comparison targets ranked by $\alpha r_b + \beta r_a$.
- **SIFT-03**: `pkg/engine/sift` MUST execute a disaggregated asynchronous pipeline (`Orchestrator.Run`) with concurrent expansion workers, an immediate easy-gate filter before archive admission, pairwise judging, and priority-queued full evaluation workers ordered by $\alpha r_b + \beta r_a$, persisting atomic disk checkpoints and exiting without goroutine leaks.

### Dual Target Modes, Habits & Code-Review Skill Integration
- **SIFT-04**: SIFT MUST support **Harness / Prompt-Template Mode** evolving `.agents/AGENTS.md`, `.agents/EXPERIENCE.md`, `.agents/rules/**`, `.agents/skills/**/SKILL.md`, `.agents/agents/*.md`, and `.agents/commands/*.md` evaluated against `.agents/evals/*.md`, `skill:<name>` scenarios, or synthesized `habits`/`prompts` consistency suites.
- **SIFT-05**: SIFT MUST support **Code-Benchmark Mode** evolving user-declared allow-listed repository files evaluated via user-configured sandboxed `easy_cmd` and `eval_cmd` inside isolated git worktrees.
- **SIFT-06**: `pkg/engine/sift` MUST build a deterministic `HabitProfile` from workspace stack fingerprints, `remember` notes, `.agents/EXPERIENCE.md`, patterned `HarnessEvidence` items (`Corrected`, `Steered`, `Undone`, `Revised`, `ToolFailed`), and repeated `/tiers verify` (`verifyDiff`) review findings.
- **SIFT-07**: `PairwiseJudge` MUST use diff-filtered full-file candidate rendering (omitting byte-identical files across candidates and marking missing files), and MUST incorporate the active `code-review` skill + matching language/stack skills (`go`, `python`, `typescript`, `react`, `sql`, `testing-tdd`, `playwright`, and workspace `.agents/skills/` overrides), checking cross-template consistency, habit alignment, and conciseness; optional `ConsistencyTrials > 1` MUST penalize score variance across repeated trials.
- **SIFT-08**: `verifyDiff` (`pkg/engine/runtime/escalation.go`) MUST align with `code-review` skill pillars and emit `audit.KindReview` records for critical findings, which `pkg/engine/harness` MUST ingest into `Evidence` so repeated review issues inform `/reflect` and SIFT's `HabitProfile`.

### Safety, Cost Governance & Role-Based Model Assignment
- **SIFT-09**: `[self_improve]` (`pkg/config/selfimprove.go`) MUST default to `enabled = false`, `max_cost_usd = 5.00`, `nudge = true` (active only when enabled), and `schedule = ""` (off), and MUST be ignored in repository `.blitz/settings.toml` (`neverFromProject`) so a repository can never spend user funds, raise budgets, or inject `Targets` shell commands.
- **SIFT-10**: `BudgetGuard` MUST reserve conservative estimated spend before each worker call, reconcile actual `api.Usage`, cancel the shared run context immediately upon reaching `max_cost_usd` or `max_wall_time`, and refuse unpriced models unless `allow_unpriced = true`.
- **SIFT-11**: `ValidatePatchPaths` MUST enforce allow-listed paths, reject `.blitz/**`, `.git/**`, `.agents/specs/**`, `.agents/evals/**` (in Harness Mode), benchmark scripts, and `.agents/agents/*.md` names colliding with built-in agents (`IsBuiltin`), and MUST load eval definitions from the base workspace rather than candidate worktrees.
- **SIFT-12**: Users MUST be able to assign distinct models or tier aliases (`lightweight|mid|frontier`) per role (`coding`, `expand`, `judge`, optional `frontier_judge`), and `RecommendSelfImprove` MUST compute pre-flight per-phase USD cost estimates and recommended model/budget presets via `Engine.PriceOf`.

### `/si` Interface, Proactive Nudges & Human-Gated Apply
- **SIFT-13**: Sessions MUST persist per-session `/si` overrides (`si:*`) via `session.Storage` (`SelfImprove`/`SetSelfImprove`).
- **SIFT-14**: When `/si on` is enabled and `nudge` is true, `Workspace.offerSelfImprove` MUST emit throttled, zero-spend post-turn suggestions recommending a target, models, budget, and `/si run` command upon repeated failures, corrections, or `verifyDiff` findings; the agent `blitz` tool MUST also expose `si recommend` and `si status`.
- **SIFT-15**: Candidate patches MUST remain on isolated `blitz/si-*` worktree branches and MUST NOT modify the user's working tree until explicitly reviewed (`/si results`, `/si diff`) and applied via `/si apply <node>`.
- **SIFT-16**: Connect RPC (`SessionService` + `WorkspaceService`), `api.Backend`, `pkg/client`, CLI `/si`, and Desktop `/si` MUST provide full parity for configuration, recommendations, streaming progress, cancellation, diff preview, and human-gated application while maintaining `apps/desktop` $\not\to$ `pkg/engine` isolation.

## Related Specifications
- [017-skill-evals-parity.md](017-skill-evals-parity.md) — Skill Evals & Scenarios parity (`SKEV-*`).
- [018-sift-artifact-targets.md](018-sift-artifact-targets.md) — Extended artifact-wide SIFT targets, Meta-Eval mode, and quote-aware `/si` parsing (`SIFTA-*`).
- [019-sift-studio-and-events.md](019-sift-studio-and-events.md) — Daemon background runs, live Desktop eventing, SIFT Configuration Panel, and Studio integration (`SIFTU-*`).
