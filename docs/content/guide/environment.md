---
title: Environment and toolchains
weight: 57
---

Blitz detects missing language runtimes and language servers (LSPs) for your workspace and can install them into an isolated `~/.blitz` toolchain without requiring `sudo` or modifying your shell profile.

## Supported languages and LSPs

| Language / Runtime | Detected LSP / Tool |
|---|---|
| Go | `gopls` |
| Node.js & `pnpm` | Node.js / `pnpm` |
| TypeScript | `typescript-language-server` |
| Python | `pyright` |
| Rust | `rust-analyzer` |
| R | `languageserver` |
| Starlark | `starpls` |

Blitz inspects project manifests (`go.mod`, `package.json`, `pnpm-lock.yaml`, `pyproject.toml`, `Cargo.toml`, `DESCRIPTION`, `BUILD`/`WORKSPACE`) and file extensions, and respects standard version-pin files (`.nvmrc`, `.python-version`, `rust-toolchain.toml`, `.tool-versions`).

## Isolated installation (`~/.blitz`)

Managed binaries and runtimes are installed into `~/.blitz/bin` and `~/.blitz/tools`, keeping your host system clean. Resolution always checks `~/.blitz/bin` before falling back to system `PATH`.

You can configure toolchain behavior under `[toolchain]` in `~/.blitz/.env.toml`.

## Desktop UI

- **Initial chat view**: When a workspace is missing required tools, a dismissible Environment card lists only the missing items with **Install to `~/.blitz`** and **Copy command** actions.
- **Editor & status bar**: Opening a file whose LSP is missing shows a clickable status-bar indicator or inline banner to install or open **Workspace Settings › Settings › Environment & Toolchains** (and **Language Servers**).
- **Re-check & preference**: Toggle isolated `~/.blitz` installs vs. system `PATH`, inspect detected versions, and re-check status after installing.

## CLI

Use `blitz env` (for example `blitz env status`) and `blitz doctor` to inspect detected runtimes, version pins, and missing LSPs from the terminal.
