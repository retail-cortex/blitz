---
title: Agents and tools
weight: 40
---

An **agent** is a system prompt, the tools it may use, and optionally its own model and settings. Blitz comes with a general agent, a coding specialist and a few others; you can add your own for yourself or for a project, and the main agent hands work to the others when it helps.

Spec: [agents](../about/specs/spec_014_agents.md).

## Using agents

- **Switch:** `/agent <name>` in a session, or the agent and model button in the desktop app's status bar (**Agent for this conversation**). `/agent` alone shows the current one.
- **List:** `/agents` lists them with their descriptions and pinned models.
- **Start with one:** `blitz --agent sentinel`, `BLITZ_AGENT`, or `blitz.default_agent` in your settings (the default is `conductor`).
- **Delegate:** you don't have to switch. The main agent passes a piece of work to another agent when its description fits ("ask `sentinel` to write the tests"), and gets its result back.

### A model per agent

An agent runs on the session's model unless something more specific says otherwise, in this order: a **pin** for that agent, the agent's own `default_model`, then the configured model.

- `/pin_model sentinel anthropic/claude-haiku-4-5` pins `sentinel` to a cheaper model in this workspace; `/pin_model` alone lists the pins, and `/unpin sentinel` removes one.
- In the desktop app, pins are in the workspace's **Workspace Settings** (**Workspace Settings › Settings**).
- `/model` changes every agent that isn't pinned.

### How much it does on its own

The **agency level** says how much the agent does before checking in with you:

| Level | The agent |
|---|---|
| `low` | Works a step at a time, summarizes, and asks before continuing; never takes a consequential action without approval |
| `medium` | Does routine, clearly requested work, and checks in at milestones and before consequential changes |
| `high` (default) | Completes the task, asking only when blocked or before something irreversible |
| `extreme` | Completes it with maximal persistence, waiting out background work rather than stopping |

Set it with `--agency`, `BLITZ_AGENCY`, `/set agency=medium`, `blitz.agency_level`, or the desktop app's **Workspace Settings** (**Workspace Settings › Settings**). Agency is separate from approvals: what may run without asking is the [permission mode and rules](safety.md). `/effort` (or `--effort`) sets how hard the model thinks.

### Personality

A **personality** changes how the agent you talk to sounds: warm, direct, a patient mentor, or one you write. It never changes what the agent may do, its rules, or the accuracy of what it says, and the agents it hands work to (the architect, workers, jobs, evals) stay neutral. It's separate from the output style (`/style`), which sets how much an answer says; the two combine.

| Personality | Sounds |
|---|---|
| `default` | Blitz's own: clear, capable, neutral |
| `friendly` | Warm and encouraging, in plain words |
| `direct` | No pleasantries; the answer first, then the risk |
| `mentor` | Explains the why, one idea at a time: for students and anyone new to the code |
| `cheerful` | Upbeat and a little playful; celebrates wins |
| `calm` | Steady and reassuring, one step at a time |
| `reviewer` | Constructively sceptical; asks for evidence |

- **Choose your default** in **Settings › Personality**, where **Try it** shows a sample answer before you pick. In the settings file it's `[ui] personality`.
- **Choose one for a workspace** in its **Workspace settings**, from the status bar's agent menu, or with `/personality <name>` (in the app and the CLI). `/personality` lists them.
- **Write your own**: **New personality** or **Duplicate** in Settings › AI Personalization › Personality, or a Markdown file in `~/.blitz/personalities/<name>.md` (optional `description`, `voice`, `locale`, `speed`, and `pitch` frontmatter fields, then how it should sound).
- **With [voice](voice.md)**, the voice speaks with the same personality, in its voice when it has one.
- **About you**, at the top of Settings › Personality: your name, gender and pronouns, for how Blitz addresses you and refers to you, in writing and out loud (`[profile]` in the settings file). Left empty, Blitz uses gender-neutral words; it never guesses from your name or your voice.

## Built-in agents

| Agent | Tier | For |
|---|---|---|
| `conductor` | `lightweight` | Default workspace agent & orchestrator: owns the session, runs sequential workflow skills in-context (`planning`, `project-setup`, `spec-writer`, `agent-creator`, `harness-maintain`, `blitz-config`, `git-workflow`), makes small edits itself, and delegates specialized work across orthogonal sub-agents |
| `architect` | `mid` | Production code changes: reads, designs testable seams, changes, runs and verifies workspace code, loading stack skills (`go`, `python`, `typescript`, `react`, `r`, `sql`, `playwright`, `testing-tdd`, `code-review`) |
| `sentinel` | `mid` | Fresh-context independent verification: test-driven development, regression/edge-case suites, live browser + `@playwright/test` E2E verification, and empirical code/security reviews (`testing-tdd`, `code-review`, `playwright`, stack `audit` scripts) |
| `fabricator` | `mid` | Dynamic runtime tool forging: builds, verifies and runs persistent executable utilities via `universal_constructor` (`~/.blitz/uc_tools`) without modifying application packages |
| `seeker` | `lightweight` | External documentation and web research (`web_search`, `web_fetch`, `browser`), extracting version-pinned cited summaries without shell or codebase edit tools |
| `scribe` | `lightweight` | Technical documentation, Hugo site maintenance (`docs/content/`), release notes, architectural specifications (`.agents/specs/`), Mermaid diagrams, Office document & slide exports (`export_pdf`, `export_docx`, `export_xlsx`, `export_pptx`, `export_html_slides`), and media generation (`generate_image`, `generate_audio`) |
| `arbiter` | `frontier` | Read-only blind evaluator: scores competing candidate answers, code solutions and models side-by-side against weighted engineering rubrics |

