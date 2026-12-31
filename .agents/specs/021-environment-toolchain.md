# 021. Environment & Toolchain Setup

Status: draft
Depends on: 005-service-daemon, 007-desktop-app

## Context
Language servers and runtime dependencies (e.g. `gopls`, `typescript-language-server`, `starpls`) are required for editor features such as go-to-definition (`F12` / `⌘-click`), hover, diagnostics, and completion. Currently, when a binary is missing from `PATH`, the editor silently degrades without surfacing an actionable error or an easy way to install it. Users also need a way to install these dependencies into an isolated `~/.blitz` sandbox without polluting their global system, and to manage tool versions per workspace.

## Goals
- Detect missing language servers and language runtimes relevant to the active workspace.
- Surface actionable setup prompts in the initial chat view, editor, and Settings.
- Support optional isolated installation into `~/.blitz/bin` (and `~/.blitz/tools`) so the host system stays clean, while still honoring binaries on system `PATH`.
- Support all Blitz-supported languages: Go, Node.js, pnpm, TypeScript, Python, Rust, R, and Starlark.
- Support per-workspace version management and pinning.
- Support seamless execution on Windows without administrator rights, including Windows `.cmd` launcher discovery and sandboxed Node.js co-location.

## Non-goals
- Hard-bundling language runtimes or LSP servers inside OS installers (`.deb`, `.dmg`, MSI).
- Replacing system package managers for users who prefer managing their own `PATH`.

## Requirements
- **ENV-01 (Workspace Detection):** Detect which languages and runtimes are used in the active workspace (by file extensions and project manifests such as `go.mod`, `package.json`, `pnpm-lock.yaml`, `pyproject.toml`, `Cargo.toml`, `DESCRIPTION`, `BUILD`/`WORKSPACE`) and check whether their corresponding LSPs and runtimes are available.
- **ENV-02 (Isolated Sandbox `~/.blitz`):** Support installing language servers and managed runtimes into `~/.blitz/bin` and `~/.blitz/tools` without requiring `sudo`, elevated UAC prompts, or modifying user shell profiles. `pkg/engine/lsp` and tool resolution must check `~/.blitz/bin` before falling back to system `PATH`. On Windows, sandboxed Node.js installations must co-locate `node.exe`, `npm.cmd`, `npx.cmd`, and `node_modules` under `~/.blitz/tools/node/<version>/` so batch launchers can execute `node.exe` and package dependencies without machine-wide installation.
- **ENV-03 (Supported Languages & Cross-Platform Install Hints):** Provide detection, cross-platform install commands, and `~/.blitz` sandboxed installation for:
  - Go (`gopls`): `go install golang.org/x/tools/gopls@latest`
  - Node.js & `pnpm`: `winget install OpenJS.NodeJS` on Windows, `brew install node pnpm` or nodejs.org on macOS/Linux
  - TypeScript (`typescript-language-server`): `npm install -g typescript-language-server typescript`
  - Python (`pyright`): `winget install Microsoft.Pyright` on Windows, `npm install -g pyright` on macOS/Linux
  - Rust (`rust-analyzer`): `rustup component add rust-analyzer` (or `winget install Rustlang.Rustup` on Windows)
  - R (`languageserver` R package): `Rscript -e 'install.packages("languageserver", repos="https://cloud.r-project.org")'` on Unix, or double-quoted `Rscript -e "install.packages(\"languageserver\", repos=\"https://cloud.r-project.org\")"` on Windows cmd/PowerShell
  - Starlark (`starpls`): GitHub release downloads
- **ENV-04 (Per-Workspace Version Management):** Allow workspaces to pin or select tool/runtime versions (respecting standard version files such as `.nvmrc`, `.python-version`, `rust-toolchain.toml`, `.tool-versions`, or workspace settings) and resolve the matching binary from `~/.blitz/tools` or system `PATH`.
- **ENV-05 (Initial Chat View Card):** When a workspace has missing environment dependencies, display a dismissible Environment setup card on the initial chat view listing only the missing tools relevant to that workspace, with actions to **Install to `~/.blitz`** or **Copy command**.
- **ENV-06 (Editor & Status Bar Feedback):** When opening a file whose language server is `MISSING`, show a clickable status-bar indicator or dismissible inline banner (`<server> not found · Install`) that triggers installation or opens Settings › Language Servers.
- **ENV-07 (Settings › Language Servers):** In `LanguageServers.tsx`, provide **Install to `~/.blitz`**, **Copy command**, and **Re-check** actions for each missing server, plus a toggle/preference for isolated `~/.blitz` installs vs. system `PATH`.
- **ENV-08 (CLI Parity):** Expose environment status and installation via `blitz doctor` and `blitz env` (`status`, `install <tool>`, `install --all`, `pin`, `unpin`) so headless and CLI users have the same visibility and `~/.blitz` install capability.
- **ENV-09 (Windows `.cmd` Launcher Discovery):** On Windows, tool discovery and execution must resolve `.cmd` batch launchers (`npm.cmd`, `pyright-langserver.cmd`, `typescript-language-server.cmd`) in addition to `.exe` binaries from both `~/.blitz/bin` and system `PATH`, enabling npm-installed language servers to launch transparently.

## Done when
- Opening a workspace with missing LSPs or runtimes surfaces the Environment card on the initial chat view and a clear status indicator in the editor.
- Users can install any supported language server (Go, Node.js, pnpm, TypeScript, Python, Rust, R, Starlark) into `~/.blitz` in one click and immediately use `F12` / `⌘-click` go-to-definition without restarting Blitz.
- On Windows, Node.js and language servers can run entirely inside `~/.blitz` without installing system-level Node.js or requiring administrator rights.
- On Windows, `.cmd` launchers (`npm.cmd`, `pyright-langserver.cmd`, `typescript-language-server.cmd`) are resolved and executed cleanly with co-located sandboxed Node.js.
- Per-workspace version pins resolve the expected tool version.

## Open questions
- Exact manifest format for Blitz-managed per-workspace version pins when no standard file (`.tool-versions`, `.nvmrc`, etc.) is present.
- Whether `blitzd` should run sandboxed installations directly via a dedicated Connect RPC endpoint with streaming progress, or delegate to a shell task.
