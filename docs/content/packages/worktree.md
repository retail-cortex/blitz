---
title: "worktree"
weight: 32
---

Git worktree isolation for parallel work. Source: [`pkg/worktree`](https://github.com/retail-cortex/blitz/tree/main/pkg/worktree).

## Purpose

`pkg/worktree` creates, lists, and removes isolated git worktrees under `<repo>/.blitz/worktrees/<name>` on `blitz/<name>` branches so agents or jobs can edit files without modifying the user's primary working tree.

## Used by

`pkg/engine`, `pkg/service/server`, and `apps/cli`.

Spec: [parity](../about/specs/spec_027_parity.md) (§8.2).
