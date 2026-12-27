---
title: Evals
weight: 30
---

**Workspace Settings › Resources › Evals** checks that both your agents and your skills still answer as they should. An eval is a set of cases, each a prompt and the answer you expect; a run gives each prompt to the agents or skills you choose, without changing files, and compares their answers with yours. Write evals right after an agent or skill, and run them whenever you change it: a model update or a tidied prompt can quietly break an agent or skill that worked last week.

## Open it

Click the workspace settings icon in the top bar and choose **Resources › Evals**. The full **Resources** tabs show once **Show advanced** is on, in the Settings title bar.

![Workspace Settings › Resources › Evals: the evals with their last run, and the agents and skills that have none](../../../../images/desktop/studio-evals.png)

Each eval shows its cases, its last run (passed, warnings, cost) and ▶ to run it. **Agents and skills without evals** lists your agents and skills that nothing checks yet, each with **Draft evals**. You can jump straight to a specific agent's or skill's evals from its row in **Resources › Agents** or **Resources › Skills**.

## Draft evals for an agent or skill

1. Under **Agents and skills without evals**, choose **Draft evals** beside the agent or skill (or **Write evals** in the agent's form, or **Draft scenarios** in a skill's Scenarios tab).
2. A model reads what the agent or skill is for, its instructions, tools, and trigger phrases and proposes cases: typical asks, edge cases, and what it should decline. Say what you'd like covered, if anything, then choose **Draft**.
3. Edit the cases until each expected answer is one you'd accept. Nothing is saved until you save.
4. Choose **Save**. It's saved as `.agents/evals/<name>.md`, a Markdown table of cases (or `.agents/skills/<name>/scenarios/*.md` for skill scenarios).

**+** (**New eval**) starts an empty one instead.

## Edit the cases

![An eval's Cases tab: each case's prompt and how it's compared, with Add a case and Draft cases](../../../../images/desktop/studio-evals-edit.png)

An eval has three tabs:

- **Cases**: each case, with its prompt and how it's compared. Open one to edit it: **ID**, **Prompt**, **Expected answer**, **Compared** (**Exact**, the expected text; **Near**, the same meaning, scored from 0 to 1 against the **Threshold**) and **If it fails** (**Fail** fails the eval, **Warn** warns, **Note** only notes it). **Add a case** adds one; **Draft cases** has the model propose more. The arrows reorder them.
- **Settings**: its name, the agents it runs on, and the rest of how it's run and scored.
- **Runs**: the run going on, each case scored as it finishes with its cost so far, then past runs. Open a result to see the expected answer beside the agent's, and why it was scored that way.

## Run it, and refine the agent or skill

1. Choose **Run** (or ▶ in the list). The run goes on in the background: leave the eval, or close Workspace Settings, and it carries on. Open the eval again to follow it, or **Stop** it.
2. When the agent or skill misses cases, choose **Refine instructions**. The model rewrites the instructions with the failed cases in hand; you review the change, and it's saved. You can also launch **Self-Improve with SIFT** directly from the failure card to optimize the prompt using tree-search in [Self-Improve](self-improvement.md).
3. Run it again.

From then on, saving the agent offers to run its evals again. In CI, `blitz eval <name>` runs an eval and fails on a **Fail** case.

More: [Evals](../../../guide/evals.md).
