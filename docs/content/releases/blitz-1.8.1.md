---
title: Blitz 1.8.1
weight: 1
---

Blitz 1.8.1 delivers the new built-in **`scribe`** documentation and media specialist agent, **pruned `conductor` tool declarations with transition to `tier: "lightweight"`**, **bidirectional `spec-writer` skill authorization**, and **model tiering cost optimization** saving up to 80% on root conversational and triage turns.

### Get started

1. Update Blitz. It updates itself, or run `sudo apt upgrade` or `brew upgrade --cask blitz`, or download it from the [GitHub release](https://github.com/retail-cortex/blitz/releases/tag/v1.8.1).
2. Restart the Blitz service when prompted so the updated daemon and runtime take effect.

### What's new & better

- **Built-in `scribe` Specialist Agent.**
  - Added the built-in `scribe` agent (`pkg/engine/agents/builtin/scribe.md`) dedicated to technical documentation, Hugo site maintenance (`docs/content/`), release notes, architectural specifications (`.agents/specs/`), Mermaid diagrams, Office document exports (`export_pdf`, `export_docx`, `export_xlsx`), and media generation (`generate_image`, `generate_audio`).
  - Configured with `tier: "lightweight"`, `agency_level: "high"`, and bound to the `mermaid` and `spec-writer` skills with least-privilege tool access (no shell command execution or direct code patching tools).
- **Pruned `conductor` & Transition to Lightweight Tier.**
  - Re-classified `conductor` from `tier: "mid"` to `tier: "lightweight"` (`gemini-3.8-flash`, `claude-haiku-4-5`, `gpt-5-mini`), reducing root turn token and compute cost by 50%–80% without agent-hopping latency for simple workspace lookups and 1-line typo fixes.
  - Pruned ~16 complex tool schemas from `conductor` (removing office export, generative media, headless browser driving, and specialized code patch/LSP tools) while retaining essential triage tools (`read_file`, `list_files`, `glob`, `grep`, `search_workspace`, `web_search`), micro-mutation tools (`replace_in_file`, `create_file`), and orchestration (`invoke_agent`, `blitz`, `open_file`, `open_page`).
- **Bidirectional `spec-writer` Skill Authorization.**
  - Updated `pkg/engine/skills/builtin/spec-writer/SKILL.md` to authorize execution by both `conductor` (enabling seamless in-context interactive interviews during `/setup` and `/spec`) and `scribe` (for delegated technical writing and specification updates).
  - Verified that `scribe` declares `activate_skill`, `list_or_search_skills`, and `read_skill_file` for complete progressive skill lifecycle fidelity.
- **Model Tiering & Telemetry Alignment.**
  - Updated `.agents/specs/009-model-tiering.md` and runtime tests to align 7 built-in agents across complexity tiers: `conductor`, `seeker`, `scribe` (`lightweight`); `architect`, `sentinel`, `fabricator` (`mid`); and `arbiter` (`frontier`).
  - Added hermetic wirefake and live Gemini Canary execution-tree evaluations (`pkg/engine/treeeval`) covering Scribe delegation and specification authoring.
