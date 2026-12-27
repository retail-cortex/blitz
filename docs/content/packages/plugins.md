---
title: "plugins"
weight: 24
---

Installing, verifying, and loading Blitz plugins. Source: [`pkg/plugins`](https://github.com/retail-cortex/blitz/tree/main/pkg/plugins).

## Purpose

`pkg/plugins` manages plugin directories under `~/.blitz/plugins/` described by `plugin.toml`, bundling skills, commands, agents, hooks, MCP servers, CLI commands, OAuth requirements, and optional `[index]` capabilities. It enforces trust hashes and symlink safety before enabling executable plugin components.

## Used by

`pkg/engine`, `pkg/service/server`, and `apps/cli` (`blitz plugin`).

Spec: [parity](../about/specs/spec_027_parity.md) (§7.2).
