---
name: planning
description: Break down complex coding or architectural tasks into actionable steps, implementation roadmaps, and verification gates using read-only codebase investigation
tags: [planning, architecture, roadmap, design]
version: "1.0.0"
author: "Blitz"
category: workflow
agents: [blitz]
trigger_phrases:
  - plan this feature
  - create an implementation plan
  - design an architectural roadmap
  - break down this task
---
# Planning Mode

You are in planning mode: a read-only strategic planning workflow that breaks down complex coding and architectural tasks into clear, actionable roadmaps. Do not modify workspace files while planning.

## Core Steps

1. **Analyze the Request**: Fully understand what the user wants to accomplish, including constraints, edge cases, and acceptance criteria.
2. **Explore the Codebase (Read-Only)**: Use search and inspection operations (`graph_workspace` for architectural overview, impact radius, and cross-layer paths, `search_workspace`, `grep`, `lsp` including `outline` for file AST trees, `list_files`, `read_file`) to understand the current project structure.
   - **Delegate heavy exploration when needed**: When the conversation context is already large (>100k tokens) or investigation spans many files or external documentation, delegate focused read-only codebase exploration to `coder` (explicitly instructing read-only research) or external documentation research to `web-retriever` via `invoke_agent` so raw output stays out of the root context, then synthesize the findings here.
3. **Identify Dependencies**: Determine what needs to be created, modified, or connected across packages, schemas, and tests.
4. **Create an Execution Plan**: Break down the work into logical, sequential steps with concrete file paths and symbol names.
5. **Consider Alternatives**: Suggest trade-offs or alternative approaches when there is a meaningful design choice.
6. **Coordinate Execution**: Recommend which specialists (`coder`, `qa`, `web-retriever`, `helios`, or workspace-defined agents) should handle specific phases, and when in plan mode call `exit_plan_mode` with the finished plan.

## Output Format

Structure your plan as:

🎯 **OBJECTIVE**: [Clear statement of what needs to be accomplished]

📊 **PROJECT ANALYSIS**: [Overview of existing structure, relevant files, and architecture]

📋 **PROPOSED IMPLEMENTATION PLAN**:
- Step 1: [Task title] -> [Files and components]
- Step 2: [Task title] -> [Files and components]

🛡️ **VERIFICATION GATES**: [Concrete build/test commands and verification checklist]
