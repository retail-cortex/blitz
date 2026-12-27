---
title: "terminal"
weight: 28
---

Cross-platform PTY terminal session manager. Source: [`pkg/terminal`](https://github.com/retail-cortex/blitz/tree/main/pkg/terminal).

## Purpose

`pkg/terminal` manages interactive shell PTY sessions (`manager.go`, `terminal.go`) with platform-specific backends for Unix (`pty_unix.go`, via `github.com/creack/pty`), Windows (`pty_windows.go`), and a fallback stub (`pty_other.go`).

## Used by

`pkg/service/server` (`TerminalService`) for the desktop app's integrated terminal panel.

Spec: [terminal](../about/specs/spec_062_terminal.md).
