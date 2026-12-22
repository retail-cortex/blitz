---
title: Blitz 1.7.1
weight: 1
---

Blitz 1.7.1 makes skill usage and model-routing decisions first-class, measurable signals across the **Session Manager**, **Reasoning View**, **CLI/TUI**, and **OpenTelemetry** (`RSN-16`–`RSN-18`, [Spec 066](../about/specs/spec_066_reasoning.md)).

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.7.1).
2. Restart the Blitz service when prompted so the updated daemon, protobuf `SessionService` schema, and runtime telemetry take effect.

### What's new & better

- **Skill Application Measurement & Type `1`/`2`/`3` Classification (`RSN-16`).**
  - **First-Class `NodeSkill` Nodes**: Promoted skill usage to dedicated `skill` nodes across all trigger paths (`activate_skill`, `read_skill_file`, `run_skill_script`, `\skill-name` prompt mentions, and `/skill-name` slash commands) in both root turns and nested sub-agents.
  - **Skill Type `1`/`2`/`3` & Realized Depth**: Added canonical bundle classification (`Type 1` = `SKILL.md` only, `Type 2` = `Skill + References`, `Type 3` = `Skill + Scripts` or `Skill + References + Scripts`, plus transitive `EffectiveSkillType` for meta-skills) alongside realized `SkillAppliedType` utilization, surfacing under-utilized Type 2/3 bundles (`refs read / available`, `scripts run / available`) and downstream call-stack outcomes (`CallsAfter`, `FailuresAfter`, `CostAfterUSD`).
  - **Session Persistence, Harness Evidence & OTel**: Added `SkillSummary` persistence in `<id>.meta.json` (`RecordSkillUsage`), `SessionInfo.Skills` (`SkillUsageSummary` in `proto/blitz/v1/session.proto`), `read_skill_file` tracking in `pkg/engine/harness/evidence.go`, and the `blitz.skill.applications` OpenTelemetry counter.
- **Global & Spine-Preserving Filter Views in Reasoning (`RSN-17`).**
  - **Global Multi-Turn Scope**: Added `ReasoningOptions{Global: true}` (`MaxReasoningGlobalNodes = 4,000`) and a **Turn | Global** scope switcher in Desktop `ReasoningDrawer`, complete with vertical `is-turn-next` connectors, per-turn collapse/expand (auto-folding turns when a session exceeds 5 turns), and `TurnIndex`-targeted **Show in chat** navigation.
  - **Filter Presets & AND-Composed Facets**: Added one-click filter presets (**All**, **Call Stack & Routing**, **Skills Focus**, **Failures & Escalations**), node-kind toggles (**Thoughts**, **Skills**, **Tools**, **Agents**, **Words**), and facet filters (Skill Type `1`/`2`/`3`, skill name, agent, tier/escalated, failed-only, search) with spine-preserving filtering (`filterReasoningNodes`) and `localStorage` view persistence (`blitz.reasoning.view`).
  - **CLI & TUI Parity**: Extended `/reasoning` and `blitz sessions reasoning <id>` with `all` / `--all`, `--skills`, `--skill-type 1|2|3`, `--tier lightweight|mid|frontier|escalated`, `--failed`, `--full`, `--json`, `[T1]`/`[T2]`/`[T3]` tags, and a compact **Skill & Routing Summary**.
- **Call-Stack Model Routing Telemetry (`RSN-18`).**
  - **Routing Metadata & Roll-Ups**: Stamped additive `CustomMetadata["blitz_routing"]` (`Tier`, `Effort`, `Escalated`, `FallbackFrom`) on non-partial model responses (`settings.go`, `fallback.go`, `origin.go`), projected onto `NodeCall`/`NodeAgent` and `ReasoningTurn.Tiers`, and aggregated into `ReasoningRoutingSummary` (`ByTier`, `Escalations`, `Fallbacks`, `DynamicEffortCalls`).
  - **Desktop Cards & Detail Panel**: Decorated call and sub-agent cards with tier pills, dynamic effort tags, and escalation/fallback badges, and added full skill and routing metadata to `ReasoningDetail`.
- **Desktop Session Manager Skill Visibility (`RSN-16`, `RSN-17`).**
  - Added inline Type `1`/`2`/`3` skill pills (up to 3 inline with `+N` overflow and detailed hover tooltips) in `HistoryMenu`, skill-name filtering in session search, a **View reasoning** row menu action opening the session directly in Global scope, and a skill count badge on the `SessionBar` Reasoning button.
