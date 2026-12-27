---
title: Getting started
weight: 10
---

Install Blitz, launch the daemon, connect your AI provider, and start your first conversation in under two minutes.

### 1. Install Blitz

Pick your preferred package manager or installer:

#### macOS (Homebrew)
```bash
brew install retail-cortex/tap/blitz
```
For the desktop app, install the cask:
```bash
brew install --cask retail-cortex/tap/blitz
```
Or download the DMG for your architecture:
- [Apple Silicon (arm64)](https://github.com/retail-cortex/blitz/releases/latest/download/Blitz_1.10.0_macos_arm64.dmg)
- [Intel (x64)](https://github.com/retail-cortex/blitz/releases/latest/download/Blitz_1.10.0_macos_x64.dmg)

#### Linux
Ubuntu / Debian:
```bash
sudo apt install ./blitz-desktop_amd64.deb
```
Arch Linux:
```bash
sudo pacman -U blitz-desktop.pkg.tar.zst
```
Or install via Snap:
```bash
sudo snap install blitz
```

#### Windows
Download the setup installer or portable zip:
- [Windows x64 Setup Installer (.exe)](https://github.com/retail-cortex/blitz/releases/latest/download/Blitz_1.10.0_windows_x64_setup.exe)
- [Windows Portable (.zip)](https://github.com/retail-cortex/blitz/releases/latest/download/Blitz_windows_x64.zip)

#### IDE Extensions
- **VS Code**: Install from the Marketplace or run `code --install-extension blitz_1.10.0_vscode.vsix`.
- **JetBrains**: Install the plugin from disk (`apps/jetbrains:blitz_jetbrains`) in IntelliJ Platform 2024.3+.

### 2. Set up your AI Provider and API Key

Blitz supports 11 providers with OS keychain storage so secrets never touch disk in plaintext:

```bash
# Store your provider API key in the OS keychain
blitz config set-key gemini
# Or anthropic, openai, bedrock, azure, vertex-anthropic, ollama, antigravity, claude-acp
```

In the desktop app, open **Settings › AI Providers › Providers & keys** to manage keys and test connectivity visually.

### 3. Run Blitz

#### Terminal CLI
```bash
# Start an interactive REPL in the current workspace:
blitz

# Or execute a prompt directly:
blitz "Explain how the project is organised and how to build and test it"
```

#### Desktop App
Launch **Blitz** from your applications folder or run `blitzd` in the background and open the desktop client.

#### ACP Agent Bridge
Run Blitz as an ACP agent from Zed, Cursor, or any ACP-compliant editor:
```bash
blitz acp --cwd .
```

> **Next Step**: Learn how to configure your project harness and agents in the [User Guide](../guide/_index.md), or check [Workspace Settings](../products/desktop/studio/_index.md) to inspect your repository score and evals.
