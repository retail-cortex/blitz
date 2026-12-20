# 017 — Skill Evals Parity (Engine, Proto & Studio)

Status: draft

## Overview
Expand Blitz's Evals system (`spec_042_evals.md`) to first-class **Skills** parity across the engine, Connect RPC protocol, CLI, and Desktop Studio. Today, agents have AI-assisted eval drafting, uncovered-agent discovery in Studio, and post-run instruction refinement, while skills only have manual scenario authoring. This specification brings full eval drafting, scenario drafting, coverage discovery, and post-run skill refinement to skills.

## Requirements

### Engine & Proto Parity
- **SKEV-01**: `Workspace.DraftEvalCases` (`pkg/engine/evaldraft.go`) and `DraftEvalCasesRequest` (`proto/blitz/v1/workspace.proto`) MUST accept an additive optional `skill` field (preserving `buf breaking` compatibility) to draft `.agents/evals/*.md` cases from a skill's `SKILL.md`, triggers, tools, references, and scripts (with secrets redacted), populating `skills: [<name>]` on the drafted eval.
- **SKEV-02**: `pkg/engine` and `WorkspaceService` (`proto/blitz/v1/workspace.proto`) MUST provide `DraftSkillScenarios` to draft positive-trigger (`executes: true`), negative-trigger (`executes: false`), and outcome scenarios directly for `.agents/skills/<name>/scenarios/*.md`.
- **SKEV-03**: `Workspace.EvalRuns` (`pkg/engine/evals.go`) and `blitz eval --skill <name>` MUST support running and listing covering `.agents/evals/*.md` alongside `skill:<name>` scenario runs.

### Desktop Studio Parity (`apps/desktop/web/src/studio/`)
- **SKEV-04**: `SkillsPane.tsx` MUST display eval/scenario coverage badges and one-click **Evals** / **Draft evals** actions on skill list rows and detail headers (matching `AgentEditor.tsx` `onEvals`), including global skill eval parity (`EV-40`).
- **SKEV-05**: `EvalsPane.tsx` and `evalCoverage.ts` MUST expand the uncovered list (`Agents without evals`) to include **Skills without evals or scenarios**, with one-click **Draft evals** targeting the skill; `EvalsPane.tsx` MUST allow filtering evals by agent or skill and toggling `DraftCases` target between Agent and Skill.
- **SKEV-06**: `SkillScenarios.tsx` MUST provide a **Draft scenarios** button alongside the existing `Try it` and `Keep it` flows.
- **SKEV-07**: Post-run `Refine` in both `EvalsPane.tsx` and `SkillScenarios.tsx` MUST detect failed skill-scoped cases/scenarios (`skillsToRefine`) and offer **Refine skill instructions** (`DraftButton` with `kind="skill"`) alongside a **Self-Improve with SIFT** CTA (`skill:<name>`).
- **SKEV-08**: All new Studio UI strings MUST have full i18n coverage (`desktop.evals.*`, `desktop.scenarios.*`, `desktop.skills.*`), and `apps/desktop` MUST remain isolated from `pkg/engine` (`bazel run //tools:check_deps`).

## Done when
All requirements in this specification are implemented, traced, and passing all verification checks below.

## Verification
- `bazel test --config=race //pkg/engine/... //pkg/service/server/...` covering skill eval drafting, scenario drafting, and `--skill` eval runs.
- `buf breaking` against `origin/main` passes with zero breaking proto changes.
- Desktop Vitest suite (`apps/desktop/web`) covering `evalCoverage.ts`, `SkillsPane.tsx`, `SkillScenarios.tsx`, and `EvalsPane.tsx`.
- `.agents/scripts/preflight.sh` passes.
