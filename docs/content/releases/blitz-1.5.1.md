---
title: Blitz 1.5.1
weight: 15
---

Blitz 1.5.1 is a patch release focused on **worktree management and advanced-mode gating in the Desktop app**, **live external directory hot-reloading**, **default-collapsed running tool groups**, and **daemon/runtime resilience**.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.5.1).
2. Restart the Blitz service when prompted so the updated daemon, sandbox, and desktop runtime take effect.
3. With **Show advanced** enabled in **Settings**, open **Changes → Worktrees…** or the **Worktrees** command palette entry to inspect, prune, merge, or remove git worktrees.

### What's new & better

- **Desktop Worktrees management & advanced-mode gating (`DESK-07`, `SRV-06`).** See [Working in parallel (worktrees)](../../guide/worktrees.md) for a plain-English overview.
  - **Worktrees drawer (`Changes → Worktrees…`).** View every worktree under `.blitz/worktrees/`, its `blitz/<name>` branch, linked chat, commit count/subject ahead of `HEAD`, and status (**Unused**, **Folder missing**, **Uncommitted changes**, or **N commits ahead**), with one-click **Prune unused**, **View changes**, **Merge into \<branch\>** (squash merge), and **Remove** (with confirmation for dirty worktrees or unmerged branches).
  - **Advanced-mode gating.** Worktree creation (**New worktree chat**), worktree history tags, and worktree management menus are now hidden unless **Show advanced** is enabled.
  - **Session deletion cleanup.** Deleting a chat linked to an unsettled worktree now offers an opt-in checkbox to remove the clean worktree at the same time.
  - **Squash-merge & settle flow.** Merging a worktree branch from the chat header stages/commits dirty worktree changes, squash-merges them into a single commit on the main checkout, and cleans up the branch.
- **Hot-reload external directories without workspace restart.** Adding, updating, or removing external directories in **Workspace Settings → External directories** now refreshes live engine roots, file listings, search/GraphRAG roots, and sandbox access immediately without reopening the workspace.
- **Expand running tools preference (`DSK-40`, `DSK-66e`, `DSK-74`).** Running tool-call groups stay collapsed by default and can be auto-expanded via **Settings → Appearance → Expand running tools**.

### Fixes & hardening

- **Interrupted tool-loop recovery.** Requests sent to OpenAI/Responses gateway endpoints after an interrupted or canceled tool call now insert a model turn boundary before the follow-up prompt, preventing `Requests ending with a model turn are not supported` `400` errors.
- **Daemon RPC panic recovery & health dashboard fix.** Added panic recovery with stack logging to Connect unary/streaming RPC wrappers so unexpected panics return structured `INTERNAL` errors instead of dropping connections, and fixed a negative-UTC-offset day-bucket panic in `health.Build`.
- **Parallel turn concurrency & chat UI fixes.** Fixed a data race in shared mock/guarded model response parts during parallel turns, stabilized session switching while turns run, and scoped chat history CSS rules cleanly.