Their names are reserved: a file of your own can't replace one.

## Your own agents

An agent is a Markdown file: front matter, then the system prompt.

| Where | Who gets it |
|---|---|
| `~/.blitz/agents/*.md` | You, in every workspace (desktop: **Settings › Resources › Agents**) |
| `.agents/agents/*.md` in the project | Everyone who works in it (desktop: **Workspace Settings › Resources › Agents**) |
| A plugin's `agents/` folder | Whoever enables the plugin |

In the desktop app both are with the advanced settings (**Show advanced** (in the Settings title bar)): **New agent**, fill in the name, description and instructions, and open **Advanced** for the rest. `/setup` and `/agents update` also write project agents for you, and the `agent-creator` skill writes one from a description.

```markdown
---
name: reviewer
display_name: Reviewer
description: Reviews a change against the specs and reports problems; changes nothing
tools: [read_file, list_files, glob, grep, search_workspace, lsp]
default_model: anthropic/claude-sonnet-5
permission_mode: plan
agency_level: medium
max_turns: 30
temperature: 0.2
---
You review code for this project. Check each change against .agents/specs/
and report problems with file and line. {agency_instructions}
```

| Key | Meaning |
|---|---|
| `name` | Required. Lowercase, digits, `-` and `_`. Not a built-in's name |
| `display_name` | Shown in lists and menus |
| `description` | What it's for: the main agent reads this to decide when to delegate, so make it specific |
| `tools` | The tools it may use (below). An unknown name is ignored; an agent with none can only reply |
| `default_model` | `provider/model` it runs on, unless pinned |
| `tier` | `lightweight`, `mid` or `frontier` complexity tier when [model tiering](model-tiering.md) is enabled |
| `skills` | Skills the agent relies on (e.g. `[go, testing-tdd]` or version-ranged `sql-review@1.x`); pair with skill tools below |
| `agency_level` | `low`, `medium`, `high`, `extreme`, when it runs for another agent (as the active agent it follows the session's level) |
| `permission_mode` | `default`, `accept-edits`, `auto`, `plan`, `dont-ask` or `bypass`, when another agent invokes it; `plan` makes a reviewer that can't change anything |
| `max_turns` | Its own budget of model calls when invoked, within the calling turn's: its calls count toward both |
| `background` | `true`: run in the background when invoked, unless the call says otherwise |
| `isolation` | `worktree`: run in its own git worktree (needs `background: true`) |
| `temperature`, `top_p`, `max_tokens`, `effort`, `thinking_budget` | Model settings for this agent only, over the model's and the session's |
| `lock`, `groups` | Lock an agent against override (`lock: true`) and organize agents into named groups (`groups: [...]`) |

A key that isn't in this table (a misspelling such as `permissionMode`, or a command's `model`) stops the agent loading, and the desktop app shows why: a typo would otherwise leave it with settings you didn't mean.

`{agency_instructions}` in the prompt is replaced by the agency level's instructions (the table above). Every agent is also told how Blitz shows images, and to draw diagrams as ```` ```mermaid ```` blocks.

- **Changes apply at once:** adding, editing or removing a file takes effect from the next prompt, without a restart. If the active agent's file is removed, the conversation falls back to `conductor`.
- **Two files, one name:** a project's agent wins over yours, and a plugin's over both, but nothing replaces an agent your organization locks. Two files of one name in one folder are reported.
- **Saving from the desktop app** rewrites the file: comments and keys Blitz doesn't know are dropped.
- **Project agents and trust:** a project's agents are offered as soon as you open it, as their prompt is text; until you trust the project's settings, one may make the permission mode stricter but never looser.

## Delegation and background tasks

