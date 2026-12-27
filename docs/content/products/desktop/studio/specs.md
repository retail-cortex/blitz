---
title: Specs
weight: 15
---

**Workspace Settings › Specs** is where you read, review, approve, verify, and comment on the project's numbered specification files under `.agents/specs/`. It surfaces requirement traceability and review threads stored in `.agents/.ledger/` directly alongside the rest of the workspace harness.

## Open it

Click the workspace settings icon in the top bar and choose **Specs**. All Workspace Settings entries appear once **Show advanced** is on, in the Settings title bar.

![Workspace Settings › Specs: the project's numbered specifications, status badges, and review details](../../../../images/desktop/studio-specs.png)

## What you can do

- **Browse specs**: see every specification in `.agents/specs/` in build order, with its approval status, checks, and open review items.
- **Review & inline comments**: inspect findings line by line and manage inline review comments tied to `.agents/.ledger/`.
- **Approve & verify**: record approvals and inspect requirement trace links showing where each requirement ID appears in code and commits (`blitz spec list|review|approve|verify|impact|implement|steward`).
- **Draft & revise**: jump into editing or invoke `/spec` from chat to author or revise specifications.

More: [Spec-driven development](../../../about/specs/spec_057_spec_driven.md).
