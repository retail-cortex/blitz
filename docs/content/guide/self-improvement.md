---
title: Self-Improvement (SIFT)
weight: 58
---

**SIFT** (`/si`) runs a bounded, worktree-isolated self-improvement search over your workspace's harness (habits, prompts, skills, agents) or targeted code. Every run is opt-in, budget-capped, wall-time-capped, and human-gated before any change touches your checkout.

## Commands

| Command | Purpose |
| --- | --- |
| `/si` | Show current session SIFT settings |
| `/si on` / `/si off` | Enable or disable SIFT for the current session |
| `/si nudge on\|off` | Toggle automatic recurring-pattern suggestions |
| `/si recommend [target]` | Preview resolved models, presets, target kind, default allow paths, and estimated cost before running |
| `/si run [target] [flags]` | Start a SIFT run in an isolated git worktree (quoted flags supported, e.g. `eval "go test ./..."`) |
| `/si stop [run-id]` | Stop an active SIFT run |
| `/si results [run-id]` | List runs and compare candidate nodes (accuracy, Bradley–Terry score, visits) |
| `/si diff [run-id] <node>` | Inspect the 3-dot merge-base git diff (`HEAD...<branch>`) for a candidate node |
| `/si apply [run-id] <node>` | Apply a chosen candidate node's changes to your workspace |

## Typed Artifact Targets

SIFT auto-scopes edits strictly to the targeted artifact's files, preventing drift across unrelated workspace components:

- **Harness & Config**:
  - `habits` — Session friction, stack preferences, and `.agents/EXPERIENCE.md`.
  - `prompts` — Workspace prompt templates and prompt consistency.
  - `agent:<name>` — `.agents/agents/<name>.md` against covering evals or synthesized cases.
  - `skill:<name>` — `.agents/skills/<name>/SKILL.md` and references against scenarios and covering evals.
  - `script:<path>` — Dedicated skill or workspace script (`.agents/skills/<skill>/scripts/<file>` or `.agents/scripts/<file>`).
  - `rule:<name>` / `guardrail:<name>` — Permission rules and safety guardrails.
  - `workflow:<name>` / `worker:<name>` / `command:<name>` — Workflows, scheduled workers, and custom commands.
- **Meta-Eval Optimization**:
  - `eval:<name>` / `scenarios:<skill>` — Evolve test cases without modifying code under test. Uses multi-criteria scoring (edge cases, discriminative power, non-redundancy) to prevent reward-hacking.
- **Code Optimization**:
  - `code` (or named target) — User-specified source code scoped via `allow <paths>` and verified by `eval "<cmd>"` and optional `easy "<cmd>"`.

## Workspace Settings Integration

In Desktop **Workspace Settings**, open **Workspace Settings › Self-Improve** (or click the **Self-Improve** button beside any agent, skill, rule, or eval in Workspace Settings › Resources) to configure runs visually:

- **Two-Mode Wizard**: Select between **Workspace (`.agents/*`)** mode and **Improve Code** mode.
- **Live Eventing**: Monitor background runs with a live node tree, spend vs. cap meters, and real-time phase updates. Active runs display a clickable pill in the Status Bar.
- **Safe Diff Review & Apply**: Review 3-dot merge-base diffs (`HEAD...<branch>`) against candidate branches and apply approved changes with a single click. Workspace Settings automatically reloads modified artifacts.

## Common Flags

- `budget <usd>` — Hard spend cap in USD (default `5.00`).
- `nodes <n>` — Maximum candidate nodes to explore (default `12`).
- `targets <n>` — Maximum pairwise judge comparisons (default `6`).
- `trials <n>` — Consistency trials per evaluation (default `1`).
- `timeout <duration>` — Hard wall-clock limit (default `30m`), e.g. `/si timeout 15m`.
- `coding <model>`, `expand <model>`, `judge <model>`, `frontier-judge <model>` — Override per-role models.
- `allow <path1,path2>` — Restrict which workspace paths SIFT may edit.
- `eval "<cmd>"` / `easy "<cmd>"` — Verification command(s) for `code` mode.

## Recommendations for Large Workspaces

When a workspace has many agents, skills, and build targets, scope each `/si` run to a single surface:

1. **Target one skill at a time (`skill:<name>`):**
   ```text
   /si recommend skill:go
   /si run skill:go budget 3.00 nodes 8
   ```
   Evaluates and refines that skill's `SKILL.md` against its scenarios without touching other skills.

2. **Use `habits` for recurring session friction:**
   ```text
   /si run habits budget 5.00 nodes 12
   ```
   `habits` mode synthesizes concise regression cases from session patterns and evaluates harness edits (`.agents/AGENTS.md`, `.agents/EXPERIENCE.md`, rules) with LLM judges—it does **not** build or test the whole repository.

3. **Constrain edits with `allow`:**
   ```text
   /si run habits allow .agents/agents/coder.md,.agents/skills/go/SKILL.md budget 4.00
   ```

4. **Keep `code` mode `eval` commands narrow:**
   In `code` mode, your `eval` command runs in a worktree for each node. `/si` uses quote-aware argument parsing, so you can pass a quoted multi-word command (such as `eval "go test ./pkg/engine/sift/..."`) or a single-token script, pointing it at a specific package rather than the entire monorepo:
   ```text
   /si run pkg-sift eval ./tools/test-sift.sh allow pkg/engine/sift/ budget 5.00 nodes 6
   ```

5. **Always review before applying:**
   - If a run hits its `budget` or `timeout` cap, check `/si results` first—the best accuracy node and the `judge #1` node may differ.
   - Inspect both with `/si diff <node>` before running `/si apply <node>`.
