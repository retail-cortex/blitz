---
title: Environment and toolchains
weight: 57
---

Blitz detects missing language runtimes and language servers (LSPs) for your workspace and can install them into an isolated `~/.blitz` toolchain without requiring `sudo` or modifying your shell profile.

## Supported languages and LSPs

| Language / Runtime | Detected LSP / Tool | Manual Install (macOS / Linux) | Manual Install (Windows) |
|---|---|---|---|
| Go | `gopls` | `go install golang.org/x/tools/gopls@latest` | `go install golang.org/x/tools/gopls@latest` |
| Node.js & `pnpm` | Node.js / `pnpm` | `brew install node pnpm` or nodejs.org | `winget install OpenJS.NodeJS` |
| TypeScript | `typescript-language-server` | `npm install -g typescript-language-server typescript` | `npm install -g typescript-language-server typescript` |
| Python | `pyright` | `npm install -g pyright` | `winget install Microsoft.Pyright` or `npm install -g pyright` |
| Rust | `rust-analyzer` | `rustup component add rust-analyzer` | `rustup component add rust-analyzer` or `winget install Rustlang.Rustup` |
| R | `languageserver` | `Rscript -e 'install.packages("languageserver", repos="https://cloud.r-project.org")'` | `Rscript -e "install.packages(\"languageserver\", repos=\"https://cloud.r-project.org\")"` |
| Starlark | `starpls` | Download binary from GitHub releases | Download binary from GitHub releases |

> **Note on Windows R packages:** In Windows `cmd.exe` and PowerShell, single quotes are not recognized as argument quotes by `Rscript`. Always use double quotes around the `-e` expression:
> ```powershell
> Rscript -e "install.packages(\"languageserver\", repos=\"https://cloud.r-project.org\")"
> ```

Blitz inspects project manifests (`go.mod`, `package.json`, `pnpm-lock.yaml`, `pyproject.toml`, `Cargo.toml`, `DESCRIPTION`, `BUILD`/`WORKSPACE`) and file extensions, and respects standard version-pin files (`.nvmrc`, `.python-version`, `rust-toolchain.toml`, `.tool-versions`).

## Isolated installation (`~/.blitz`)

Managed binaries and runtimes are installed into `~/.blitz/bin` and `~/.blitz/tools` (`%USERPROFILE%\.blitz` on Windows), keeping your host system clean. Resolution always checks `~/.blitz/bin` before falling back to system `PATH`.

You can configure toolchain behavior under `[toolchain]` in `~/.blitz/.env.toml`.

### Windows support and isolated Node.js

On Windows, Node.js and language servers can run entirely inside `~/.blitz` without installing system-level Node.js or requiring administrator rights:

- **Isolated runtime co-location**: Blitz downloads and extracts official Windows Node.js distribution packages into `~/.blitz/tools/node/<version>/`, keeping `node.exe`, `npm.cmd`, `npx.cmd`, and the bundled `node_modules/` co-located.
- **Windows `.cmd` launcher support**: On Windows, npm installs CLI tools as `.cmd` batch scripts rather than Unix shell wrappers or standalone binaries. Blitz automatically resolves and executes Windows `.cmd` launchers (`npm.cmd`, `pyright-langserver.cmd`, `typescript-language-server.cmd`) alongside native `.exe` executables.
- **No administrator privileges needed**: npm packages installed into `~/.blitz` run directly against the co-located `node.exe` runtime, avoiding global `npm install -g` permissions, UAC elevation prompts, or machine-wide PATH modifications.

### Native WSL Integration on Windows

Blitz supports native WSL 2 integration on Windows for both interactive terminals and sandboxed agent commands:

- **Interactive terminal drawer**: Set `tools.terminal_shell = "wsl"` (or `"wsl:Ubuntu-24.04"` to target a specific distro) in your settings to open your WSL 2 shell directly in Blitz's terminal drawer.
- **Sandboxed agent commands**: Set `tools.command_shell = "wsl"` (or `"wsl:Ubuntu-24.04"`) to run agent commands inside Bubblewrap (`bwrap`) within the target WSL 2 distro.
- **WSL LSP mode**: Configure `[lsp.<lang>] wsl = "default"` (or `"Ubuntu-24.04"`) to run language servers inside WSL. For workspaces opened from `\\wsl.localhost\<distro>\...`, Blitz automatically detects and uses the matching WSL distro for LSPs.
- **Filesystem performance**: Workspaces stored on the Linux ext4 filesystem (`\\wsl.localhost\<distro>\...`) run at native Linux I/O speeds, whereas accessing Windows files from WSL over DrvFS (`/mnt/c/...`) is significantly slower for builds, git operations, and file watching.

## Desktop UI

- **Initial chat view**: When a workspace is missing required tools, a dismissible Environment card lists only the missing items with **Install to `~/.blitz`** and **Copy command** actions.
- **Editor & status bar**: Opening a file whose LSP is missing shows a clickable status-bar indicator or inline banner to install or open **Workspace Settings › Settings › Environment & Toolchains** (and **Language Servers**).
- **Re-check & preference**: Toggle isolated `~/.blitz` installs vs. system `PATH`, inspect detected versions, and re-check status after installing.

## CLI

Use `blitz env` to inspect detected runtimes, version pins, and missing LSPs, and to install or remove isolated toolchains from the terminal:

```bash
# Check status across workspace-detected languages and toolchains
blitz env status

# Install isolated Node.js runtime to ~/.blitz (no administrator rights needed)
blitz env install node

# Install isolated Pyright language server to ~/.blitz
blitz env install pyright

# Install all missing workspace toolchains at once
blitz env install --all

# Pin a specific version for the current workspace
blitz env pin node 22.14.0
```

Use `blitz doctor` to run end-to-end diagnostics across your environment, configuration, and toolchain integrity.
