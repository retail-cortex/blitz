# 009. Model Tiering and Hub-and-Spoke Escalation

Status: draft
Depends on: 001-overview.md, 004-engine-core.md, 005-service-daemon.md, 006-cli-tui.md, 007-desktop-app.md, 008-prompt-optimizer.md

## Context
Running every agent persona, sub-agent delegation, and auxiliary workflow step (welcome suggestions, session handoff summaries, noisy tool extraction) on a single frontier model inflates latency and token cost without improving outcomes on routine work. Conversely, pinning every agent manually in `[agent_models]` is brittle across providers and loses dynamic escalation when a lower-tier worker gets stuck.

Model Tiering introduces an opt-in **Hub-and-Spoke Escalation ("Router-Worker-Verifier")** layer. Each agent role declares a complexity tier (`lightweight`, `mid`, or `frontier`) that maps to a same-provider model by default (overridable per tier, including cross-provider references), while keeping explicit `[agent_models]` pins at highest precedence and degrading gracefully to the active model whenever a provider or organization policy exposes only one model.

## Goals
- Let users opt into complexity-based routing globally (`[tiers]`) or per session (`/tiers`) without changing default behavior when disabled.
- Map each built-in and custom agent role to `lightweight`, `mid`, or `frontier`, and route auxiliary work (suggestions, summaries) to `lightweight`.
- Escalate lower-tier workers to `frontier` automatically on repeated deterministic failures or budget burn with unresolved errors.
- Support optional edge compression of oversized noisy tool outputs and optional asymmetric Frontier diff review.
- Keep prompt-cache hit rates high by isolating cache keys per session and tier and preserving static system/tool prefixes.
- Expose full runtime control across Connect RPC, CLI, and Desktop, with OpenTelemetry call and escalation counters.

## Non-goals
- Enabling tiering by default (`[tiers] enabled` defaults to `false`).
- Overriding explicit `[agent_models]` pins or an agent's `default_model`.
- Switching models mid-turn on the main conversation history in ways that invalidate its cached prefix.
- Bypassing organization model policies (`OrgPolicy.OwnProvider`, `ModelAllowed`).

## Tiers and Agent Roles

| Tier | Intent | Built-in Agents | Project Agents (`.agents/agents/`) | Auxiliary Steps |
|---|---|---|---|---|
| `lightweight` | High-volume extraction, templated scaffolding, triage, summaries | `seeker` | `docs-engineer` | Welcome suggestions, session summaries, auto-mode approval/hook/goal reviews (when `[permissions.auto] model` is unset), edge compression |
| `mid` | Hub orchestration, multi-file engineering, TDD, tool building, harness maintenance | `conductor`, `architect`, `sentinel`, `fabricator` | `coverage-writer`, `acp-specialist` | `/setup`, `/reflect`, `/{skills,agents,rules} update` (via command `tier: mid`) |
| `frontier` | Architectural planning, specs, evaluation, escalation diagnosis, diff critique | `arbiter` | `monorepo-reviewer` | `/plan`, `/spec` (via command `tier: frontier`), waterfall/budget escalation, asymmetric `verify_diff` review |

## Provider Default Tier Map
Tier resolution defaults to same-provider models so users with credentials for a single provider work out of the box. Any tier may be overridden with a bare model name or a cross-provider `provider/model` reference.

| Provider | `lightweight` | `mid` | `frontier` | Fallback |
|---|---|---|---|---|
| `gemini` | `gemini-3.8-flash` | `gemini-4-hydrogen` | `gemini-4-neon` | Active model if org policy restricts |
| `anthropic`, `vertex-anthropic` | `claude-haiku-4-5` | `claude-sonnet-5` | `claude-opus-5` | Active model |
| `openai` | `gpt-5-mini` | `gpt-5` | `gpt-5.4-pro` | Active model |
| `antigravity` | `gemini-4-hydrogen-low` | `claude-sonnet-4-6` | `claude-opus-4-6-thinking` | Active model |
| `claude-acp` | `claude-haiku-4-5` | `claude-sonnet-5` | `claude-opus-5` | Active model |
| `bedrock`, `azure` | Explicit override | Explicit override | Explicit override | Active deployment / ARN |
| `api`, `enterprise` | Override or listed match | Override or listed match | Override or listed match | Active model |
| `ollama` | Explicit override | Active local model | Explicit override | Active local model |

