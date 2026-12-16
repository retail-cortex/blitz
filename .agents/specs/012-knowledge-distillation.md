# 012. Automatic Cross-Session Knowledge Distillation

Status: draft
Depends on: 001-overview.md, 004-engine-core.md, 005-service-daemon.md

## Context
Blitz supports explicit `remember` notes, `recall_session` handoff summaries (`summaries.go`), and manual/scheduled `/reflect` (`harnessState.Proposals`). However, durable architectural facts and user preferences discovered during normal sessions are not automatically distilled into `.agents/EXPERIENCE.md` or workspace memory without user intervention.

## Goals
- Automatically distill durable workspace facts and preferences in the background at session end or context compaction.
- Keep `.agents/EXPERIENCE.md` updates human-gated (proposed via `harnessState.Proposals` rather than silently mutating tracked repo files).

## Non-goals
- Unbounded automatic edits to `AGENTS.md` or `.agents/EXPERIENCE.md` without review.
- Blocking interactive turn latency on distillation.

## Requirements
- `MEM-01`: A background distiller must hook into session end and compaction (`pkg/engine/summaries.go` / `pkg/engine/runtime/compact.go`), running on the workspace background workGroup with `lightweight` tiering when enabled.
- `MEM-02`: Extracted durable facts and preferences must be deduplicated against existing `remember` notes and `.agents/EXPERIENCE.md`, and surfaced as proposals (never silently mutating tracked `.agents/EXPERIENCE.md`).
- `MEM-03`: Background distiller goroutines must cancel cleanly on workspace close and pass `goleak` (`leak_test.go`) verification with zero leaked goroutines.

## Done when
Background distillation runs asynchronously at compaction/session end, proposes deduplicated knowledge updates without blocking turns or leaking goroutines, and passes `-race` tests.
