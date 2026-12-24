---
name: agent-creator
description: Create and validate custom agent Markdown specifications under .agents/agents/ or ~/.blitz/agents/ with YAML frontmatter, curated tools, agency_level, and optional model settings
tags: [agents, authoring, customization, harness]
version: "1.0.0"
author: "Blitz"
category: workflow
agents: [blitz]
trigger_phrases:
  - create a custom agent
  - add a new agent
  - write an agent markdown spec
  - author a sub-agent
---
# Agent Creator

Design, write, and validate custom agent specifications for Blitz. Check `list_agents` first so the new agent does not collide with any built-in agent name.

## Steps

1. **Define clear metadata in YAML frontmatter:**
   - `name`: unique lowercase alphanumeric identifier with hyphens (e.g., `docker-expert`)
   - `display_name`: a short human-friendly name
   - `description`: concise summary of capability (used by `blitz` to route tasks)
   - `tools`: curated list of tools relevant to the agent (only what it needs)
   - `agency_level`: `"low"`, `"medium"`, `"high"`, or `"extreme"`
   - Optional: `tier` (`"lightweight"`, `"mid"`, or `"frontier"`), `permission_mode` (`"plan"` for read-only reviewers), and model settings for the agent alone: `temperature`, `top_p`, `max_tokens`, `effort` (`minimal`, `low`, `medium`, `high`, `max`), and `thinking_budget`
2. **Structure the system prompt with:**
   - Identity & core philosophy
   - Step-by-step workflow guidelines
   - Anti-patterns to avoid
3. **Save the agent Markdown file** into the workspace's `.agents/agents/<name>.md` (shared with the repo) or the user's `~/.blitz/agents/<name>.md` (personal across workspaces). Agents load automatically without a restart.
