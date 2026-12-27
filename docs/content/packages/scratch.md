---
title: "scratch"
weight: 27
---

Persistent workspace and global scratch pad storage. Source: [`pkg/scratch`](https://github.com/retail-cortex/blitz/tree/main/pkg/scratch).

## Purpose

`pkg/scratch` manages typed scratch files scoped to either the active workspace (`~/.blitz/workspaces/<id>/scratches/`) or the user's global scratch directory (`~/.blitz/scratches/`), including listing, editing, deletion, and promotion into workspace files.

## Used by

`pkg/service/server` (`ScratchService`), `apps/cli` (`blitz scratch`), and the desktop app's Scratches view.
