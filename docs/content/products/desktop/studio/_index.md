---
title: Workspace Settings
weight: 20
---

**Workspace Settings** is everything that belongs to one workspace: its own settings, specifications, agents and evals, skills, connectors, plugins, jobs, workflows, Self-Improve (SIFT) runs, rules, guardrails, and secrets. Everything Workspace Settings makes is a file in the workspace's `.agents/` folder, so you can commit it, review it in a pull request, or write it by hand.

## Open it

Open a workspace and click the **Workspace Settings** (sliders) icon at the top right of the top bar (next to the global Settings gear), or choose the pencil beside the workspace in the workspace menu or the status bar's agent menu. It opens as a panel over the chat, with the areas down its left edge; ✕ closes it. A dot on the icon means a job's last run failed. With **Show advanced** on, all eleven entries are shown in three groups; without **Show advanced**, it shows **Settings** and **Resources › Connectors**.

![Workspace Settings › Overview: the workspace's grade, its runs, eval coverage, Self-Improve actions and what needs attention](../../../images/desktop/studio-overview.png)

Workspace Settings only ever changes the workspace it's open in. What every workspace shares (your own agents and their evals, skills, connections, plugins, browser profiles, and global secrets) is in [Settings](../configure/_index.md).

## The areas

| Area | What it's for |
|---|---|
| [Overview](overview.md) | The workspace's health at a glance: a grade for each kind, the last 30 days' runs, eval coverage, Self-Improve actions, and what needs attention |
| [Settings](../configure/workspace-settings.md#a-workspaces-own-settings) | The workspace's own agent, model, permissions, browser, environment/toolchains (`EnvironmentCard`), external directories, and the rest |
| [Specs](specs.md) | The project's specification in `.agents/specs`, with review comments and requirement tracing |
| **Resources** | What the workspace's agents are and use, with four tabs: |
| › [Agents](agents.md) | Specialists with their own instructions, tools, and limits (with **Draft** and **Self-Improve**); your own agents from Settings are listed under them, each with a switch for this workspace |
| › [Skills](skills.md) | Recipes the agent follows for one kind of task, with scripts, scenarios, **Draft**, and **Self-Improve** |
| › [Evals](evals.md) | Prompts with the answers you expect, to prove an agent or skill still works after a change |
| › [Connectors](connectors.md) | Databases your agents can query, read-only unless you say otherwise, and MCP servers |
| [Plugins](plugins.md) | Workspace plugins, trust state, dynamic `config-parameters.json` configuration forms, and URN indexing |
| [Jobs](jobs.md) | Prompts or workflows that run on a schedule, unattended |
| [Workflows](workflows.md) | Steps in order, each one's output the next one's input, built on a canvas or composed with AI |
| [Self-Improve](self-improvement.md) | Daemon-owned SIFT (`/si`) runs, live status and history, diff review, and run deletion with worktree cleanup |
| [Rules](rules.md) | The work's quality: checks on each prompt, each answer, or instructions for some files; each with a switch to turn it off |
| [Guardrails](guardrails.md) | Safety and limits: prompt injection, secrets and personal data, and your own checks |
| [Secrets](secrets.md) | Tokens and passwords this workspace's prompts, instructions, and servers can use, kept out of conversations and logs |

## A good order

Starting from nothing, set up the agents first, since everything else checks or uses them; then their evals, while you still remember what each agent is for; then rules and guardrails, which watch every turn; then the jobs and workflows that use all of it. Check the [Overview](overview.md) as you go: it says what's missing. The [recipe app tutorial](../../../tutorials/studio-recipe-app.md) does exactly that, step by step, for a real project.
