---
title: Self-Improve
weight: 82
---

**Workspace Settings › Self-Improve** monitors and launches daemon-owned SIFT (`/si`) recursive self-improvement runs in isolated git worktrees. It lets you optimize agents, skills, scripts, rules, guardrails, jobs, workflows, evals, or repository code within a strict cost budget before reviewing and applying the winning diff.

## Open it

Click the workspace settings icon in the top bar and choose **Self-Improve** (also reachable from the **Self-Improve** button beside agents, skills, scripts, rules, guardrails, jobs, workflows, evals, and Overview items, or from the live Status Bar pill while a run is active). Unlike most other entries, **Self-Improve** stays reachable even when **Show advanced** is off.

![Workspace Settings › Self-Improve: completed SIFT run, node hierarchy, cost breakdown, and diff preview](../../../../images/desktop/studio-sift.png)

## What you can do

- **Start a run**: choose between **Workspace** (optimizing harness files in `.agents/`) and **Improve Code** modes, set the target, models, and USD budget ceiling in the setup wizard.
- **Monitor progress**: follow the live node hierarchy, per-phase cost tracking, runtime warning banners, and trial results; stop a run at any time.
- **Review & apply**: inspect the 3-dot merge-base diff for any archive node, apply the winning candidate to your workspace, or delete finished runs with automatic worktree cleanup.

More: [Self-improvement](../../../guide/self-improvement.md).
