---
title: Blitz 1.6.3
weight: 1
---

Blitz 1.6.3 introduces **Skill Evals Parity** (`SKEV-01`–`SKEV-08`), **Artifact-Wide SIFT & Live Studio Eventing** (`SIFTA-01`–`SIFTA-06`, `SIFTU-01`–`SIFTU-03`), **Plan Mode Visual & Source Markdown Review** with inline commenting, and **Session Prompt & Command History Navigation** across both terminal CLI and Desktop UI.

### What's new & better

- **Skill Evals Parity across Engine, Proto, CLI, and Studio (`SKEV-01`–`SKEV-08`, Spec 017).**
  - **Eval & Scenario Drafting**: Expanded `Workspace.DraftEvalCases` and Connect RPC (`proto/blitz/v1/workspace.proto`) to draft covering `.agents/evals/*.md` cases directly from skill definitions (`SKILL.md`, trigger phrases, tools, and scripts), and added `DraftSkillScenarios` to automatically synthesize positive (`executes: true`), negative (`executes: false`), and threshold-gated outcome scenarios into `.agents/skills/<name>/scenarios/*.md`.
  - **Coverage & Execution Parity**: `EvalsPane.tsx` and `evalCoverage.ts` now discover and flag skills lacking evals or scenarios alongside uncovered agents, with one-click **Draft evals** and **Draft scenarios** buttons. `Workspace.EvalRuns` and `blitz eval --skill <name>` execute covering `.agents/evals/*.md` alongside skill scenarios.
  - **Post-Run Skill Refinement**: When evals or scenarios fail, both `EvalsPane.tsx` and `SkillScenarios.tsx` offer targeted **Refine skill instructions** and a direct **Self-Improve with SIFT** (`skill:<name>`) call-to-action.
- **Artifact-Wide SIFT & Anti-Reward-Hacking Meta-Eval Mode (`SIFTA-01`–`SIFTA-06`, Spec 018).**
  - **Universal Typed Targets**: SIFT (`/si`) now resolves typed artifact targets across all Blitz workspace assets: `agent:<name>`, `skill:<name>`, `script:<path>`, `rule:<name>`, `guardrail:<name>`, `workflow:<name>`, `worker:<name>`, `command:<name>`, `eval:<name>`, `scenarios:<skill>`, and `code`, auto-scoping default `AllowPaths` strictly to the target artifact's files.
  - **Meta-Eval Optimization Mode (`ModeMetaEval`)**: SIFT can now evolve test cases (`eval:<name>`, `scenarios:<skill>`) under strict anti-reward-hacking invariants: standard harness runs cannot modify evals or scenarios, while meta-eval runs are prohibited from altering the agent, skill, or code under test. Evaluated against a multi-criteria Meta-Eval Rubric (edge-case coverage, discriminative power, non-redundancy) rather than naive pass-rate gaming.
  - **Quote-Aware `/si` CLI & Desktop Parsing**: Full POSIX/shell-style quote-aware argument tokenization for both CLI and Desktop, ensuring multi-word flags (`eval "..."`, `easy "..."`) parse cleanly without syntax errors.
- **Daemon-Owned Live SIFT Runs, Background Eventing & Studio Wizard (`SIFTU-01`–`SIFTU-03`, Spec 019).**
  - **Daemon `liveSift` Registry**: Added a daemon-owned SIFT run registry mirroring `evalruns`, enabling persistent background execution (`background: true`), `WatchSelfImproveRun` RPC streaming, and run recovery that survives Desktop tab switching or window closure.
  - **Non-Polluting Chat & Status Bar UX**: SIFT progress is decoupled from session LLM history. Turns trigger an interactive `SelfImproveCard` with **Configure & Run**, **Run Now**, and **Mute Nudges** options; active runs report live progress, spend vs. cap, and completed nodes in a clickable Status Bar pill.
  - **Studio SIFT Configuration Panel & Runs Pane**: Added a two-mode setup wizard in `SiftConfigPanel` supporting **Workspace (`.agents/*`)** and **Improve Code** workflows with preset cost breakdowns, role-based model selectors, target introspection (`RecommendSelfImprove`), runtime processing-time warning banners, live node trees, and human-gated diff review and apply.
- **SIFT Performance, Sandboxing & Git Merging Reliability.**
  - **Bounded Parallelism**: Concurrent pairwise judging (`runJudgePairs`) and per-node evaluation tasks (`runSiftEvalTasks`) with bounded worker pools and deterministic result ordering.
  - **Reliable Checkpoints**: Guaranteed initial running and failure `checkpoint.json` persistence in `StartSelfImprove`, preventing missing-checkpoint errors on interrupted or failed setups.
  - **Merge-Base Diff & Apply**: Switched candidate diff generation, apply changes, and preview to 3-dot merge-base diffs (`HEAD...<branch>`), keeping candidate branches retained until explicit apply and ensuring subsequent repository commits never corrupt candidate patches.
  - **Candidate Sandboxing Parity**: Sanitized candidate workspaces by stripping interactive `ask` rules, avoiding plan-mode active agents during evaluations, permitting `ActionDelete` in isolated worktrees, mirroring live sandbox directory mounts via `BuildOSSandboxForDir`, and cleanly falling back to external artifact paths.
- **Plan Mode Visual & Source Markdown Editor (`PlanReviewBox`).**
  - **Inline Visual & Source Review**: Plan review boxes in Desktop now embed `MarkdownField`, allowing direct switching between rendered **Visual** and raw **Source** views with soft line wrapping and state indicators (**Edited** / **Reset**).
  - **Visual & Source Commenting**: Users can leave line- and selection-anchored comments directly in Visual mode as well as Source mode via **Comment on selection** (`commentTriggerRef`) without losing editor focus or selection context.
  - **Backend Plan Execution Parity**: Added an optional `Plan` field to `PlanReviewResponse` in `pkg/engine/tools/plan.go`, executing user-edited plan text directly upon approval or carrying edits forward on revision.
- **Session Prompt & Command History Traversal.**
  - **Up/Down Arrow History Cycling**: Fast arrow-key history cycling across both CLI TUI (`history.go`) and Desktop UI (`usePromptHistory.ts`). CLI supports session-scoped history syncing with single-line soft traversal while preserving `Ctrl+R` search; Desktop preserves per-session `localStorage` persistence, prompt drafts, and multiline/mention safety.
  - **Prompt Queue Progression**: Queued mid-turn prompts now advance cleanly when a turn or background flow is stopped, waiting for run streams to settle before immediately popping and executing the next prompt.
