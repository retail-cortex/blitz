# 018 — SIFT Artifact-Wide Targets, Meta-Eval Mode & Parsing Parity

Status: draft

## Overview
Extend SIFT (`/si`, `016-sift-self-improvement.md`) beyond `habits`, `skill:<name>`, and `code` to all Blitz-generated workspace artifacts—agents, skills, scripts, evals, scenarios, rules, guardrails, workflows, workers, and commands—with strict per-artifact `AllowPaths` scoping, anti-reward-hacking guardrails for Meta-Eval improvement, target introspection for UI configuration panels, and quote-aware `/si` argument parsing.

## Requirements

### Scoped Artifact Target Taxonomy (`pkg/engine/sift.go`, `pkg/engine/sift_run.go`, `pkg/engine/sift_eval.go`, `pkg/engine/sift/allowlist.go`)
- **SIFTA-01**: SIFT MUST resolve typed artifact targets (`<kind>:<name>`) and auto-scope default `AllowPaths` strictly to the targeted artifact's files so runs never drift across unrelated workspace artifacts:
  - `agent:<name>` → `.agents/agents/<name>.md` (rejecting built-in agent collisions per `SIFT-11`); evaluated via covering `.agents/evals/*.md` or synthesized agent consistency cases.
  - `skill:<name>` → `.agents/skills/<name>/SKILL.md` and `.agents/skills/<name>/references/**` (with an explicit opt-in flag to include `scripts/**`); evaluated via `skill:<name>` scenarios + covering evals or synthesized cases.
  - `script:<path>` (covering `.agents/skills/<skill>/scripts/<file>` and `.agents/scripts/<file>`) → scoped strictly to that script (plus optional test file); evaluated via sandboxed `easy_cmd`/`eval_cmd` or covering skill scenarios + `code-review` & matching language skill rubrics (`python`, `go`, `typescript`, `shell`).
  - `rule:<name>` / `guardrail:<name>` → `.agents/rules/<name>.md` or `.agents/guardrails/<name>.md`; easy-gated with `gates.Parse`, evaluated via synthesized positive/negative trigger & false-positive consistency cases + pairwise judge.
  - `workflow:<name>` / `worker:<name>` / `command:<name>` → `.agents/workflows/<name>.*`, `.agents/workers/<name>.md`, or `.agents/commands/<name>.md`; easy-gated with Blitz's schema/graph/cron validators, evaluated via dry-run rubric + pairwise judge.
- **SIFTA-02**: **Meta-Eval Improvement Mode (`eval:<name>` and `scenarios:<skill>`)**:
  - SIFT MUST support an explicit opt-in `ModeMetaEval` allowing edits *only* to `.agents/evals/<name>.md` or `.agents/skills/<skill>/scenarios/*.md`.
  - **Anti-Reward-Hacking Invariant**: Standard harness runs (`habits`, `prompts`, `agent:*`, `skill:*`, `rule:*`, etc.) MUST continue denying `.agents/evals/**` and `scenarios/**`; conversely, `eval:<name>` and `scenarios:<skill>` runs MUST deny modifying the agent, skill, or code under test.
  - Scoring MUST NOT optimize naive pass-rate (which incentivizes trivial tests); candidates MUST pass `evals.Check` / scenario validation as an easy gate and be scored via a **Meta-Eval Rubric** (instruction/edge-case coverage, discriminative power against known failure modes or baseline contrast, non-redundancy, unambiguous expected outputs) ranked by Bradley–Terry pairwise judging.
- **SIFTA-03**: **Immutable Exclusions**: `.git/**`, `.blitz/**`, `.agents/.ledger/**`, secrets/keychain files, and `.agents/specs/**` MUST remain strictly immutable (specs remain human-authored and reviewed via `/spec review`).

### Target Introspection & Parsing Parity
- **SIFTA-04**: `RecommendSelfImproveResponse` (`proto/blitz/v1/workspace.proto`) MUST include additive metadata (`artifact_kind`, `default_allow_paths`, `eval_source`, `requires_eval_cmd`) so UI configuration panels can pre-fill exact scopes and detect missing evals/scripts before launch.
- **SIFTA-05**: Both CLI (`apps/cli/internal/tui/sift.go`) and Desktop (`apps/desktop/web/src/siftCommands.ts`) `/si run` parsers MUST use shell-style quote-aware tokenization so quoted multi-word command flag values (`eval` and `easy_cmd`) parse cleanly without usage errors.
- **SIFTA-06**: All `SIFT-09`–`SIFT-11` security invariants MUST be preserved (opt-in only, `neverFromProject` for `[self_improve]`, budget/wall-time caps, symlink rejection, OS sandbox `AllowNetwork: false` for `script:`/`code` execution, and human-gated apply).

## Done when
All requirements in this specification are implemented, traced, and passing all verification checks below.

## Verification
- `bazel test --config=race //pkg/engine/... //pkg/service/server/...` covering each `<kind>:<name>` target resolver, `AllowPaths` isolation, `ModeMetaEval` anti-reward-hacking boundaries, and `RecommendSelfImprove` metadata.
- `buf breaking` against `origin/main` passes.
- CLI (`apps/cli/internal/tui:tui_test`) and Desktop (`siftCommands.test.ts`) tests covering quoted `eval "..."` and `easy "..."` parsing.
- `.agents/scripts/preflight.sh` passes.
