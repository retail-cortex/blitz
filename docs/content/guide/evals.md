---
title: Evals
weight: 57
---

An **eval** checks that your agents still answer as they should, after you change their instructions, their skills or their model. It's a list of cases, each a prompt and the answer you expect; Blitz runs each prompt on the agents you name, without changing anything in the workspace, and compares the answers with yours.

Spec: [evals](../about/specs/spec_042_evals.md).

## From an agent to its evals

Evals belong with making an agent, so in Workspace Settings they're **Agents**' second tab, and each agent's row says how many evals cover it:

1. **Write the agent or skill** (or let another agent write it).
2. **Draft its evals and scenarios.** Workspace Settings › Resources › Agents › Evals lists your agents and skills without evals or scenarios with **Draft evals**: a model reads the instructions and triggers and proposes cases. In a skill's **Scenarios** tab, **Draft scenarios** synthesizes positive and negative triggers and expected outcomes. Edit them, then save.
3. **Run them.** A run goes on in the background: leave the eval or scenario list, or close Workspace Settings, and it carries on. Open the eval or skill again to follow it, or **Stop** it.
4. **Refine.** When cases or scenarios fail, choose **Refine instructions** to have the model rewrite them with failed cases in hand, or launch **Self-Improve with SIFT** (`skill:<name>` or `agent:<name>`) directly.
5. **Run again.** Later, saving an agent or skill offers to run its evals and scenarios again.

Evals run when you make or change an agent, never during a conversation: checking each answer as it happens is what [rules and guardrails](extending.md) are for.

## Your own agents' evals

Your own agents and skills, the ones every workspace has, get evals too: **Settings › Resources › Agents › Evals**, or the evals count on one of your agents' rows in **Settings › Resources › Agents**. They're saved in `~/.blitz/evals/` and run in a folder of their own, `~/.blitz/home` (where your global jobs run), so they never touch a project's files, and they can name only your own agents and skills and Blitz's built-in ones. A workspace's evals stay in its `.agents/evals/`.

## An eval file

An eval is a Markdown file in `.agents/evals/`, so it's versioned with the project. Its cases are a table:

```markdown
---
description: Return policy answers
agents: [support, qa]   # each case runs on each; none: the active agent
skills: [policies]      # given to the agent with every prompt
near: judge             # or embedding
---
Cases from last month's tickets.

| ID | Name | Prompt | Output | Output type | Threshold | Scope |
| --- | --- | --- | --- | --- | --- | --- |
| window | Return window | What's the return window for an online order? | 30 days from delivery, with the receipt. | Near | 0.8 | Fail |
| code | | Reply with only the return code format. | RET-0000 | Exact | | Info |
```

- **Exact** passes when the answer is the expected text (spaces at the ends aside).
- **Near** passes when the answer means the same: scored from 0 to 1 and compared with the threshold. With `near: judge` (the default) a fast model, the suggestions model, scores it and says why; with `near: embedding` it's the similarity of the two texts' embeddings, from search's `search.embedding_model`.
- **Scope** is what a failure means: **Fail** fails the eval, **Warn** is a warning, **Info** is only noted.

A line break in a cell is `<br>`; a `|` is `\|`. Text above and below the table stays as you wrote it. A front matter key other than these five (`agent:` for `agents:`, say) is the eval's problem, and it doesn't run until it's fixed.

## What a case may do

Each case runs in a throwaway session, unattended. It can read the workspace, but **never changes files or runs commands**: those actions are refused, and listed with the result. Add `allow: [network]` for the web tools, or `allow: [mcp]` for MCP tools. A case stops after 25 model calls (a limit that's fixed, and says so) or 5 minutes, scoring an answer after 2 minutes, and a case that runs over is marked as an error while the run goes on to the next. Your guardrails apply as in any turn.

## Running one

In the desktop app, **Workspace Settings › Resources › Agents › Evals** lists the evals with their last run; ▶ runs one. An eval's **Cases** tab edits its cases (each opens into its editor), **Settings** its agents, skills and scoring, and **Runs** shows the run as each case is scored, with what it has cost so far (each case's agent calls and the judge's scoring), then past runs and their cost: open a result to see the expected answer beside the agent's, and why.

From the shell, for CI:

```text
blitz eval returns              # each result as it's scored, then a summary
blitz eval returns --case window
blitz eval --skill release-notes # runs skill scenarios and covering evals
blitz eval returns --json       # the whole run as JSON
```

`blitz eval` exits 0 when the eval passes, 1 when a Fail case fails, and 2 when there's no such eval or it has a problem. Runs are kept in `~/.blitz/eval-runs/`, never in the project.

For contributors modifying Blitz's built-in agents, progressive skills, or compiled `skillaudit` analyzers, see [Validating agent execution trees and skills](../development/building.md#validating-agent-execution-trees-and-skills) for running full multi-agent trajectory and write/audit tests (`//pkg/engine/treeeval:treeeval_test`) hermetic or live against `gemini/gemini-3.8-flash` and local models.
