---
title: Blitz 1.10.2
weight: 1
---

Blitz 1.10.2 is a **Windows, WSL 2, and macOS packaging release** that brings **native WSL 2 integration, Windows `.cmd`/`.bat` toolchain support, an OS-level daemon lock on Windows, and macOS Electron Frameworks Mach-O signing**.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.10.2).
2. Restart the Blitz service when prompted so the updated daemon, toolchain installers, and platform fixes take effect.
3. On Windows, open **Workspace Settings → Settings → Environment & Toolchains** to configure WSL 2 or retry Python/TypeScript language server installation if it previously failed.

### What's new & better

- **Native WSL 2 Integration on Windows.**
  - Added `tools.terminal_shell` and `tools.command_shell = "wsl"` so Blitz can run terminal sessions and commands directly inside your WSL 2 distribution.
  - Added Bubblewrap-in-WSL sandboxing for isolated command execution inside WSL 2.
  - Added optional WSL LSP mode and `blitz doctor` WSL checks to validate distribution availability, sandbox readiness, and path translation.
- **Windows `.cmd`/`.bat` Launchers & Configurable TypeScript Pin (#195).**
  - Recognized standard Windows `.cmd` and `.bat` shims (`npm.cmd`, `pyright-langserver.cmd`, `typescript-language-server.cmd`) alongside co-located sandboxed Node.js in `~/.blitz`.
  - Added a configurable `typescript` version pin with `package.json` auto-suggestion so `typescript-language-server` resolves the matching `tsserver.js` without hardcoding a major version (see also [Install Python and TypeScript language servers on Windows](../windows-npm/)).
- **Windows Daemon Lock (`blitzd.exe`).**
  - Added an OS-level daemon lock on Windows to prevent duplicate `blitzd.exe` processes from spawning during restarts.
- **Developer Tooling & Build Prerequisites.**
  - Added the `//:desktop-windows` WSL dev runner target.
  - Documented `jq` and `zstd` as Linux and WSL build prerequisites.
- **macOS Electron Frameworks Mach-O Signing (#190).**
  - Signed nested Mach-O binaries inside macOS Electron Frameworks so Gatekeeper and notarization checks pass cleanly.

### Good to know

- `docs/content/releases/windows-npm.md` remains in place; this release complements it with the full `v1.10.2` changelog.
- On Windows, if `npm.exe not found` previously blocked Pyright or TypeScript language server installation, retry the installation in **Workspace Settings → Settings → Environment & Toolchains**.
