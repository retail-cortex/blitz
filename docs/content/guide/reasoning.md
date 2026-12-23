---
title: Reasoning
weight: 43
---

Spec: [reasoning](../about/specs/spec_066_reasoning.md).

See how the agent got to its answer—across a single turn or an entire session. In the desktop app, the **Reasoning** view draws a graph of every model call, its routing tier, the reasoning the model shared, the skills it applied, the tools it chose, what they returned, and the sub-agents it asked. It works for past chats too, grows as a turn runs, and has full CLI and TUI parity.

## Open it

- **From the chat bar**: click the graph icon next to **History**. When the active session has applied skills, the button shows a skill count badge and lists them in its tooltip. The view slides down under the top menu, which stays usable; close it with ✕ or Escape.
- **From the Session Manager**: open any saved session's row menu (`⋮`) and choose **View reasoning** to load that session directly in **Global** scope.
- **From the CLI or TUI**: run `/reasoning` inside an interactive session, or `blitz sessions reasoning <session-id>` from a shell.

## Read it

- **Down the middle (the spine)**: turn cards and the model's calls, in order. Each call shows which model answered, its routing tier badge (**Lightweight**, **Mid**, **Frontier**), an **Escalated** or **Fallback** indicator and dynamic **effort** tag when present, tokens in and out, how long it took, and what it cost (estimated at today's prices).
- **On the left**: the steps of reasoning the call shared. Fold them with the call's **steps** button.
- **On the right**: the **Skills** it applied (decorated with Type `1`/`2`/`3` badges), the **Tools** it called (a failed one is red), the **Sub-agents** it asked (open one to draw its own spine further right), and what it said. Prompt-attached skills (`\skill-name` mentions and `/skill-name` commands) appear beside the turn card before Call 1.
- **A crossed-out eye** on a call means the model reasoned but its provider doesn't share the reasoning, as with OpenAI's reasoning models.

Click any card to read it in full beside the graph: the whole step, skill metadata (type, applied depth, trigger, references and scripts used), routing facts (tier, effort, escalation/fallback note), a tool's arguments and result as JSON, **Copy**, and **Show in chat** to jump directly to that card's turn in the conversation (even from **Global** scope). Arrow keys (or `j`/`k`) move between cards in reading order; Enter opens or folds a call, sub-agent, or turn card.

## Global vs. Turn scope

Use the **Turn | Global** segmented control in the header to switch scope:

- **Turn** (default): draws one turn at a time. Use the previous/next arrows or the turn picker to switch turns (turns that applied skills display their skill count in the picker). Very large turns are drawn up to their first 1,500 cards.
- **Global**: draws every turn of the session stacked top-to-bottom along one connected spine, making it easy to trace multi-turn debugging, cross-turn skill reuse, and tier escalations in a single view. Each turn card can be folded or expanded individually; sessions with more than 5 turns auto-fold earlier turns and keep the latest turn open. Global graphs draw up to 4,000 cards.

Beneath the filter bar, the **summary strip** rolls up totals for the active scope: turn count (in Global mode), call count, reasoning steps, clickable **Skill chips** (`name` + Type `1`/`2`/`3` badge) that toggle filtering to that skill, clickable **Tier** and **Escalation** chips, and estimated cost.

## Filter presets and facet filters

Click the funnel button in the header to show or hide the filter bar. All filters are **spine-preserving**: matching cards are highlighted while their ancestor `turn`, `call`, and `agent` cards stay visible and auto-expand, so the call stack remains connected with no orphaned cards.

### Filter presets

- **All**: the full graph, subject to kind toggles and facets.
- **Call Stack & Routing**: shows only model calls and sub-agents along the spine—hiding thoughts, tools, skills, and words so you can read delegation and tier routing at a glance.
- **Skills Focus**: isolates every skill application alongside its call-stack ancestors.
- **Failures & Escalations**: isolates failed tools, skills, or sub-agents together with escalated or fallback model calls and their ancestors.

### Kind toggles and facet filters

- **Kind toggles**: lightbulb (**Thoughts**), graduation cap (**Skills**), wrench (**Tools**), robot (**Sub-agents**), and speech bubble (**Words**), plus **Open everything** and **Fold everything** in the header.
- **Facets** (combined with AND): **Skill Type** buttons (`1`, `2`, `3`), **Skill** name dropdown, **Agent** dropdown, **Tier** dropdown (**Lightweight**, **Mid**, **Frontier**, **Escalated**), **Failed only**, and free-text **Search** across titles, text, tools, models, skills, tiers, and arguments.
- Click **Reset** (which displays the active filter count) to clear presets, facets, and hidden kinds while keeping your active scope. View preferences persist automatically in `localStorage`.

## Skill Type badges (`1`, `2`, `3`)

Every skill application—`activate_skill`, `read_skill_file`, `run_skill_script`, `\skill-name` prompt mentions, and `/skill-name` slash commands, across both root and sub-agent calls—appears as a first-class **Skill** card with a numeric capability badge (see [Skills](skills.md)):