## Settings
Global defaults live in `[tiers]` in `.env.toml`. Per-session overrides live in session metadata under the `tier:*` vocabulary and overlay `[tiers]` when resolved at turn start.

| Setting | Key | Type | Default | Meaning |
|---|---|---|---|---|
| `enabled` | `tier:enabled` | bool | `false` | Master opt-in switch. |
| `lightweight` | `tier:lightweight` | string | `""` | Optional model override for the Lightweight tier (`model` or `provider/model`). |
| `mid` | `tier:mid` | string | `""` | Optional model override for the Mid-Tier. |
| `frontier` | `tier:frontier` | string | `""` | Optional model override for the Frontier tier. |
| — | `tier:escalate` | bool | `true` | Enable waterfall and budget-cap escalation when tiering is on. |
| `escalate_after_failures` | `tier:escalate_after_failures` | int | `2` | Deterministic tool/test failures before escalating to Frontier. |
| `escalate_budget_pct` | `tier:escalate_budget_pct` | int | `60` | Percentage (1–100) of `max_turns` or task cost cap burned with unresolved failures before escalating. |
| `edge_compress` | `tier:edge_compress` | bool | `false` | Route oversized noisy tool outputs through Lightweight tier before Mid/Frontier context. |
| `edge_compress_bytes` | `tier:edge_compress_bytes` | int | `16384` | Raw byte threshold above which eligible tool outputs are edge-compressed. |
| `verify_diff` | `tier:verify_diff` | bool | `false` | Run a short, output-capped Frontier diff critique after Mid-Tier `architect` modifies files. |
| `dynamic_effort` | `tier:dynamic_effort` | bool | `true` | Dial `reasoning_effort` automatically by tier, failures, and prompt size when tiering is enabled and no explicit effort is set. |

