---
title: Workspace Settings & Settings File
weight: 100
---

## A workspace's own settings

Each workspace can have its own provider, key, model, permissions, toolchains, and external directories, kept in `~/.blitz` and never in the folder itself. They're in **Workspace Settings › Settings**: open them from **Workspaces** in the menu bar (the pencil beside the workspace's name), the status bar's agent menu, or the workspace settings icon in the top bar.

![recipes' Workspace Settings › Settings: Workspace, Agent and model, Behaviour, then the advanced ones](../../../../images/desktop/settings-workspace.png)

- **Agent and model**: the agent the workspace starts with, and its model.
- **Behaviour**: the permission mode (such as **Auto**) and the agency level, how much the agent takes on by itself. [Safety](../../../guide/safety.md#permission-modes) describes the modes; [Agents](../../../guide/agents.md) the agency levels.
- **Language servers & toolchains** (`EnvironmentCard`): detects workspace version pins and manages isolated toolchains and language servers (`gopls`, `typescript-language-server`, `pyright`, `rust-analyzer`, `starpls`) under `~/.blitz/tools` and `~/.blitz/bin` (the UI counterpart to `blitz env`).
- **External directories**: mount folders outside the workspace root in read-only (`ro`) or read-write (`rw`) mode for the agent and file tree (the UI counterpart to `blitz config external-dirs`).
- With **Show advanced** on: **Thinking**, **Generation** (temperature and the rest, for this model), **Search**, **API keys** and the provider for this workspace only, **Permission rules**, **Standing approvals**, **Project settings** (what the project's own `.blitz/settings.toml` asks for, and whether you've trusted it), the workspace's **Settings file**, and **Context**.

A row marked **This workspace** overrides the global setting; **This model** applies to that model wherever it's used. [Configuration](../../../guide/configuration.md) explains how the global, workspace, and project settings combine.

## The settings file

Everything the forms set is in `~/.blitz/.env.toml`. With **Show advanced** on, **Show the settings file** (the `</>` button in Settings' title bar) opens it in an editor that checks it before it's saved: completion for tables, settings and values, every setting described on hover, and **Validate**, which marks problems at their lines. Keep API keys out of it: set them in **Providers & keys**. [Configuration](../../../guide/configuration.md) lists where every setting lives.
