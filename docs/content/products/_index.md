---
title: Products
weight: 20
---

Blitz ships as multiple programs and IDE extensions over one engine.

| Program | What it is | Runs the engine |
|---|---|---|
| [`blitz`](cli.md) | The CLI: an interactive session (the REPL), a one-shot run, or an ACP server (`blitz acp`) | No: it attaches to the service, starting it when it isn't running, or starts a private one for a run with settings of its own (`--local`) |
| [`blitzd`](service.md) | The per-user service: every workspace a client opens, the jobs' schedules | Yes, for every client |
| [Blitz Desktop](desktop/_index.md) | The Electron desktop app: files, editor, previews, and chat, like an IDE | Through the service |
| [`blitz-tray`](service.md#in-the-system-tray) | The system tray companion: start/stop/restart `blitzd`, toggle MCP servers, and monitor/run jobs | Through the service |
| [VS Code extension](vscode.md) | Sidebar chat, diff previews, and file/selection context inside VS Code | Through the service |
| [JetBrains plugin](jetbrains.md) | JCEF tool window, native diff viewer, and file/selection context for IntelliJ Platform IDEs (`2024.3+`) | Through the service (or `blitz acp`) |

```mermaid
flowchart LR
    subgraph clients["Front ends"]
        CLI["blitz (REPL, one-shot)"]
        ACP["blitz acp (stdio ACP)"]
        Desk["Blitz desktop (Electron)"]
        Tray["blitz-tray"]
        VSCode["VS Code extension"]
        JB["JetBrains plugin"]
        Other["curl, gRPC clients"]
    end
    CLI -- "Connect over ~/.blitz/run/blitz.sock" --> D
    ACP -- "Connect over the socket" --> D
    Desk -- "Connect over the socket" --> D
    Tray -- "Connect over the socket" --> D
    VSCode -- "Connect over the socket" --> D
    JB -- "Connect over the socket" --> D
    Other --> D
    CLI -. "--local" .-> E2["a private blitzd, for the run"]
    subgraph D["blitzd"]
        W1["workspace A"]
        W2["workspace B"]
        S["worker scheduler"]
    end
```

A workspace (a folder opened in Blitz) has one owner at a time: the service, or the private service of one CLI running `--local`. When the service holds it, the terminal, desktop app, VS Code, and JetBrains all share its sessions, approvals, and settings, and a session started in one can be continued in any other.

The CLI and the service ship together in each [release archive](../getting-started/_index.md#install); the desktop app (which bundles `blitz-tray` and its own copies of `blitz` and `blitzd`), the VS Code `.vsix`, and the JetBrains plugin archive are packaged separately.
