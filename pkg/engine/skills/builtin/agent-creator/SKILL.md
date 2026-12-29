---
name: agent-creator
description: Create and validate custom agent Markdown specifications under .agents/agents/ or ~/.blitz/agents/ with strict YAML frontmatter, least-privilege tools, skill linkages, agency levels, and execution settings
tags: [agents, authoring, customization, harness]
version: "1.1.0"
author: "Blitz"
category: workflow
agents: [conductor]
trigger_phrases:
  - create a custom agent
  - add a new agent
  - write an agent markdown spec
  - author a sub-agent
---
# Agent Creator

Design, author, and validate high-precision custom agent specifications for Blitz. Always call `list_agents` first (and `list_or_search_skills`) so the new agent never collides with a built-in agent name (`conductor`, `architect`, `sentinel`, `fabricator`, `seeker`, `arbiter`) and complements existing skills.

## 1. Agent vs. Skill Decision Gate

- Create a **custom agent** when the role benefits from **context isolation**, a **restricted toolset** (e.g. read-only auditor), a dedicated **model/tier/sampling profile**, `permission_mode: "plan"`, or **background git-worktree execution**.
- Prefer a **skill** (`.agents/skills/<name>/SKILL.md`) when the user needs a sequential in-context procedure, domain reference docs (`references/`), or sandboxed helper scripts (`scripts/`) that should retain full conversation context.

## 2. Author Canonical YAML Frontmatter

Agent frontmatter is parsed leniently so third-party agent files still load: unknown or unsupported keys (such as `model`, `color`, `hooks`, or `permissionMode`) are ignored and surfaced in `IgnoredFrontmatter` (leaving `permission_mode` at the safe workspace default). Always author canonical Blitz keys below, because invalid values on recognized Blitz keys are still strictly validated on load:

- **Required & core identity:**
  - `name`: lowercase alphanumeric identifier with `-` or `_`, max 64 chars (`^[a-z0-9][a-z0-9_-]{0,63}$`), never a built-in's name.
  - `display_name`: concise human-readable title.
  - `description`: crisp 1-sentence routing contract (`conductor` reads this to decide when to delegate via `invoke_agent`).
  - `tools`: least-privilege list of exact Blitz tool names (e.g. `read_file`, `list_files`, `glob`, `grep`, `search_workspace`, `graph_workspace`, `lsp`, `edit`, `replace_in_file`, `create_file`, `run_shell_command`, `web_fetch`, `browser`, `ask_user_question`, `todo`). Omit write and shell tools for read-only reviewers.
  - `agency_level`: `"low"`, `"medium"`, `"high"`, or `"extreme"` (no other values load).
- **Skill linkages (`skills:` + skill tools):**
  - When the agent works with code, tests, reviews, or domain playbooks, declare `skills:` (e.g. `[go, testing-tdd, code-review]` or version-ranged `sql-review@1.x`) and include `list_or_search_skills`, `activate_skill`, `read_skill_file`, and (when allowed to run analyzers/scripts) `run_skill_script` in `tools`.
- **Optional execution, model & isolation settings:**
  - `tier`: `"lightweight"` (fast retrieval/triage), `"mid"` (standard coding/testing), or `"frontier"` (deep architecture/judging).
  - `default_model`: explicit `provider/model` pin (overridden only by `[agent_models]` pins).
  - `permission_mode`: `"plan"` for read-only reviewers/auditors (or `"default"`, `"accept-edits"`, `"dont-ask"`, `"bypass"` where policy/sandbox permits).
  - `max_turns`: positive integer model-call cap per `invoke_agent` invocation.
  - `background`: `true` to run asynchronously as a background task by default; `isolation`: `"worktree"` (requires `background: true`) to run in an isolated git worktree and branch.
  - Sampling & reasoning overrides: `temperature` (`0` to `2`), `top_p` (`(0, 1]`), `max_tokens` (`>= 1`), `effort` (`minimal`, `low`, `medium`, `high`, `max`), `thinking_budget` (`>= 0`).

## 3. Engineer a High-Signal System Prompt

Keep prompts terse, persona-free, and operational (no mascot fluff or decorative emojis):
1. **Role & Output Contract:** state exact responsibilities and what a finished summary must report (changes/findings with `file:line`, verification commands run, open risks).
2. **Skill & Discovery Protocol:** instruct the agent which skills to load (`activate_skill`), which `references/` to read (`read_skill_file`), which `audit` scripts to execute (`run_skill_script`), and to navigate with `graph_workspace` / `search_workspace` / `lsp` (`outline`) before reading large files.
3. **Boundaries & Anti-Patterns:** state explicit invariants (read before editing, targeted diffs, zero hardcoded secrets, workspace `.agents/AGENTS.md` precedence).

## 4. Save & Verify

- Save to `.agents/agents/<name>.md` (shared with the repository) or `~/.blitz/agents/<name>.md` (personal across workspaces), or via the `blitz` tool (`agent save`). The registry hot-reloads on the next turn without a restart.
- Verify the file loads cleanly with zero frontmatter errors (`list_agents` or `blitz` `agent list`), and offer to draft `.agents/evals/` cases to benchmark the new agent's behavior.