| Badge | Skill Type | What the skill bundles |
|---|---|---|
| **`1`** | `SKILL.md` only | Instructions only (`SKILL.md`). |
| **`2`** | `Skill + References` | `SKILL.md` plus a `references/` folder (no scripts). |
| **`3`** | `Skill + Scripts` | `SKILL.md` plus runnable `scripts/` (with or without `references/`—both `Skill + Scripts` and `Skill + References + Scripts`). |

Meta skills that combine member skills take the highest type across their members and show a **Meta skill** row in the detail panel.

Each skill card also tracks **realized applied depth**: if a Type `2` or Type `3` skill is activated (`Depth 1`) without reading any reference (`Depth 2`) or running any script (`Depth 3`), the card surfaces a subtle **`Depth 1/2`** or **`Depth 1/3`** indicator alongside its reference and script ratios (`refs 0/N`, `scripts 0/N`) so under-utilized skills stand out immediately.

## Session Manager skill pills and search

The **History** (Session Manager) sidebar surfaces session-level skill usage without needing to open each chat:

- Saved sessions display up to **3 inline skill pills** (`name` + Type `1`/`2`/`3` badge, highlighted in red when a skill step failed) plus a **`+N`** overflow badge when more skills were used.
- Hover any pill or `+N` badge to inspect activations, references read, scripts run, and failure counts for every skill applied in that session.
- Typing a skill name into the History **search** box filters the session list to sessions that used that skill (matching alongside session title, snapshot name, and agent).

## CLI and TUI

The terminal client provides full parity with the desktop Reasoning view, rendering the graph as an indented tree with `[T1]`/`[T2]`/`[T3]` skill badges, tier and escalation tags on calls, and a trailing **Skill & Routing Summary**.

### Interactive CLI (`/reasoning`)

```text
/reasoning                                  # Last turn
/reasoning 2                                # Turn 2
/reasoning turns                            # List every turn with calls, steps, skills, tiers, cost
/reasoning all                              # Global multi-turn tree for the whole session
/reasoning all --skills                     # Only skill applications and their call stack
/reasoning all --skill-type 3 --failed      # Failed Type 3 skill applications across all turns
/reasoning all --tier escalated --full      # Escalated calls with full step text
```

### Shell & scripting (`blitz sessions reasoning`)

```bash
# Full multi-turn reasoning tree with Skill & Routing Summary
blitz sessions reasoning <session-id> --all

# Focus on Type 2 or Type 3 skill usage across a session
blitz sessions reasoning <session-id> --all --skills --skill-type 3

# Audit escalated calls and failures
blitz sessions reasoning <session-id> --all --tier escalated
blitz sessions reasoning <session-id> --all --failed

# Export filtered reasoning (including Skills & Routing summaries) as JSON
blitz sessions reasoning <session-id> --all --json
```

Supported flags: `--turn <n>`, `--all`, `--full`, `--skills`, `--skill-type 1|2|3`, `--tier lightweight|mid|frontier|escalated`, `--failed`, and `--json`.

## Evaluating call-stack and tier-routing effectiveness

The Reasoning view is designed to help you measure whether your agents, skills, and [Model Tiering](model-tiering.md) configuration are working together effectively:

1. **Audit tier placement and delegation**: switch to **Global** scope and click **Call Stack & Routing**. Verify that routine exploration and simple edits stay on **Lightweight** or **Mid** tiers, sub-agents delegate cleanly, and **Frontier** calls happen only on genuinely complex steps.
2. **Inspect escalations and retries**: switch to **Failures & Escalations** (or click the **Escalated** chip in the summary strip / run `blitz sessions reasoning <id> --all --tier escalated`). Look at the failed tool or skill immediately before an escalation to see whether a missing skill, unclear prompt, or mis-tiered agent caused the promotion.
3. **Measure skill utilization and impact**: switch to **Skills Focus** (or click a skill chip in the summary strip). Check for `Depth 1/2` or `Depth 1/3` badges on Type `2`/`3` skills—if an agent activates a rich skill without ever reading its references or running its scripts, tighten the skill's `SKILL.md` instructions. Compare downstream calls, failures, and cost in the **Skill & Routing Summary** (`blitz sessions reasoning <id> --all --json`) across sessions to confirm a skill is reducing retries and spend.

## While a turn runs

The newest call appears as it's made, with a **Thinking…** card showing the reasoning as it streams. **Follow** (the target button) keeps it in view; move the graph and Follow turns off, click it to turn it back on.

## What it shows

The reasoning is the model's own summary, as its provider sends it. Blitz asks Gemini models that think for their thought summaries on every call (they cost nothing extra: the thinking is billed either way); turn thinking off with `thinking_budget = 0` and there's none to show. Claude shares its thinking when thinking is on (set a `thinking_budget` for the model, or use one that always thinks). OpenAI's reasoning models share at most a summary. Other models, local ones included, show their calls, tools and words; their reasoning appears only when the provider sends it apart from the answer. Secrets Blitz knows are masked, as they are in the chat. Very large turns are drawn up to their first 1,500 cards (4,000 cards in Global scope).
