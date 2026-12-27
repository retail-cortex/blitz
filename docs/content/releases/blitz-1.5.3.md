---
title: Blitz 1.5.3
weight: 12
---

Blitz 1.5.3 focuses on **eliminating the duplicate context tax during model switching and workflows** (`TIER-05`, `TIER-06`, `TIER-08`, `TIER-09`, `TIER-11`, `TIER-13`, `WF-04a`) and **ACP registry authentication with `blitz login`** (`ACP-02`, `CLI-08`).

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.5.3).
2. Restart the Blitz service when prompted so the updated daemon and runtime take effect.
3. Run `blitz login` for guided terminal setup of API keys, cloud OAuth/ADC accounts, Enterprise servers, or local Ollama.

### What's new & better

- **Two-stage escalation & model-switch context pruning (`TIER-05`, `TIER-06`, `TIER-08`, `TIER-09`, `TIER-11`, `TIER-13`).**
  - **Stage 1 (Frontier Advisor)**: When a `lightweight` or `mid` sub-agent hits deterministic failures or budget thresholds, Blitz keeps the lower-tier session sticky (preserving its hot prefix cache) and sends only a compact, structured Failure Dossier (goal, touched-file `git diff`, recent failures, and latest error tail) to an ephemeral one-shot Frontier call, persisting concise advice back into the active run.
  - **Stage 2 (Pruned Promote)**: Only if failures continue after Stage 1 does Blitz promote directly to Frontier without a redundant blind diagnosis call. At any cross-model switch (`lastModel != modelKey`), `pruneHorizonFor` advances immediately to mask superseded file reads, exploration outputs, and older failures into `obsArchive` while preserving the latest failure verbatim.
  - **Universal `recall_observation` & `/plan` handoff**: Approved Frontier `/plan` runs archive raw exploration tool outputs on transition to `mid`, while `mid` agents and delegated sub-agents can retrieve exact archived excerpts on demand via `recall_observation` (`tools.OwnerSession` fallback).
  - **Scoped `verify_diff` & stable cache keys**: Skips redundant `verify_diff` review when a sub-agent already promoted to Frontier, scopes `git diff` to modified files, derives stable sub-agent OpenAI `prompt_cache_key`s from `<parentSessionID>:<agentName>:<modelID>`, propagates `[llm.anthropic] cache_ttl` across all Claude/Messages adapters, and records `blitz.tier.switch_cache_tax` telemetry and Advisor/Verifier costs in `task_outcome`.
- **Workflow step deduplication & session reuse (`WF-04a`).**
  - Consecutive same-`(agent, modelKey)` steps stay on the shared session and reference the prior step's output instead of duplicating it in the prompt.
  - Heterogeneous `(agent, modelKey)` steps run in isolated ephemeral sessions (with `share_history: true` opt-in), and non-consecutive returns to an earlier `(agent, modelKey)` (such as `Mid → Frontier → Mid`) reuse that tuple's existing warm session instead of cold-starting a new one.
- **ACP authentication & interactive `blitz login` (`ACP-02`, `CLI-08`).**
  - `blitz acp` now advertises ACP `authMethods` (`terminal` auth via `blitz login` when supported by the client, or `agent` auth fallback) and returns `AUTH_REQUIRED` (`-32000`) when no provider or Enterprise login is configured.
  - Added interactive `blitz login` for guided terminal setup across API keys (`gemini`, `anthropic`, `openai`), cloud sign-in (`google`, `anthropic`, `aws`, `azure`), Enterprise servers, and local Ollama.
