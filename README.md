# Blitz ⚡

[![CI](https://github.com/retail-cortex/blitz/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/retail-cortex/blitz/actions/workflows/ci.yml?query=branch%3Amain)
[![Docs](https://github.com/retail-cortex/blitz/actions/workflows/docs.yml/badge.svg)](https://github.com/retail-cortex/blitz/actions/workflows/docs.yml)
[![Coverage](https://img.shields.io/badge/coverage-%E2%89%A594%25-brightgreen)](https://retail-cortex.github.io/blitz/about/coverage/)
[![Latest release](https://img.shields.io/github/v/release/retail-cortex/blitz?include_prereleases&sort=semver)](https://github.com/retail-cortex/blitz/releases)
[![Go version](https://img.shields.io/github/go-mod/go-version/retail-cortex/blitz)](go.mod)
[![License: MITNC-1.0](https://img.shields.io/badge/license-MITNC--1.0-blue)](LICENSE)
[![Documentation](https://img.shields.io/badge/docs-retail--cortex.github.io%2Fblitz-blue)](https://retail-cortex.github.io/blitz/)

> **The zero-gimmick, high-performance Go coding agent.**

Blitz reads your workspace, makes the change, checks it, and gets out of the way: no persona, no filler, no chatter. It's written in Go on Google's Agent Development Kit and supports 11 model providers: `gemini`, `anthropic`, `openai`, `ollama`, `bedrock`, `azure`, `vertex-anthropic`, `api`, `enterprise`, `antigravity`, and `claude-acp`.

<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/static/images/desktop-light.png">
  <img alt="The Blitz desktop app: the workspace's files, an editor, and the agent's chat asking to create a test, with its task list" src="docs/static/images/desktop.png">
</picture>

**Documentation: https://retail-cortex.github.io/blitz/**

## Why Blitz

- **Compiled Go.** The CLI starts in about 20 ms and idles in about 40 MB; one static binary, no runtime to install.
- **Safe by default.** Commands run in an OS sandbox (Seatbelt on macOS, bubblewrap on Linux), edits need your approval unless you've allowed them, and every turn can be undone.
- **Three ways in, one engine.** `blitz` in the terminal, the per-user service `blitzd` (which also runs scheduled workers), and a desktop app laid out like an IDE. A session started in one continues in the others.
- **Works with what you have.** `AGENTS.md`, `CLAUDE.md` and `GEMINI.md` load as project instructions; MCP servers, hooks, custom commands and Agent Skills all work.
- **Scriptable.** JSON and streaming JSON output, limits on turns, cost and time, and distinct exit codes.

## Install

Download the archive for your platform from the [releases](https://github.com/retail-cortex/blitz/releases): macOS (`darwin_arm64`, `darwin_amd64`), Linux (`linux_amd64`, `linux_arm64`) or Windows (`windows_amd64`). Each holds `blitz`, `blitzd`, the `blz` shortcut (a link to `blitz`; not on Windows) and the license files; put its folder on your `PATH`.

Desktop app installers and IDE extensions are published on the same release page:

- **macOS:** `Blitz_<version>_macos_arm64.dmg` (Apple silicon) or `Blitz_<version>_macos_x64.dmg` (Intel)
- **Windows:** `Blitz_<version>_windows_x64_setup.exe` (no administrator needed) or `Blitz_<version>_windows_x64.zip`
- **Linux:** `blitz-desktop_<version>_<arch>.deb` (Ubuntu 24.04, Debian 13 and later), `blitz-desktop_<version>_<arch>.snap`, `blitz-desktop_<version>_linux_<arch>.tar.gz`, or `blitz-desktop-<version>-1-<arch>.pkg.tar.zst` for Arch Linux (`sudo pacman -U ./blitz-desktop-<version>-1-x86_64.pkg.tar.zst`)
- **VS Code:** `blitz_<version>_vscode.vsix`

**On Linux, the shell sandbox is required.** Install bubblewrap (`sudo apt install bubblewrap`) and run `blitz security`: it says whether bubblewrap runs. On Ubuntu 24.04 and later, AppArmor restricts the user namespaces it needs; `blitz security fix-apparmor` (or **Allow bubblewrap** in the desktop app) installs an AppArmor profile that lets bwrap alone have them, asking for your password once. Until the sandbox works, workspaces don't open; to run the agent's commands unsandboxed instead, set `[sandbox] shell = "auto"` in `~/.blitz/.env.toml`.

Verify a download against this repository's release workflow:

```bash
cosign verify-blob --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github.com/retail-cortex/blitz/\.github/workflows/release\.yml@refs/tags/v' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com checksums.txt
sha256sum --ignore-missing -c checksums.txt
```

The macOS command-line binaries aren't notarized: clear the quarantine flag with `xattr -d com.apple.quarantine blitz blitzd`.

### Chromebooks (ChromeOS's Linux development environment)

The Linux `.deb` runs in ChromeOS's Linux container (Crostini): `amd64` on Intel Chromebooks such as the Pixelbook, `arm64` on ARM ones. It hasn't been tested there yet; reports are welcome.

- **Debian version.** The container is Debian 12 or 13 (`cat /etc/debian_version`); the package's libraries (GTK 3, NSS and the like) are in both. A Chromebook past its last ChromeOS update keeps its container's Debian updates, but may never move to a newer Debian.
- **Install.** `sudo apt install ./blitz-desktop_<version>_amd64.deb`, which brings bubblewrap, the shell sandbox Blitz requires on Linux: `blitz doctor` says whether it works in the container, and if it can't, `[sandbox] shell = "auto"` in `~/.blitz/.env.toml` runs commands without it. gVisor is unlikely to run there; skill scripts use bubblewrap instead.
- **A blank or garbled window.** Some Chromebooks can't pass the graphics card through the VM: start the app with `BLITZ_GPU=off blitz-desktop`, then turn off **Use the graphics card** in Settings › Appearance to keep it so.
- **Projects.** Linux sees its home directory and the folders shared with it in the Files app (under `/mnt/chromeos/`); open workspaces from there.
- **Keys.** The container has no keyring, so API keys are kept in `~/.blitz/secrets.toml`, readable only by you.
- **The service** runs as a `systemctl --user` service in the container. ChromeOS stops the container when you shut down or leave Linux idle, so scheduled workers only run while it's up.

## Quick start

```bash
blitz config init               # a commented ~/.blitz/.env.toml
blitz config set-key gemini     # your API key, into the OS keychain (or anthropic, openai)
blitz doctor                    # checks the settings, the key and the sandbox

cd ~/src/project
blitz                           # an interactive session
blitz "why does the build fail?"   # one prompt, then exit
```

In a session, ask for what you want. Blitz shows a diff before each edit and asks before commands run: `y` once, `s` for the session, `a` always, `n` no. `/undo` reverts the last turn and `/help` lists the commands. To use the desktop app and scheduled workers, start the service at login with `blitz service install`.

[Getting started](https://retail-cortex.github.io/blitz/getting-started/) goes further, and the [guide](https://retail-cortex.github.io/blitz/guide/) covers configuration, safety, models, extending and more.

## Building from source

Blitz builds with [Bazel](https://bazel.build) 9.2, which downloads Go, Node, pnpm, buf, Hugo and every dependency at pinned versions. Install [Bazelisk](https://github.com/bazelbuild/bazelisk) as `bazel` (it picks the version in `.bazelversion`); nothing else of that toolchain needs installing.

### macOS (13 or later, Apple silicon or Intel)

```bash
xcode-select --install                   # or install Xcode, and: sudo xcode-select -s /Applications/Xcode.app
brew install bazelisk
git clone https://github.com/retail-cortex/blitz.git && cd blitz
```

The builds and tests are run with the full Xcode installed.

### Linux (Ubuntu 24.04, Debian 13 and later, or Arch Linux)

Ubuntu 24.04 or Debian 13 and later:

```bash
sudo apt-get install -y git build-essential bubblewrap jq zstd
sudo curl -fsSLo /usr/local/bin/bazel https://github.com/bazelbuild/bazelisk/releases/latest/download/bazelisk-linux-amd64
sudo chmod +x /usr/local/bin/bazel       # bazelisk-linux-arm64 on ARM
git clone https://github.com/retail-cortex/blitz.git && cd blitz
```

Arch Linux:

```bash
sudo pacman -S --needed git base-devel bubblewrap jq zstd
sudo curl -fsSLo /usr/local/bin/bazel https://github.com/bazelbuild/bazelisk/releases/latest/download/bazelisk-linux-amd64
sudo chmod +x /usr/local/bin/bazel       # bazelisk-linux-arm64 on ARM
git clone https://github.com/retail-cortex/blitz.git && cd blitz
```

A C compiler (`build-essential`, `base-devel`) is for the tray's cgo, bubblewrap is the shell sandbox, and `jq` and `zstd` are required by test and package verification suites (preventing test failures on Linux and WSL 2 environments); Bazel downloads everything else, the desktop app's Electron included.

### Windows

Building on Windows isn't supported: use WSL 2 and the Linux steps (ensure `bubblewrap`, `jq`, and `zstd` are installed in WSL so tests pass). The Windows archive cross-compiles on macOS or Linux (`bazel build //release:archives`).

### Build, test and run

```bash
bazel build //:build-all                  # everything for this machine: //:build-all-linux or //:build-all-mac
bazel test //...                          # every test: Go, the desktop page, the protos

bazel run //:blitz -- doctor              # the CLI (arguments after --); built at bazel-bin/apps/cli/blitz
bazel run //:blitzd                       # the service, in the foreground
bazel run //:tray                         # the service in the system tray (Linux, macOS)
bazel run //:desktop                      # the desktop app (Electron), on this machine's service
bazel run //:desktop-web                  # the desktop page in a browser, http://localhost:5173/?fake
bazel run //:docs                         # the docs site, http://localhost:1313

bazel build //:mac-app                    # macOS: bazel-bin/apps/electron/packaging/darwin_<arm64|x64>/Blitz.app, for this Mac
bazel build //:windows-zip                # Windows (from any OS): bazel-bin/apps/electron/packaging/Blitz_windows_x64.zip
bazel build //:deb                        # Linux: bazel-bin/apps/electron/packaging/blitz-desktop_amd64.deb
sudo dpkg -i bazel-bin/apps/electron/packaging/blitz-desktop_amd64.deb   # reinstalls even at the same version
bazel build //:pacman                     # Arch Linux: bazel-bin/apps/electron/packaging/blitz-desktop.pkg.tar.zst
bazel build //:desktop-tar                # Linux: the tarball, which updates itself
bazel build --config=release //:archives  # the release archives, every platform, version from git
```

The short names are aliases in the root `BUILD.bazel`, which lists them; the full labels still work.

### Common problems

- **"bazel: command not found" or the wrong Bazel version.** Install Bazelisk as `bazel`; don't install Bazel itself.
- **`doctor` says the sandbox is unavailable on Ubuntu 24.04.** AppArmor restricts unprivileged user namespaces, which bubblewrap needs: `sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0` (or an AppArmor profile for `bwrap`). Inside Docker, the default seccomp profile blocks them too.
- **The sandbox or gVisor tests skip.** They need bubblewrap (Linux) and `runsc` (`RUNSC_PATH`); CI fails if they skip, locally they don't.
- **Out of disk space.** A full build with tests and every platform's archive takes several gigabytes under Bazel's output base; `bazel clean` frees the build outputs.
- **`go build` fails.** Use Bazel: the API's generated Go code exists only in the build.

More in [building from source](https://retail-cortex.github.io/blitz/development/building/).

## Contributing

See [CONTRIBUTING.md](docs/CONTRIBUTING.md) and the [development guide](https://retail-cortex.github.io/blitz/development/). Maintainers are listed in [OWNERS.txt](OWNERS.txt).

## License

MIT + NO CLAUDE License (MITNC-1.0): see [LICENSE](LICENSE), [NOTICE](NOTICE), and [THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES) for the software Blitz includes. Every program shows them: `blitz license` (and `/license`), `blitzd --license`, and the desktop app's **Settings › About**.

Blitz began as a Go port of [Code Puppy](https://github.com/mpfaffenberger/code_puppy) by Mike Pfaffenberger (MIT).
