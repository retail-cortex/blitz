---
title: "engine"
weight: 4
---

Blitz without a user interface. Source: [`pkg/engine`](https://github.com/retail-cortex/blitz/tree/main/pkg/engine).

`pkg/engine` opens a workspace and exposes what a front end needs as an `api.Backend`. Only the service and the CLI's `--local` mode link it; its Bazel visibility and `//tools:check_deps` keep everything else out. [The engine](../architecture/engine.md) explains how a turn runs.

## API

| Name | |
|---|---|
| `Open(ctx, cfg, Options)` | Opens a workspace: a `*Workspace`, which implements `api.Backend` |
| `Workspace` | Turns, sessions, agents and models, settings, changes, extensions, files, jobs |
| `StartObservability`, `SetupLocale`, `SecretRedactor` | Process-wide setup the apps share |
| `ModelErrorSummary` | A model error cut short and masked, since some SDK errors embed the key |

## Subpackages

`pkg/engine` contains 37 subpackages:

| Package | |
|---|---|
| `pkg/engine/agents` | Agent definitions: the built-in ones (embedded Markdown) and your own. Spec: [agents](../about/specs/spec_014_agents.md) |
| `pkg/engine/audit` | Append-only JSONL record of tool calls, approvals, denials, and hook decisions, with secrets masked |
| `pkg/engine/breaker` | Circuit breaker for dependencies that fail persistently (MCP servers, model APIs) |
| `pkg/engine/browser` | Chromium-family browser control over CDP with an isolated throwaway profile (`spec_027_parity §5.2`) |
| `pkg/engine/commands` | Custom slash commands: Markdown files whose body is a prompt, plus the bundled ones |
| `pkg/engine/compose` | Guided composer for creating workspace components in their file formats (`spec_045_composer`) |
| `pkg/engine/connectors` | Declarative connector definitions bridging agents to external systems (`spec_047_connectors`) |
| `pkg/engine/databases` | Embedded MCP Toolbox for Databases backend (`spec_046_databases`, `spec_047_connectors`) |
| `pkg/engine/datatable` | Portable tabular query result shape shared across steps and chat (`spec_059_data`) |
| `pkg/engine/evals` | Eval suite reader/writer and scoring (`.agents/evals/<name>.md`, `spec_042_evals`) |
| `pkg/engine/flows` | Workflow graph reader, validator, and writer (`.agents/workflows/<name>.flow.yaml`, `spec_043_workflows`) |
| `pkg/engine/frontmatter` | YAML front matter reader/editor preserving untouched fields for forms |
| `pkg/engine/gates` | Plain-English turn rules (`.agents/rules/<name>.md`, `before_agent` / `after_agent`, `spec_041_gates`) |
| `pkg/engine/graph` | Pure-Go SQLite workspace knowledge graph with AST/Markdown extractors, Louvain clustering, and centrality |
| `pkg/engine/harness` | Evidence extractor summarizing run issues from the audit log (`spec_048_harness_learning`) |
| `pkg/engine/health` | Workspace dashboard metrics and health verdicts (`spec_044_health`) |
| `pkg/engine/ignore` | Canonical workspace exclusion rules for caches, dependencies, build outputs, and logs |
| `pkg/engine/indexer` | Shared concurrency governance, CPU duty-cycle pacing, and phased progress reporting for indexing |
| `pkg/engine/jsonl` | Crash-safe append-only JSON Lines writers for session transcripts, events, and job runs |
| `pkg/engine/lsp` | Lazy per-language LSP client for definitions, references, hover, symbols, and diagnostics |
| `pkg/engine/mdpdf` | Pure-Go Markdown-to-PDF typesetting via goldmark and fpdf with embedded Noto fonts |
| `pkg/engine/memory` | Project instruction files (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, `BLITZ.md`), imports, and path-scoped rules. Spec: [memory](../about/specs/spec_012_memory.md) |
| `pkg/engine/optimizer` | Pre-call prompt and tool-output optimizer (`.agents/specs/008-prompt-optimizer.md`) |
| `pkg/engine/personalities` | Built-in and custom AI personality definitions and prompt shaping |
| `pkg/engine/pluginindex` | Isolated, URN-namespaced search and graph indices for trusted plugins (`~/.blitz/plugins/<plugin>/index/`) |
| `pkg/engine/runtime` | The agent over Google's ADK runner: agent tree, sub-agents, turns, limits, steering, side questions, compaction, usage/cost, tracing, models, and fallback. Specs: [engine](../about/specs/spec_016_engine.md), [models](../about/specs/spec_015_models.md) |
| `pkg/engine/search` | Workspace search index (files, PDFs, notebooks, chats, notes) with hybrid keyword/semantic search |
| `pkg/engine/session` | Sessions on disk: metadata, transcript, ADK event log, snapshots, and transcript search. Spec: [sessions](../about/specs/spec_017_sessions.md) |
| `pkg/engine/sift` | Recursive Self-Improvement via Fast Tree-search (SIFT): Bradley-Terry ranking, expansion/evaluation, habit learning |
| `pkg/engine/skills` | Skill definitions (`SKILL.md`) and script policy. Spec: [skills](../about/specs/spec_013_skills.md) |
| `pkg/engine/specs` | Project specification reader and non-LLM checker (`.agents/specs/NNN-<name>.md`, `spec_057_spec_driven`) |
| `pkg/engine/styles` | Style/tone helpers and rendering presets |
| `pkg/engine/table` | Delimited table reader (CSV, TSV) with encoding detection for viewer and search |
| `pkg/engine/tiers` | Per-session model tiering settings and tier constants (`.agents/specs/009`) |
| `pkg/engine/tools` | Tool implementations and guardrails: file tools, shell commands, OS/gVisor sandboxes, approvals, web, MCP, hooks, tasks, and questions. Specs: [file tools](../about/specs/spec_006_filetools.md), [shell](../about/specs/spec_007_shell.md), [approvals](../about/specs/spec_005_approvals.md), [web](../about/specs/spec_008_web.md), [MCP](../about/specs/spec_009_mcp.md), [hooks](../about/specs/spec_010_hooks.md) |
| `pkg/engine/treeeval` | Execution-tree trajectory recorder and isolated harness validating multi-agent delegation and progressive skill loading |
| `pkg/engine/workers` | `WORKER.md`: schedules, permissions, enabled store, and run logs. Spec: [jobs](../about/specs/spec_023_workers.md) |

## Used by

apps/cli (`--local`), apps/service (its daemon and server), and pkg/service/servicetest.

Spec: [workspace](../about/specs/spec_018_workspace.md).
