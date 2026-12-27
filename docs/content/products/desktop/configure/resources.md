---
title: Resources
weight: 40
---

What every workspace shares: the same tabs as a workspace's **Workspace Settings › Resources** (which holds that workspace's own and never changes these). **Connectors** shows without **Show advanced**; the rest with it.

| Tab | What it holds |
|---|---|
| **Agents** | Your own agents, in `~/.blitz/agents`, available in every workspace. Choose one to edit it (with **Draft** at the top), or **+** for a new one. Each row says how many evals cover it: click that to open them, or **Draft evals** when there are none. [Agents](../../../guide/agents.md) |
| **Skills** | Skill registries (such as your organization's Castor registry) to install skills from, and the built-in skills. [Skills](../../../guide/skills.md) |
| **Evals** | Evals of your own agents and skills, in `~/.blitz/evals`; they run in `~/.blitz/home` so they never touch a project. [Evals](../../../guide/evals.md) |
| **Connectors** | Your own database connections, available in every workspace; a workspace can turn any of them off. **+** starts with the kind, takes a pasted connection URL, and tests before it saves (`/connect` and **Connect a database…** in the chat box's database menu open it). With **Show advanced** on, also your **MCP servers**: servers that give the agent more tools, and the resources they offer, each switched on or off, **+** for a new one. [Connectors](../studio/connectors.md), [MCP servers](../../../guide/mcp.md) |

![Settings › Resources › Connectors › MCP servers: three servers, two on](../../../../images/desktop/settings-mcp.png)
