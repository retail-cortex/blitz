---
title: "webui"
weight: 31
---

Shared TypeScript web UI package. Source: [`pkg/webui`](https://github.com/retail-cortex/blitz/tree/main/pkg/webui).

## Purpose

`pkg/webui` holds shared frontend TypeScript/Vite assets and UI modules built with Bazel (`BUILD.bazel`, `vite.config.ts`, `tsconfig.json`). Unlike most packages under `pkg/`, it is a TypeScript package rather than a Go library.

## Used by

`apps/desktop/web`.
