# 011. Spec-Aware PR Steward

Status: draft
Depends on: 001-overview.md, 002-monorepo-toolchain.md, 004-engine-core.md, 006-cli-tui.md

## Context
Blitz's GitHub Action (`action/blitz-action.sh`) currently posts top-level `gh issue comment` summaries, while `blitz spec verify --ci` and `blitz spec impact` run separately. Combining spec ID traceability, AST+LSP change-impact analysis, and capped Frontier diff critique (`verifyDiff`) into a single PR Steward closes the loop on pull requests.

## Goals
- Provide a single `blitz spec steward` CLI command that runs spec traceability, impact analysis, and optional Frontier diff critique.
- Post diff-anchored inline PR review comments via `action/blitz-action.sh` and fail CI on spec drift.

## Non-goals
- Auto-merging pull requests without human approval.
- Running full Bazel builds inside the steward critique step.

## Requirements
- `STWD-01`: `blitz spec steward --base <ref> --format json` must combine `blitz spec verify --ci`, `blitz spec impact`, and (when configured) capped Frontier `verifyDiff` critique into a structured JSON report with file/line anchors.
- `STWD-02`: `blitz spec steward` must exit non-zero when spec drift or missing requirement ID traceability is detected.
- `STWD-03`: `action/blitz-action.sh` must consume `blitz spec steward --format json` output and post diff-anchored inline PR review comments (falling back to a summary comment when a finding has no diff line).

## Done when
`blitz spec steward` produces deterministic diff-anchored JSON findings, exits non-zero on spec drift, `action/blitz-action.sh` posts inline PR review comments, and race tests pass.