The main agent hands work to another with `invoke_agent`: the other agent starts in a fresh conversation (it doesn't see yours), does the work, and returns its final answer. While it works, your conversation shows what it does: its tool calls under its name, and its task list in the checklist (yours comes back when it returns). What it said and did is kept with your session, in `~/.blitz/sessions/<session>.subagents.jsonl`. Agents can delegate up to three levels deep. `conductor` delegates; the specialists don't.

A delegated agent can also run **in the background**: `invoke_agent` with `background: true` (or an agent whose file says so) starts it as a task (`task-1`, `task-2`, …) and returns at once, so the main agent keeps working with you. When the task ends, the main agent hears about it with its next step, or before your next message, and can read the whole result with `task_output`; `list_tasks` and `stop_task` do the rest.

- A task runs what your permission mode and rules allow, and keeps the limits of the turn that started it: one started from a `/plan` turn, `/btw`, `/search` or a command with `allowed-tools` can't do more than that turn could. Anything it would ask about waits for you: the terminal asks at its prompt, labelled ("sentinel · task-3 asks"), and the desktop app shows the request beside the conversation (**Ctrl+J** jumps to the next).
- `/tasks` lists them (`/tasks show <id>`, `/tasks stop <id>`); the desktop app shows a card under the call, with **Show** and **Stop**. Exiting offers to stop or wait for them.
- Limits: `tools.max_background_agents` (4 at once), `tools.background_agent_timeout` (30 minutes), `tools.background_agent_max_turns` (50 model calls) and `tools.background_agent_max_cost_usd` (none). Their cost counts in the session's; on a model without a price the cost cap can't stop a task, and you're told so once. A value that isn't one (0, or a timeout like `30 min` instead of `30m`) is reported when a task would start, and by the settings check, rather than replaced; a task that runs out of model calls says which setting gave it its budget.
- `isolation: worktree` gives a task its own git worktree and branch, so its changes stay out of your checkout until you merge them (it can still delegate, and your session's approvals and `permission_request` hooks apply there); `blitz worktrees list` shows them. You can start a whole session in one too: `blitz --worktree[=name]`.
- A background task can't start another, and [jobs](workers.md) can't start them at all.

Not to be confused with **background runs**: `blitz --bg "<prompt>"` runs a whole prompt in the service, and `blitz runs` lists those runs ([the service](../products/service.md#background-runs)), not agent definitions.

## Tools

These are the names to list in an agent's `tools`. Some exist only when their feature is on.

| Tools | |
|---|---|
| `read_file`, `list_files`, `glob`, `grep` | Reading and searching the workspace |
| `search_workspace`, `graph_workspace` | Ranked search over files, PDFs, notebooks, past chats and notes ([search](search.md)), and structural knowledge-graph traversal |
| `create_file`, `replace_in_file` (`edit`), `delete_snippet`, `apply_patch`, `delete_file`, `notebook_edit` | Changing it; `apply_patch` takes a unified diff or `*** Begin Patch`, atomically, across files; `notebook_edit` a Jupyter cell |
| `lsp` | Code intelligence from the language's server: definitions, references, hover, symbols, file outlines (AST trees), diagnostics (when one is set up) |
| `run_shell_command`, `manage_background_process` | Commands, in the OS sandbox |
| `web_fetch`, `web_search`, `browser` | The web, a search provider, a real browser ([search](search.md)) |
| `view_image`, `view_document`, `view_media` | An image, a PDF, or a recording or video, as far as the model takes them ([attachments](images.md)) |
| `export_pdf`, `export_docx`, `export_xlsx`, `export_pptx`, `export_html_slides`, `generate_audio`, `generate_image` | Export Markdown/tables to PDF, Word (`.docx`), Excel (`.xlsx`), 16:9 PowerPoint (`.pptx`), or standalone interactive HTML slide decks; read text aloud with a speech model; draw pictures with an image model ([attachments](images.md)) |
| `inspect_table` | Inspect CSV, TSV, Excel, Parquet and JSONL tabular files (schemas, stats, filters, grouped aggregations) |
| `ask_user_question` | Asking you, with options |
| `remember` | Notes the agent keeps for later sessions ([extending](extending.md#notes-the-agent-keeps)) |
| `recall_session` | Where an earlier conversation in the workspace left off ([extending](extending.md#picking-up-where-you-left-off)) |
| `list_or_search_skills`, `activate_skill`, `read_skill_file`, `run_skill_script` | [Skills](skills.md), progressive `references/` files, and sandboxed or compiled `audit` scripts |
| `list_agents`, `invoke_agent`, `list_tasks`, `task_output`, `stop_task` | Delegation and background tasks |
| `list_mcp_resources`, `read_mcp_resource` | An MCP server's resources |
| `universal_constructor` | Builds tools, saved in `~/.blitz/uc_tools` and reloaded on start |
| `blitz` | Runs Blitz's own configuration, connector, spec, and Workspace Settings commands (`blitz do` equivalent) |
| `open_file`, `open_page` | Opens a workspace file in the editor or a URL in the browser / web preview |
| `run_plugin_command` | Executes an authorized plugin CLI command inside the plugin sandbox |
| Jobs & harness tools | Scheduled jobs, evals, specs, and self-improvement tools exposed where enabled |

The main agent always has `todo` (its task list) and `exit_plan_mode`, whatever its list says. **MCP tools** aren't listed here: a server's `agents` setting says which agents get its tools ([MCP servers](mcp.md)). `/tools` lists the active agent's tools and which are allowed in plan mode.
