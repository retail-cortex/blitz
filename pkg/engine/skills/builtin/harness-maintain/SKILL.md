---
name: harness-maintain
description: "Maintain and evolve a workspace's agent harness: reflect on session evidence to update .agents/EXPERIENCE.md and instructions, or revisit skills, agents, rules and guardrails against .agents/specs/ and run evidence"
tags: [harness, reflect, experience, skills, agents, rules, maintenance]
version: "1.0.0"
author: "Blitz"
category: workflow
agents: [conductor]
trigger_phrases:
  - reflect on recent sessions
  - update project experience
  - update workspace skills against specs
  - update workspace agents against specs
  - update workspace rules and guardrails
---
# Harness Maintain

Keep a workspace's agent harness (`.agents/AGENTS.md`, `.agents/EXPERIENCE.md`, `.agents/skills/`, `.agents/agents/`, `.agents/rules/`, `.agents/guardrails/`, and `.agents/scripts/`) accurate and grounded in real run evidence and `.agents/specs/`.

## Choose the Right Reference First

Read the matching reference with `read_skill_file` before taking any action:

- **Reflect on runs (`references/reflect.md`)**: Use for `/reflect`, scheduled reflections, or when reviewing what went wrong in recent sessions (failed commands, denials, corrections, undos, limits, repeated scratch scripts) via `harness_evidence` to propose minimal updates to `.agents/EXPERIENCE.md`, `.agents/AGENTS.md`, skills, agents, rules/guardrails, `.agents/scripts/`, or global experience (`save_global_experience` / `harness_propose`).
- **Update harness items (`references/update.md`)**: Use for `/skills update`, `/agents update`, `/rules update`, or after `.agents/specs/` or `.agents/AGENTS.md` changes to compare existing skills, agents, rules, and guardrails against the specification and run evidence, and propose targeted additions, updates, or retirements.

## Shared Rules

- Never change anything the user hasn't chosen (except `harness_propose` on a scheduled reflection).
- Write only inside `.agents/` (except a chosen global entry via `save_global_experience`), and read a file before changing it.
- Do not run shell commands; never invent commands, paths, or facts the evidence and files don't show; never write secrets, credentials, or personal data from evidence.
- Prefer fewer, sharper words.
