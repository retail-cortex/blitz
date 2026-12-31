---
title: Building from source
weight: 10
---

Blitz builds hermetically with [Bazel](https://bazel.build) 9.2.0. Bazel downloads Go (`go 1.27.5`), Node, pnpm, buf, Hugo, and every dependency at pinned versions.

{{< callout type="info" emoji="📦" >}}
**Prerequisites**: You only need **Bazelisk** (which picks the Bazel version in `.bazelversion`), **git**, and platform toolchains (Xcode on macOS; `build-essential`, `bubblewrap`, `jq`, and `zstd` on Linux).
{{< /callout >}}

{{< tabs >}}
{{< tab name="macOS" >}}
{{% steps %}}

### Install Toolchain & Bazelisk

```bash
sudo xcode-select -s /Applications/Xcode.app
brew install bazelisk
```

### Clone and Build Binaries

```bash
git clone https://github.com/retail-cortex/blitz.git && cd blitz
bazel build //apps/cli:blitz //apps/service:blitzd
bazel-bin/apps/cli/blitz --version
```

### Build & Run Desktop App

```bash
bazel build //:mac-app
bazel run //:desktop
```
{{% /steps %}}
{{< /tab >}}

{{< tab name="Linux" >}}
{{% steps %}}

### Install System Dependencies

Ubuntu / Debian:
```bash
sudo apt-get install -y git build-essential bubblewrap jq zstd
```

Arch Linux:
```bash
sudo pacman -S --needed git base-devel bubblewrap jq zstd
```

Install Bazelisk:
```bash
sudo curl -fsSLo /usr/local/bin/bazel https://github.com/bazelbuild/bazelisk/releases/latest/download/bazelisk-linux-amd64
sudo chmod +x /usr/local/bin/bazel
```

### Build CLI and Debian / Arch Package

```bash
# Build CLI & service daemon
bazel build //apps/cli:blitz //apps/service:blitzd

# Build .deb package (or //:pacman on Arch)
bazel build //:deb
sudo apt install ./bazel-bin/apps/electron/packaging/blitz-desktop_amd64.deb
```

### Configure AppArmor (Ubuntu 24.04)

Ubuntu 24.04 restricts unprivileged user namespaces. Run:
```bash
blitz security fix-apparmor
```
{{% /steps %}}
{{< /tab >}}

{{< tab name="Cross-Compiling & Windows" >}}
Building natively on Windows is not supported. Use WSL 2 or cross-compile from macOS or Linux:

When testing inside WSL 2 (or Linux), ensure `bubblewrap`, `jq`, and `zstd` are installed so that test suites and package verification checks pass without failure.

```bash
# Build all release archives
bazel build //release:archives

# Build Windows portable desktop zip
bazel build //:windows-zip
```
{{< /tab >}}
{{< /tabs >}}

## Verification Commands

{{< cards cols="2" >}}
  {{< card link="../architecture/build.md" title="Hermetic Build" icon="cube" subtitle="bazel build //... compiles all applications, shared libraries, and proto targets." >}}
  {{< card link="../architecture/security.md" title="Race Detector Tests" icon="shield-check" subtitle="bazel test --config=race //... executes all Go and TypeScript unit test suites." >}}
  {{< card link="../guide/health.md" title="Preflight Verification" icon="check-circle" subtitle=".agents/scripts/preflight.sh checks formatting, licenses, dependencies, and tidy." >}}
  {{< card link="../about/coverage.md" title="Coverage Floor (94.0%)" icon="chart-bar" subtitle=".agents/scripts/test-coverage.sh verifies repo test coverage against tools/coverage/floor.txt." >}}
{{< /cards >}}
