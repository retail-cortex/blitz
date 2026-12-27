---
title: "toolchain"
weight: 29
---

Workspace language detection and isolated toolchain management. Source: [`pkg/toolchain`](https://github.com/retail-cortex/blitz/tree/main/pkg/toolchain).

## Purpose

`pkg/toolchain` detects workspace languages, resolves per-workspace version pins, installs isolated toolchains under `~/.blitz/`, and resolves executables and environment variables for Blitz-supported languages and language servers.

## Used by

`pkg/service/server` (`EnvironmentService`), `pkg/engine/lsp`, and `apps/cli` (`blitz env`).