## Requirements
- `TIER-01`: Model tiering must be opt-in (`[tiers] enabled = false` by default), with per-session overrides (`tier:*`) persisted in session metadata, overlaid onto `[tiers]` at turn start, and carried into sub-agent and background task runs.
- `TIER-02`: Agent markdown specs must accept an optional `tier` frontmatter field (`lightweight`, `mid`, or `frontier`), strictly validated on load and inert when tiering is disabled; all 6 built-in agents must be annotated with their role-aligned tier.
- `TIER-03`: Model selection precedence for sub-agents must be strictly ordered: explicit `[agent_models]` pin or agent `default_model` > explicit `invoke_agent` `tier` hint > agent frontmatter `tier` > session active model.
- `TIER-04`: Tier resolution must use a provider-aware same-provider default table (`gemini`, `anthropic`, `vertex-anthropic`, `openai`, `antigravity`, `claude-acp`, listed-model matching for `api`/`enterprise`, and graceful fallback to the active model for `bedrock`, `azure`, `ollama`, and unavailable models), honoring explicit `[tiers]` / session overrides (including cross-provider refs) and organization model policies (`ModelAllowed`), and routing unpinned auxiliary calls (welcome suggestions, query drafts, and auto-mode approval/hook/goal reviews when `[permissions.auto] model` is unset) to `lightweight`.
- `TIER-05`: Confidence-based two-stage waterfall escalation (Advisor → Pruned Promote) must escalate a Lightweight or Mid-Tier sub-agent or turn after `escalate_after_failures` (default 2) deterministic tool or test failures: **Stage 1 (Advisor)** keeps the lower-tier session sticky (preserving its hot prefix cache) and sends a compact, structured Failure Dossier (goal, touched-file `git diff`, recent failures, latest error tail) to an ephemeral Frontier call, persisting concise advice into the lower-tier run; **Stage 2 (Pruned Promote)** promotes directly to Frontier via `escalatingModel` without a redundant diagnosis call only if deterministic failures continue after Stage 1, advancing `pruneCut` at the cold model-switch boundary so older reads/outputs are archived into `obsArchive`.
- `TIER-06`: Dynamic budget-cap escalation must trigger Stage 1 Frontier Advisor (and Stage 2 Pruned Promote on subsequent failures) when a lower-tier sub-agent consumes at least `escalate_budget_pct` (default 60%) of its `max_turns` or task cost budget while failures remain unresolved, splicing Stage 1 budget advice durably at a fixed content index so subsequent warm turns preserve prefix caches.
- `TIER-07`: Optional edge context compression (`edge_compress`) must route oversized noisy tool outputs (`web_fetch`, `run_shell_command`, `manage_background_process`, MCP tools; never `read_file` or edit tools) exceeding `edge_compress_bytes` (default 16384) through the Lightweight tier before entering Mid/Frontier context, failing open on error and preserving full stored history.
- `TIER-08`: Optional asymmetric review (`verify_diff`) must run a short, output-capped Frontier diff critique scoped strictly to `touchedFiles` (`git diff -- <files...>`) after a Mid-Tier `architect` modifies files, skipping redundant review when the run was already promoted to Frontier (`promotedToFrontier`), and feed concise critical findings back for a targeted fix pass.
- `TIER-09`: Prompt cache alignment must isolate OpenAI `prompt_cache_key` values per session and tier (`sessionID + ":" + tier`) for root turns, derive stable sub-agent `prompt_cache_key` values from `<parentSessionID>:<agentName>:<modelID>` across repeated invocations (instead of unique per-invocation `subagent-<agent>-<seq>` IDs), propagate `[llm.anthropic] cache_ttl` consistently across direct Anthropic, Vertex Anthropic, Bedrock, Azure Claude, API Messages, and Enterprise Messages adapters, preserve static system and tool prefixes across tiers, and advance the request pruning horizon (`pruneCut` / `switchCut`) immediately on cross-model switches (`lastModel != modelKey`) while keeping warm same-model turns byte-for-byte append-only.
- `TIER-10`: Tiering settings must be exposed via `SessionService.GetSessionTiers` / `SetSessionTiers` Connect RPCs and `/tiers` with CLI and Desktop parity, and emit `blitz.tier.calls` and `blitz.tier.escalations` OpenTelemetry counters.
- `TIER-11`: Subtask routing, `/plan` handoff, and live endpoint escalation must route unpinned `/plan` turns to `frontier` and approved `CarryOutPrompt` execution passes to `mid` when tiering is enabled—automatically pruning Frontier's read-only exploration outputs into `obsArchive` at the `frontier → mid` switch boundary while allowing Mid and delegated sub-agents to query archived parent observations on demand via `recall_observation` (`tools.OwnerSession` fallback)—promote stalled lower-tier sub-agents directly onto the Frontier model endpoint (`escalatingModel`) for Stage 2 recovery turns (failing open when Frontier is unavailable), and supply cached `api`/`enterprise` gateway model lists to `ResolveTierRef` without per-turn network latency.
- `TIER-12`: Dynamic thinking effort dialing must preserve `xhigh` distinctly across configuration and providers (`minimal|low|medium|high|xhigh|max`), default `dynamic_effort` to `true` whenever tiering is enabled (configurable via `[tiers] dynamic_effort` and `/tiers effort on|off`), dial `reasoning_effort` by active tier, failures, escalation, and estimated prompt size on effort-capable models (clamping `lightweight` `minimal` to `low` on Gemini and Anthropic models that reject `MINIMAL`) without ever overriding explicit `/effort`, `[model_settings]`, or agent frontmatter settings or mutating `thinking_budget` mid-conversation.
- `TIER-13`: Cost-per-finished-task and cache-tax telemetry must accumulate end-to-end USD cost, model-call count, tool failures, escalation state, and outcome (`ok`, `limit`, `canceled`, `error`) per finished turn and sub-agent (rolling child sub-agent, Stage 1 Advisor, and Verifier spend into the parent `runState` without double-charging session billing), export `blitz.task.cost_usd`, `blitz.task.calls`, and `blitz.tier.switch_cache_tax` OpenTelemetry metrics, emit structured `tier.switch_cache_tax` trace span events recording uncached prefill tokens (`cache_creation_tokens` + `uncached_input_tokens`) on cross-model switches, persist compact numeric `task_outcome` audit records, and aggregate per-`(agent, tier)` Task Economics in harness evidence for `/reflect` threshold recalibration.

## Done when
Model tiering is off by default, `[tiers]` and per-session `tier:*` settings resolve and persist cleanly, built-in and custom agent `tier` frontmatter routes unpinned sub-agents (and auxiliary summaries/suggestions) with `[agent_models]` pins taking precedence, escalation/compression/review behave safely and fail open, cache keys isolate shards per session + tier, `/tiers` works identically across CLI and Desktop, telemetry counters export, and race tests plus the coverage floor pass.

## Open questions
- Automatic calibration of provider tier tables from live gateway metadata or pricing catalogs.
- Per-workspace learning of escalation thresholds from audit history.
