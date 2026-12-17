# 010. Inline Review Comments Tied to Specs & Plans

Status: draft
Depends on: 001-overview.md, 004-engine-core.md, 005-service-daemon.md, 007-desktop-app.md

## Context
Blitz already supports ephemeral inline review comments on diffs and code files (`DSK-120`), attaching them as `review_comment` chips in the composer. However, users cannot leave inline comments inside the visual Markdown editor (`VisualEditor.tsx`), on specification documents (`SpecsPane.tsx`), or on `/plan` outputs before approving execution—nor are review comments persisted against spec requirement IDs in `.agents/.ledger/`.

## Goals
- Let users attach line- or selection-anchored inline comments on `/plan` outputs, `.agents/specs/*.md`, and visual Markdown documents.
- Feed unresolved `/plan` comments directly back into the next agent turn for plan revision before execution.
- Persist spec review comments and resolution state in `.agents/.ledger/` tied to requirement IDs.

## Non-goals
- Replacing GitHub PR review comments (handled by `011-spec-pr-steward.md`).
- Real-time multi-user collaborative editing (CRDTs).

## Requirements
- `REV-01`: `VisualEditor.tsx` and `SpecsPane.tsx` must support selecting a line/block or requirement ID and adding an inline review comment, reusing the `review_comment` attachment model.
- `REV-02`: `/plan` mode (`pkg/engine/tools/plan.go`) must support returning structured inline comments alongside `keep` / `revise` actions so the agent revises the plan before `CarryOutPrompt` execution.
- `REV-03`: `WorkspaceService` (`proto/blitz/v1/workspace.proto`) must expose RPCs to list, add, and resolve persisted spec review comments stored in `.agents/.ledger/`.
- `REV-04`: Resolved and unresolved spec review comments must be surfaced in `SpecsPane.tsx` and included in `blitz spec verify` diagnostics when unresolved blocking comments exist.

## Done when
Users can leave inline comments on diffs, visual Markdown files, specs, and `/plan` outputs; `/plan` revisions consume those comments cleanly; spec comments persist in `.agents/.ledger/`; and race tests pass.
