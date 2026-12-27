---
title: Spec-driven workflow
weight: 60
---

Blitz connects repository specifications (`.agents/specs/`) to inline review comments, automated pull-request stewardship, and background knowledge distillation.

## Specifications and inline review comments

- Specifications live under `.agents/specs/*.md` and are surfaced in **Workspace Settings › Specs** alongside the Visual Editor.
- You can attach line-, block-, or requirement-ID-anchored inline review comments inside the Visual Editor, on spec files, and on `/plan` outputs before approving execution.
- Unresolved `/plan` comments feed directly back into the next agent turn so the agent revises the plan before executing it.
- Spec review comments and their resolution state persist in `.agents/.ledger/` tied to requirement IDs. Unresolved blocking comments appear in **Workspace Settings › Specs** and in `blitz spec verify` diagnostics.

## Spec-aware PR steward (`blitz spec steward`)

`blitz spec steward` combines specification verification, change-impact analysis, and optional LLM diff critique in one command:

```sh
blitz spec steward --base origin/main --format json
```

- Combines `blitz spec verify --ci`, `blitz spec impact`, and (when an API key is configured) capped diff critique into diff-anchored JSON findings.
- Exits non-zero when spec drift or missing requirement ID traceability is detected.
- Pairs directly with the GitHub Action's `mode: steward` (see [GitHub Action](github-action.md)) to post inline PR review comments automatically.

## Automatic cross-session knowledge distillation

When a session ends or compacts context, a background distiller extracts durable workspace facts and preferences using the workspace background worker group (and `lightweight` tiering when enabled):

- Extracted items are deduplicated against existing `remember` notes and `.agents/EXPERIENCE.md`.
- Updates to tracked `.agents/EXPERIENCE.md` are **never** written silently—they are surfaced as human-gated proposals via `harnessState.Proposals` for review before committing.
