# 019 — SIFT Studio Integration, Configuration Panel & Live Eventing

Status: draft

## Overview
Integrate SIFT (`/si`, `016-sift-self-improvement.md`, `018-sift-artifact-targets.md`) into the daemon lifecycle and Desktop Studio UI: daemon-owned background runs (`WatchSelfImproveRun`), non-polluting real-time UX eventing (`SelfImproveCard`, Status Bar live pill, completion alerts), a reusable **SIFT Configuration Panel**, per-artifact **Self-Improve** triggers across Studio › Resources, and a dedicated **Self-Improve** pane for live run monitoring, diff review, and human-gated apply.

## Requirements

### Daemon Background Lifecycle & Granular Event Stream (`pkg/service/server/sift.go`, `pkg/service/server/siftruns.go`, `proto/blitz/v1/workspace.proto`, `pkg/client/`)
- **SIFTU-01**: `pkg/service/server` MUST mirror `evalruns.go` (`EV-07a`) with a daemon-owned `liveSift` registry: add `background: bool` to `StartSelfImproveRequest`, plus `WatchSelfImproveRun(workspace, run_id)` and active-run reporting in `ListSelfImproveRuns` so closing Studio, switching tabs, or refreshing Desktop never aborts a background SIFT run.
- **SIFTU-02**: `StartSelfImprove` and `WatchSelfImproveRun` streams MUST emit structured progress events (`phase`: `synthesizing | expanding | easy_gate | judging | evaluating | checkpointed | completed | stopped | budget_reached`, active node counts, per-phase USD spend, elapsed wall time, `best_node_id`, `judge_best_id`, and latest node summary).
- **SIFTU-03**: `StopSelfImprove` MUST be idempotent for background runs and guarantee clean cancellation and checkpoint persistence on daemon shutdown.

### Desktop Eventing & Non-Polluting Chat UX (`apps/desktop/web/src/`)
- **SIFTU-04**: **Conversation Isolation**: SIFT execution progress, node diffs, and summaries MUST NOT be persisted into session LLM message history; surface them exclusively through transient UI state, cards, status bar, and Studio panes.
- **SIFTU-05**: **Interactive `SelfImproveCard` in Chat (`turns.ts`, `conversation/StatusCards.tsx`)**: Replace the plain text notice for `selfImproveDue` with a structured `SelfImproveCard` (matching `ReflectCard`) showing trigger reason, pattern score, target, estimated vs cap USD, and actions: **Configure & Run** (opens the SIFT Configuration Panel pre-filled), **Run Now** (starts in background), and **Mute Nudges**.
- **SIFTU-06**: **Live Status Bar Pill & Completion Alerts (`siftRuns.ts`, `StatusBar.tsx`)**: Add a workspace-scoped `useSiftRuns` store powering a clickable Status Bar pill while a SIFT run is active (showing target, nodes completed/max, and `$spent/$cap`), plus a completion/budget-cap snackbar (and optional desktop notification) with a one-click **Review & Apply** button.
- **SIFTU-07**: **Non-Blocking Desktop `/si run` (`siftCommands.ts`)**: `runSIRun` MUST start runs with `background: true`, immediately surfacing live progress and a link to Studio's Self-Improve monitor rather than blocking silently until completion.

### SIFT Configuration Panel (`apps/desktop/web/src/studio/SiftConfigPanel.tsx`)
- **SIFTU-08**: Provide a shared modal/drawer **SIFT Configuration Panel** launchable for any artifact target, automatically hydrating from `RecommendSelfImprove`:
  - Target badge & mode indicator (`harness` / `meta_eval` / `code`), editable `AllowPaths` chips/list (with read-only immutable deny-list notice), and conditional `eval_cmd` / `easy_cmd` / `score_format` / `cmd_timeout` fields for `script`/`code` targets.
  - Preset cards (`Budget`, `Balanced`, `Thorough`) with live per-phase USD cost breakdown (`Expand`, `Judge`, `Eval`, `Total`) vs `Max Cost USD`, plus policy and unpriced-model warnings.
  - Role model pickers (`Coding`, `Expand`, `Judge`, optional `Frontier Judge`) supporting explicit models or tier aliases (`lightweight | mid | frontier`).
  - Search & governance controls (`Max Cost USD`, `Max Nodes`, `Max Comparisons`, `Consistency Trials`, `Max Wall Time`, `Use Skill Rubrics` toggle) and **Start Run** / **Copy `/si` Command** actions.

### Studio Integration & Dedicated Self-Improve Pane (`apps/desktop/web/src/studio/`)
- **SIFTU-09**: Integrate a **Self-Improve** trigger button directly into Studio › Resources › **Agents** (`agent:<name>`), **Skills** (`skill:<name>`), **Skill Scripts** (`script:<skill>/<file>`), **Evals** (`eval:<name>` + post-failure optimize CTA), **Rules** (`rule:<name>`), **Guardrails** (`guardrail:<name>`), **Workflows** (`workflow:<name>`), **Jobs** (`worker:<name>`), and **Overview** (`habits`), each opening `SiftConfigPanel` pre-scoped to that artifact.
- **SIFTU-10**: Add a dedicated top-level **Self-Improve** entry (`"sift"`) to Studio's left rail (`StudioDrawer.tsx`) and Studio menu (`MenuBar.tsx`, `simpleMode.ts`—visible in advanced mode; also reachable from Overview, Status Bar pill, and completion alerts) powered by `SiftRunsPane.tsx` displaying active and past runs, live node tree/table (ID, parent, BT rank/score, accuracy/consistency, visits, pre-gate status, changed files), live cost breakdown, and **Stop**.
- **SIFTU-11**: Integrate inline **Diff Review & Human-Gated Apply** (`GetSelfImproveDiff` / `ApplySelfImproveNode`) highlighting `Best Accuracy` vs `Judge #1` nodes, showing unified/side-by-side diffs against `HEAD`, requiring explicit confirmation before applying, and automatically invoking `workspaces.reloadAgentFiles` upon apply so Studio panes reflect applied changes immediately.

## Done when
All requirements in this specification are implemented, traced, and passing all verification checks below.

## Verification
- `bazel test --config=race //pkg/service/server/... //pkg/client/...` covering `liveSift`, `WatchSelfImproveRun`, `StopSelfImprove`, and `ListSelfImproveRuns` active-run reporting.
- `buf breaking` against `origin/main` passes.
- Desktop Vitest suite covering `SiftConfigPanel.tsx`, `SiftRunsPane.tsx`, `SelfImproveCard`, `siftRuns.ts`, `siftCommands.ts`, and `studioKinds.test.ts`.
- `.agents/scripts/preflight.sh` passes.
