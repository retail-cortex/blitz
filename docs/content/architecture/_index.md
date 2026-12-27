---
title: Architecture
weight: 40
---

Blitz is a monorepo of its applications (the CLI, the service daemon, the tray, the Electron desktop app, the VS Code extension, and the JetBrains plugin) over shared Go packages, in one Go module (`github.com/retail-cortex/blitz`) built hermetically with Bazel. Spec: [monorepo](../about/specs/spec_028_monorepo.md).

## Explore the Architecture

{{< cards >}}
  {{< card link="engine.md" title="The Engine" icon="cube" subtitle="Workspaces, phased execution loops, tools, and subagents." >}}
  {{< card link="service-api.md" title="Service API" icon="server" subtitle="Connect RPC protocol, streaming turns, and process boundaries." >}}
  {{< card link="security.md" title="Security & Sandboxing" icon="shield-check" subtitle="Bubblewrap, gVisor, permission policies, and credential security." >}}
  {{< card link="build.md" title="Hermetic Build" icon="cog" subtitle="Bazel 9.2 rules, reproducible binaries, and automated code generation." >}}
{{< /cards >}}

## Layers

```mermaid
flowchart TB
    CLI["<b>apps/cli</b><br/>blitz and its REPL"]
    DESK["<b>apps/electron · apps/desktop/web</b><br/>Electron app and React page"]
    SVC["<b>apps/service</b><br/>blitzd"]
    CONTRACT["<b>The contract</b><br/>pkg/api · pkg/client · pkg/socket · proto/blitz/v1"]
    ENGINE["<b>The engine</b><br/>pkg/engine · runtime · tools · session · …"]
    SHARED["<b>Shared</b><br/>pkg/config · secrets · i18n · images · observability · redact · legal · loginitem · textutil"]
    CLI --> CONTRACT
    DESK --> CONTRACT
    CLI -. "--local" .-> ENGINE
    SVC --> ENGINE
    SVC --> CONTRACT
    ENGINE --> CONTRACT
    CONTRACT --> SHARED
    ENGINE --> SHARED
```

- **Apps** (`apps/`) are the programs. Code private to one app lives under `apps/<app>/internal/`.
- **The contract** is what front ends program against: `pkg/api` defines `Backend`, the interface a front end drives, with the values, events and typed errors that cross it. `proto/blitz/v1` is the same contract on the wire.
- **The engine** (`pkg/engine` and below) is Blitz without a user interface. `engine.Open` builds a `Workspace` that implements `api.Backend` in process. None of it prints.
- **Shared packages** (`pkg/`) are used by every layer: settings, catalogs, images, logs and telemetry. See [shared packages](../packages/_index.md).

## The dependency rules

{{< callout type="warning" emoji="⚠️" >}}
**Strict architectural isolation**:
- Apps depend on `pkg/`, never on each other.
- Front ends (the REPL, the desktop app), `pkg/api`, `pkg/client` and `pkg/socket` never reach the engine. Only the service and the CLI's `--local` mode link it.
- Desktop front ends must never depend on `pkg/engine` (enforced via Bazel visibility and `bazel run //tools:check_deps`).
{{< /callout >}}

## One interface, two implementations

A front end holds an `api.Backend` and doesn't know which it has:

| Implementation | Where the engine runs | Used by |
|---|---|---|
| `*engine.Workspace` | In the same process | The service; the CLI with `--local` |
| `*client.Remote` | In the service, over the socket | The CLI when the service runs |

The desktop app is a third client: its page calls the service's Connect API directly, through the socket proxy of its host (`blitz-tray --serve`, `pkg/pagehost`), with a generated TypeScript client.
