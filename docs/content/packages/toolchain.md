---
title: "toolchain"
weight: 29
---

Workspace language detection and isolated toolchain management. Source: [`pkg/toolchain`](https://github.com/retail-cortex/blitz/tree/main/pkg/toolchain).

## Purpose

`pkg/toolchain` detects workspace languages, resolves per-workspace version pins, installs isolated toolchains under `~/.blitz/`, and resolves executables and environment variables for Blitz-supported languages and language servers.

## Windows `.cmd` Launchers and Sandboxed Node.js

On Windows, tools installed through npm (such as Pyright and TypeScript Language Server) are generated as `.cmd` batch launchers rather than standalone binaries or Unix shell scripts. `pkg/toolchain` accommodates Windows-specific execution layouts through:

- **`.cmd` launcher discovery**: Executable resolution checks for `.cmd` launcher extensions in addition to `.exe` binaries. Launchers such as `npm.cmd`, `pyright-langserver.cmd`, and `typescript-language-server.cmd` are discovered in `~/.blitz/bin` or system `PATH` and dispatched cleanly by the process runner.
- **Sandboxed Node.js co-location**: Windows Node.js distribution packages (`.zip`) are extracted into versioned directories under `~/.blitz/tools/node/<version>/`, maintaining the co-location of:
  - `node.exe`: The standalone Node runtime.
  - `npm.cmd` and `npx.cmd`: The Windows batch launchers for package management.
  - `node_modules/`: The internal npm dependencies required by `npm.cmd`.
- **Zero-privilege npm-based tool installation**: When installing language servers like `pyright` into `~/.blitz`, `pkg/toolchain` uses the sandboxed `npm.cmd` and `node.exe` directly. Installed tools create their `.cmd` shims inside `~/.blitz/tools/<tool>/<version>/node_modules/.bin/`, which are then linked into `~/.blitz/bin/`. This allows language servers to run entirely within the user profile without requiring administrator rights, UAC elevation, or pre-existing system Node.js installations.

## Used by

`pkg/service/server` (`EnvironmentService`), `pkg/engine/lsp`, and `apps/cli` (`blitz env`).
